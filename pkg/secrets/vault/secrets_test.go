package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/vault/api"
	"github.com/stretchr/testify/assert"

	"github.com/device-management-toolkit/console/config"
)

const testVaultPath = "secret/data/console"

type vaultHandlerFunc func(method, path string, body []byte) (int, string)

func newTestVaultClient(t *testing.T, handler vaultHandlerFunc) *Client {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		status, resp := handler(r.Method, r.URL.Path, body)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(server.Close)

	cfg := &config.Secrets{Address: server.URL, Token: "test-token", Path: testVaultPath}
	client, err := NewClient(cfg)
	assert.NoError(t, err)

	return client
}

type cancelOnEOFReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (body cancelOnEOFReadCloser) Read(buffer []byte) (int, error) {
	n, err := body.ReadCloser.Read(buffer)
	if err == io.EOF {
		body.cancel()
	}

	return n, err
}

type cancelOnBadRequestTransport struct {
	base   http.RoundTripper
	cancel context.CancelFunc
}

func (transport cancelOnBadRequestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := transport.base.RoundTrip(request)
	if err == nil && request.Method == http.MethodPut && response.StatusCode == http.StatusBadRequest {
		response.Body = cancelOnEOFReadCloser{ReadCloser: response.Body, cancel: transport.cancel}
	}

	return response, err
}

func TestValidatePathKey(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name      string
		key       string
		wantError bool
	}{
		{name: "valid nested", key: "certificates/root", wantError: false},
		{name: "valid simple", key: "encryption-key", wantError: false},
		{name: "valid underscore and dot", key: "certs/root_v1.pem", wantError: false},
		{name: "query and fragment characters", key: "certs/root?x=1#frag", wantError: false},
		{name: "percent encoded slash", key: "certs%2froot", wantError: false},
		{name: "empty", key: "", wantError: true},
		{name: "current directory", key: ".", wantError: true},
		{name: "only dot segments", key: "././", wantError: true},
		{name: "absolute-like", key: "/certificates/root", wantError: true},
		{name: "parent traversal", key: "../other/path", wantError: true},
		{name: "parent segment in normalized path", key: "certs/../other", wantError: true},
		{name: "inline traversal", key: "certs/../../other", wantError: true},
		{name: "certificate path targets keys", key: "certs/domains/../../keys", wantError: true},
		{name: "dot segment normalizes", key: "./certs/root", wantError: false},
		{name: "double slash normalizes", key: "certs//root", wantError: false},
		{name: "backslash separator", key: "certs\\root", wantError: true},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := validatePathKey(tc.key)
			if tc.wantError {
				assert.Error(t, err)
				assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)

				return
			}

			assert.NoError(t, err)
		})
	}
}

func TestValidatePathKey_TraversalBranch(t *testing.T) {
	t.Parallel()

	err := validatePathKey("..")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)
	assert.Contains(t, err.Error(), "invalid path segment")
}

func TestValidatePathKey_RepeatedSlashIsAllowed(t *testing.T) {
	t.Parallel()

	assert.NoError(t, validatePathKey("a//b"))
}

func TestBuildScopedSecretPath(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name      string
		basePath  string
		key       string
		wantPath  string
		wantError bool
	}{
		{
			name:      "valid nested path",
			basePath:  "secret/data/console",
			key:       "certificates/root",
			wantPath:  "secret/data/console/certificates/root",
			wantError: false,
		},
		{
			name:      "base path with trailing slash",
			basePath:  "secret/data/console/",
			key:       "keys",
			wantPath:  "secret/data/console/keys",
			wantError: false,
		},
		{
			name:      "reject traversal",
			basePath:  "secret/data/console",
			key:       "../other/path",
			wantError: true,
		},
		{
			name:      "reject certificate path targeting keys within base",
			basePath:  "secret/data/console",
			key:       "certs/domains/../../keys",
			wantError: true,
		},
		{
			name:      "reject absolute-like",
			basePath:  "secret/data/console",
			key:       "/certificates/root",
			wantError: true,
		},
		{
			name:     "repeated separators are normalized",
			basePath: "secret/data/console",
			key:      "certs//root",
			wantPath: "secret/data/console/certs/root",
		},
		{
			name:      "reject when base namespace is empty",
			basePath:  "",
			key:       "keys",
			wantError: true,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			gotPath, err := buildScopedSecretPath(tc.basePath, tc.key)
			if tc.wantError {
				assert.Error(t, err)
				assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)

				return
			}

			assert.NoError(t, err)
			assert.Equal(t, tc.wantPath, gotPath)
		})
	}
}

func TestPathBasedMethods_RejectInvalidPathKey(t *testing.T) {
	t.Parallel()

	client := &Client{path: DefaultSecretPath}
	invalidPathKey := "../other/path"

	_, err := client.GetKeyValue(invalidPathKey)
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)

	err = client.SetKeyValue(invalidPathKey, "value")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)

	err = client.DeleteKeyValue(invalidPathKey)
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)

	_, err = client.GetObject(invalidPathKey)
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)

	err = client.SetObject(invalidPathKey, map[string]string{"k": "v"})
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)
}

func TestGetKeyValue_PathBasedSuccess(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, reqPath string, _ []byte) (int, string) {
		assert.Equal(t, http.MethodGet, method)
		assert.Equal(t, "/v1/secret/data/console/certs/root", reqPath)

		return http.StatusOK, `{"data":{"data":{"value":"abc123"}}}`
	})

	value, err := client.GetKeyValue("certs/root")
	assert.NoError(t, err)
	assert.Equal(t, "abc123", value)
}

func TestGetKeyValue_FieldBasedSuccess(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, reqPath string, _ []byte) (int, string) {
		assert.Equal(t, http.MethodGet, method)
		assert.Equal(t, "/v1/secret/data/console/keys", reqPath)

		return http.StatusOK, `{"data":{"data":{"device-password":"secret"}}}`
	})

	value, err := client.GetKeyValue("device-password")
	assert.NoError(t, err)
	assert.Equal(t, "secret", value)
}

func TestGetKeyValue_ReadError(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusInternalServerError, `{"errors":["backend down"]}`
	})

	_, err := client.GetKeyValue("device-password")
	assert.Error(t, err)
}

func TestGetKeyValue_SecretNotFound(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusNotFound, `{"errors":[]}`
	})

	_, err := client.GetKeyValue("device-password")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrSecretNotFound), "expected ErrSecretNotFound, got %v", err)
}

func TestGetKeyValue_UnexpectedDataFormat(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusOK, `{"data":{"not_data":{"device-password":"secret"}}}`
	})

	_, err := client.GetKeyValue("device-password")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrUnexpectedDataFormat), "expected ErrUnexpectedDataFormat, got %v", err)
}

func TestGetKeyValue_KeyNotFound(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusOK, `{"data":{"data":{"some-other-key":"secret"}}}`
	})

	_, err := client.GetKeyValue("device-password")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrKeyNotFound), "expected ErrKeyNotFound, got %v", err)
}

func TestGetKeyValue_ValueNotString(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusOK, `{"data":{"data":{"device-password":42}}}`
	})

	_, err := client.GetKeyValue("device-password")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrValueNotString), "expected ErrValueNotString, got %v", err)
}

func TestSetKeyValue_PathBasedSuccess(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, reqPath string, body []byte) (int, string) {
		assert.Equal(t, http.MethodPut, method)
		assert.Equal(t, "/v1/secret/data/console/certs/root", reqPath)
		assert.Contains(t, string(body), `"value":"abc123"`)

		return http.StatusOK, `{"data":{}}`
	})

	err := client.SetKeyValue("certs/root", "abc123")
	assert.NoError(t, err)
}

func TestGetOrCreateKeyValue(t *testing.T) {
	t.Parallel()

	var reads atomic.Int32

	client := newTestVaultClient(t, func(method, _ string, body []byte) (int, string) {
		if method == http.MethodGet {
			if reads.Add(1) == 1 {
				return http.StatusOK, `{"data":{"data":{"other":"keep"},"metadata":{"version":3}}}`
			}

			return http.StatusOK, `{"data":{"data":{"other":"keep","default-security-key":"winner"},"metadata":{"version":4}}}`
		}

		var payload map[string]interface{}
		assert.NoError(t, json.Unmarshal(body, &payload))
		assert.Equal(t, map[string]interface{}{"cas": float64(3)}, payload["options"])
		assert.Equal(t, map[string]interface{}{"other": "keep", "default-security-key": "candidate"}, payload["data"])

		return http.StatusBadRequest, `{"errors":["version conflict"]}`
	})

	key, err := client.GetOrCreateKeyValue("default-security-key", "candidate")
	assert.NoError(t, err)
	assert.Equal(t, "winner", key)
	assert.EqualValues(t, 2, reads.Load())
}

func TestGetOrCreateKeyValueWriteFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		status     int
		lastWinner bool
		wantReads  int32
		wantWrites int32
	}{
		{name: "bad request exhausted", status: http.StatusBadRequest, wantReads: 6, wantWrites: 5},
		{name: "winner on final read", status: http.StatusBadRequest, lastWinner: true, wantReads: 6, wantWrites: 5},
		{name: "forbidden is not retried", status: http.StatusForbidden, wantReads: 1, wantWrites: 1},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			testGetOrCreateKeyValueWriteFailure(t, tt.status, tt.lastWinner, tt.wantReads, tt.wantWrites)
		})
	}
}

func TestKeyInitializationRetryCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.ErrorIs(t, waitForSecretWriteRetry(ctx), context.Canceled)
}

func TestGetOrCreateKeyValueRetryCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	var reads, writes atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.Method == http.MethodGet {
			reads.Add(1)
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"errors":[]}`)

			return
		}

		if r.Method == http.MethodPut {
			writes.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"errors":["version conflict"]}`)

			return
		}

		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	t.Cleanup(server.Close)

	vaultConfig := api.DefaultConfig()
	vaultConfig.Address = server.URL

	baseTransport := vaultConfig.HttpClient.Transport
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}

	vaultConfig.HttpClient.Transport = cancelOnBadRequestTransport{base: baseTransport, cancel: cancel}

	apiClient, err := api.NewClient(vaultConfig)
	if !assert.NoError(t, err) {
		return
	}

	apiClient.SetMaxRetries(0)

	client, err := NewClient(&config.Secrets{Address: server.URL, Token: "test-token", Path: testVaultPath}, WithClient(apiClient))
	if !assert.NoError(t, err) {
		return
	}

	_, err = client.getOrCreateKeyValue(ctx, "default-security-key", "candidate")
	assert.ErrorIs(t, err, context.Canceled)
	assert.ErrorContains(t, err, "wait to retry key initialization")
	assert.EqualValues(t, 1, reads.Load())
	assert.EqualValues(t, 1, writes.Load())
}

func TestGetOrCreateKeyValueDeadline(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusNotFound, `{"errors":[]}`
	})

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	_, err := client.getOrCreateKeyValue(ctx, "default-security-key", "candidate")
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func testGetOrCreateKeyValueWriteFailure(t *testing.T, status int, lastWinner bool, wantReads, wantWrites int32) {
	t.Helper()

	var reads, writes atomic.Int32

	client := newTestVaultClient(t, func(method, _ string, _ []byte) (int, string) {
		if method == http.MethodGet {
			if reads.Add(1) == 6 && lastWinner {
				return http.StatusOK, `{"data":{"data":{"default-security-key":"winner"}}}`
			}

			return http.StatusNotFound, `{"errors":[]}`
		}

		writes.Add(1)

		return status, `{"errors":["write rejected"]}`
	})

	key, err := client.GetOrCreateKeyValue("default-security-key", "candidate")
	if lastWinner {
		assert.NoError(t, err)
		assert.Equal(t, "winner", key)
	} else {
		var responseErr *api.ResponseError

		if assert.ErrorAs(t, err, &responseErr) {
			assert.Equal(t, status, responseErr.StatusCode)
		}

		if status == http.StatusBadRequest {
			assert.ErrorIs(t, err, ErrKeyInitialization)
		}
	}

	assert.Equal(t, wantReads, reads.Load())
	assert.Equal(t, wantWrites, writes.Load())
}

func TestSecretVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		value   interface{}
		version int
	}{
		{name: "JSON number", value: json.Number("3"), version: 3},
		{name: "zero", value: json.Number("0")},
		{name: "negative", value: json.Number("-1")},
		{name: "fractional JSON number", value: json.Number("1.5")},
		{name: "JSON number overflow", value: json.Number("9223372036854775808")},
		{name: "string", value: "3"},
		{name: "missing", value: nil},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			secret := &api.Secret{Data: map[string]interface{}{"metadata": map[string]interface{}{"version": tt.value}}}

			version, err := secretVersion(secret, "test/path")
			if tt.version == 0 {
				assert.ErrorIs(t, err, ErrUnexpectedDataFormat)

				return
			}

			assert.NoError(t, err)
			assert.Equal(t, tt.version, version)
		})
	}
}

func TestGetOrCreateKeyValueSoftDeleted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		response  string
		wantError error
	}{
		{name: "valid metadata", response: `{"data":{"data":null,"metadata":{"version":3}}}`},
		{name: "missing metadata", response: `{"data":{"data":null}}`, wantError: ErrUnexpectedDataFormat},
		{name: "invalid version", response: `{"data":{"data":null,"metadata":{"version":0}}}`, wantError: ErrUnexpectedDataFormat},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var writes atomic.Int32

			client := newTestVaultClient(t, func(method, _ string, body []byte) (int, string) {
				if method == http.MethodGet {
					return http.StatusNotFound, tt.response
				}

				writes.Add(1)

				var payload map[string]interface{}
				assert.NoError(t, json.Unmarshal(body, &payload))
				assert.Equal(t, map[string]interface{}{"cas": float64(3)}, payload["options"])
				assert.Equal(t, map[string]interface{}{"default-security-key": "candidate"}, payload["data"])

				return http.StatusOK, `{"data":{}}`
			})

			_, readErr := client.GetKeyValue("default-security-key")
			key, err := client.GetOrCreateKeyValue("default-security-key", "candidate")

			if tt.wantError != nil {
				assert.ErrorIs(t, readErr, tt.wantError)
				assert.ErrorIs(t, err, tt.wantError)
				assert.Zero(t, writes.Load())

				return
			}

			assert.ErrorIs(t, readErr, ErrSecretNotFound)
			assert.NoError(t, err)
			assert.Equal(t, "candidate", key)
			assert.EqualValues(t, 1, writes.Load())
		})
	}
}

func TestGetOrCreateKeyValueMalformedState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		response  string
		wantError error
	}{
		{
			name:      "missing data field",
			response:  `{"data":{"metadata":{"version":3}}}`,
			wantError: ErrUnexpectedDataFormat,
		},
		{
			name:      "data is not a map",
			response:  `{"data":{"data":"corrupt","metadata":{"version":3}}}`,
			wantError: ErrUnexpectedDataFormat,
		},
		{
			name:      "stored key is not a string",
			response:  `{"data":{"data":{"default-security-key":42},"metadata":{"version":3}}}`,
			wantError: ErrValueNotString,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var writes atomic.Int32

			client := newTestVaultClient(t, func(method, _ string, _ []byte) (int, string) {
				if method == http.MethodGet {
					return http.StatusOK, tt.response
				}

				writes.Add(1)

				return http.StatusOK, `{"data":{}}`
			})

			_, err := client.GetOrCreateKeyValue("default-security-key", "candidate")
			assert.ErrorIs(t, err, tt.wantError)
			assert.Zero(t, writes.Load(), "malformed state must not be overwritten")
		})
	}
}

func TestGetOrCreateKeyValueConcurrentCallers(t *testing.T) {
	t.Parallel()

	var mutex sync.Mutex

	var version, initialReads int

	var stored string

	initialReadsDone := make(chan struct{})
	client := newTestVaultClient(t, func(method, _ string, body []byte) (int, string) {
		mutex.Lock()
		if method == http.MethodGet && initialReads < 2 {
			initialReads++
			if initialReads == 2 {
				close(initialReadsDone)
			}
			mutex.Unlock()
			<-initialReadsDone

			return http.StatusNotFound, `{"errors":[]}`
		}
		defer mutex.Unlock()

		if method == http.MethodGet {
			response, err := json.Marshal(map[string]interface{}{"data": map[string]interface{}{
				"data": map[string]string{"default-security-key": stored}, "metadata": map[string]int{"version": version},
			}})
			assert.NoError(t, err)

			return http.StatusOK, string(response)
		}

		var payload struct {
			Data    map[string]string `json:"data"`
			Options struct {
				CAS int `json:"cas"`
			} `json:"options"`
		}
		assert.NoError(t, json.Unmarshal(body, &payload))

		if payload.Options.CAS != version {
			return http.StatusBadRequest, `{"errors":["check-and-set parameter did not match the current version"]}`
		}

		stored = payload.Data["default-security-key"]
		version++

		return http.StatusOK, `{"data":{}}`
	})

	type result struct {
		key string
		err error
	}

	results := make(chan result, 2)

	for _, candidate := range []string{"first-key", "second-key"} {
		go func(candidate string) {
			key, err := client.GetOrCreateKeyValue("default-security-key", candidate)
			results <- result{key: key, err: err}
		}(candidate)
	}

	first, second := <-results, <-results
	assert.NoError(t, first.err)
	assert.NoError(t, second.err)
	assert.Contains(t, []string{"first-key", "second-key"}, first.key)
	assert.Equal(t, first.key, second.key)
	assert.Equal(t, first.key, stored)
	assert.Equal(t, 1, version)
}

func TestSetKeyValue_FieldBasedSuccessAndMerge(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, reqPath string, body []byte) (int, string) {
		switch method {
		case http.MethodGet:
			assert.Equal(t, "/v1/secret/data/console/keys", reqPath)

			return http.StatusOK, `{"data":{"data":{"existing":"keep"},"metadata":{"version":3}}}`
		case http.MethodPut:
			assert.Equal(t, "/v1/secret/data/console/keys", reqPath)

			var payload struct {
				Data    map[string]string `json:"data"`
				Options struct {
					CAS int `json:"cas"`
				} `json:"options"`
			}

			err := json.Unmarshal(body, &payload)
			assert.NoError(t, err)
			assert.Equal(t, "keep", payload.Data["existing"])
			assert.Equal(t, "new-value", payload.Data["new-key"])
			assert.Equal(t, 3, payload.Options.CAS)

			return http.StatusOK, `{"data":{}}`
		default:
			return http.StatusMethodNotAllowed, `{"errors":["unexpected method"]}`
		}
	})

	err := client.SetKeyValue("new-key", "new-value")
	assert.NoError(t, err)
}

func TestSetKeyValue_FieldBasedReadErrorDoesNotWrite(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusInternalServerError, http.StatusForbidden} {
		status := status
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			var writes atomic.Int32

			client := newTestVaultClient(t, func(method, reqPath string, _ []byte) (int, string) {
				assert.Equal(t, "/v1/secret/data/console/keys", reqPath)

				if method != http.MethodGet {
					writes.Add(1)
				}

				return status, `{"errors":["read failed"]}`
			})
			client.client.SetMaxRetries(0)

			err := client.SetKeyValue("new-key", "new-value")
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "read failed")
			assert.Zero(t, writes.Load(), "failed read must not be followed by a write")
		})
	}
}

func TestSetKeyValue_FieldBasedSecretNotFoundCreatesSecret(t *testing.T) {
	t.Parallel()

	var writes atomic.Int32

	client := newTestVaultClient(t, func(method, reqPath string, body []byte) (int, string) {
		assert.Equal(t, "/v1/secret/data/console/keys", reqPath)

		switch method {
		case http.MethodGet:
			return http.StatusNotFound, `{"errors":[]}`
		case http.MethodPut:
			writes.Add(1)

			var payload struct {
				Data    map[string]string `json:"data"`
				Options struct {
					CAS int `json:"cas"`
				} `json:"options"`
			}

			assert.NoError(t, json.Unmarshal(body, &payload))
			assert.Equal(t, map[string]string{"new-key": "new-value"}, payload.Data)
			assert.Equal(t, 0, payload.Options.CAS)

			return http.StatusOK, `{"data":{}}`
		default:
			return http.StatusMethodNotAllowed, `{"errors":["unexpected method"]}`
		}
	})

	err := client.SetKeyValue("new-key", "new-value")
	assert.NoError(t, err)
	assert.EqualValues(t, 1, writes.Load())
}

func TestFieldKeyValueConflictPreservesEncryptionKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		remove bool
	}{
		{name: "set field"},
		{name: "delete field", remove: true},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var mutex sync.Mutex

			version := 1
			writes := 0
			stored := map[string]string{"other": "keep", "target": "old"}

			client := newTestVaultClient(t, func(method, _ string, body []byte) (int, string) {
				mutex.Lock()
				defer mutex.Unlock()

				if method == http.MethodGet {
					response, err := json.Marshal(map[string]interface{}{"data": map[string]interface{}{
						"data": stored, "metadata": map[string]int{"version": version},
					}})
					assert.NoError(t, err)

					return http.StatusOK, string(response)
				}

				var payload struct {
					Data    map[string]string `json:"data"`
					Options struct {
						CAS int `json:"cas"`
					} `json:"options"`
				}

				assert.Equal(t, http.MethodPut, method)
				assert.NoError(t, json.Unmarshal(body, &payload))

				writes++
				if writes == 1 {
					assert.Equal(t, 1, payload.Options.CAS)

					stored["default-security-key"] = "encryption-key"
					version++

					return http.StatusBadRequest, `{"errors":["check-and-set parameter did not match the current version"]}`
				}

				assert.Equal(t, version, payload.Options.CAS)
				stored = payload.Data
				version++

				return http.StatusOK, `{"data":{}}`
			})

			var err error
			if tt.remove {
				err = client.DeleteKeyValue("target")
			} else {
				err = client.SetKeyValue("target", "new")
			}

			assert.NoError(t, err)

			mutex.Lock()
			defer mutex.Unlock()

			assert.Equal(t, 2, writes)
			assert.Equal(t, "encryption-key", stored["default-security-key"])
			assert.Equal(t, "keep", stored["other"])

			assertFieldKeyValueResult(t, stored, tt.remove)
		})
	}
}

func assertFieldKeyValueResult(t *testing.T, stored map[string]string, remove bool) {
	t.Helper()

	if remove {
		assert.NotContains(t, stored, "target")
	} else {
		assert.Equal(t, "new", stored["target"])
	}
}

func TestFieldKeyValueConflictRetryLimit(t *testing.T) {
	t.Parallel()

	var writes atomic.Int32

	client := newTestVaultClient(t, func(method, _ string, _ []byte) (int, string) {
		if method == http.MethodGet {
			return http.StatusOK, `{"data":{"data":{"target":"old"},"metadata":{"version":1}}}`
		}

		writes.Add(1)

		return http.StatusBadRequest, `{"errors":["check-and-set parameter did not match the current version"]}`
	})

	err := client.SetKeyValue("target", "new")
	assert.ErrorIs(t, err, ErrSecretUpdate)
	assert.EqualValues(t, 5, writes.Load())
}

func TestDeleteKeyValue_PathBasedSuccess(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, reqPath string, _ []byte) (int, string) {
		assert.Equal(t, http.MethodDelete, method)
		assert.Equal(t, "/v1/secret/metadata/console/certs/root", reqPath)

		return http.StatusNoContent, ``
	})

	err := client.DeleteKeyValue("certs/root")
	assert.NoError(t, err)
}

func TestDeleteKeyValue_RepeatedSeparatorsAreNormalized(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, reqPath string, _ []byte) (int, string) {
		assert.Equal(t, http.MethodDelete, method)
		assert.Equal(t, "/v1/secret/metadata/console/certs/root", reqPath)

		return http.StatusNoContent, ``
	})

	err := client.DeleteKeyValue("certs//root")
	assert.NoError(t, err)
}

func TestDeleteKeyValue_FieldBasedReadError(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusInternalServerError, `{"errors":["backend down"]}`
	})

	err := client.DeleteKeyValue("device-password")
	assert.Error(t, err)
}

func TestDeleteKeyValue_FieldBasedSecretNotFound(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusNotFound, `{"errors":[]}`
	})

	err := client.DeleteKeyValue("device-password")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrSecretNotFound), "expected ErrSecretNotFound, got %v", err)
}

func TestDeleteKeyValue_FieldBasedUnexpectedDataFormat(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, _ string, _ []byte) (int, string) {
		switch method {
		case http.MethodGet:
			return http.StatusOK, `{"data":{"not_data":{"k":"v"}}}`
		case http.MethodPut:
			return http.StatusOK, `{"data":{}}`
		default:
			return http.StatusMethodNotAllowed, `{"errors":["unexpected method"]}`
		}
	})

	err := client.DeleteKeyValue("device-password")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrUnexpectedDataFormat), "expected ErrUnexpectedDataFormat, got %v", err)
}

func TestDeleteKeyValue_FieldBasedSuccess(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, _ string, body []byte) (int, string) {
		switch method {
		case http.MethodGet:
			return http.StatusOK, `{"data":{"data":{"device-password":"secret","other":"keep"},"metadata":{"version":3}}}`
		case http.MethodPut:
			assert.Contains(t, string(body), `"other":"keep"`)
			assert.False(t, strings.Contains(string(body), "device-password"))

			return http.StatusOK, `{"data":{}}`
		default:
			return http.StatusMethodNotAllowed, `{"errors":["unexpected method"]}`
		}
	})

	err := client.DeleteKeyValue("device-password")
	assert.NoError(t, err)
}

func TestDeleteKeyValue_FieldBasedMissingFieldDoesNotWrite(t *testing.T) {
	t.Parallel()

	var writes atomic.Int32

	client := newTestVaultClient(t, func(method, _ string, _ []byte) (int, string) {
		if method == http.MethodPut {
			writes.Add(1)
		}

		return http.StatusOK, `{"data":{"data":{"other":"keep"},"metadata":{"version":3}}}`
	})

	assert.NoError(t, client.DeleteKeyValue("device-password"))
	assert.Zero(t, writes.Load())
}

func TestDeleteKeyValue_FieldBasedConcurrentDeleteDoesNotRewrite(t *testing.T) {
	t.Parallel()

	var reads, writes atomic.Int32

	client := newTestVaultClient(t, func(method, _ string, _ []byte) (int, string) {
		if method == http.MethodPut {
			writes.Add(1)

			return http.StatusBadRequest, `{"errors":["version conflict"]}`
		}

		if reads.Add(1) == 1 {
			return http.StatusOK, `{"data":{"data":{"device-password":"secret"},"metadata":{"version":1}}}`
		}

		return http.StatusOK, `{"data":{"data":{"other":"keep"},"metadata":{"version":2}}}`
	})

	assert.NoError(t, client.DeleteKeyValue("device-password"))
	assert.EqualValues(t, 2, reads.Load())
	assert.EqualValues(t, 1, writes.Load())
}

func TestGetObject_Success(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, reqPath string, _ []byte) (int, string) {
		assert.Equal(t, http.MethodGet, method)
		assert.Equal(t, "/v1/secret/data/console/certs/root", reqPath)

		return http.StatusOK, `{"data":{"data":{"cert":"pem-data","version":7}}}`
	})

	obj, err := client.GetObject("certs/root")
	assert.NoError(t, err)
	assert.Equal(t, map[string]string{"cert": "pem-data"}, obj)
}

func TestGetObject_SecretNotFound(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusNotFound, `{"errors":[]}`
	})

	_, err := client.GetObject("certs/root")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrSecretNotFound), "expected ErrSecretNotFound, got %v", err)
}

func TestGetObject_UnexpectedDataFormat(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(_, _ string, _ []byte) (int, string) {
		return http.StatusOK, `{"data":{"not_data":{"cert":"pem"}}}`
	})

	_, err := client.GetObject("certs/root")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrUnexpectedDataFormat), "expected ErrUnexpectedDataFormat, got %v", err)
}

func TestSetObject_Success(t *testing.T) {
	t.Parallel()

	client := newTestVaultClient(t, func(method, reqPath string, body []byte) (int, string) {
		assert.Equal(t, http.MethodPut, method)
		assert.Equal(t, "/v1/secret/data/console/certs/root", reqPath)
		assert.Contains(t, string(body), `"cert":"pem-data"`)
		assert.Contains(t, string(body), `"key":"key-data"`)

		return http.StatusOK, `{"data":{}}`
	})

	err := client.SetObject("certs/root", map[string]string{"cert": "pem-data", "key": "key-data"})
	assert.NoError(t, err)
}

func TestGetObject_RequiresPathKey(t *testing.T) {
	t.Parallel()

	client := &Client{path: DefaultSecretPath}

	_, err := client.GetObject("certs")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)
	assert.Contains(t, err.Error(), "must contain '/'")
}

func TestSetObject_RequiresPathKey(t *testing.T) {
	t.Parallel()

	client := &Client{path: DefaultSecretPath}

	err := client.SetObject("certs", map[string]string{"cert": "pem-data"})
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidPathKey), "expected ErrInvalidPathKey, got %v", err)
	assert.Contains(t, err.Error(), "must contain '/'")
}
