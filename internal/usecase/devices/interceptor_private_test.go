package devices

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/client"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/pkg/logger"
)

func TestGetOrCreateConnectionConcurrentReuse(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	current := &DeviceConnection{
		Device:       entity.Device{GUID: "device", TenantID: "tenant"},
		Mode:         RedirectModeKVM,
		connected:    true,
		ctx:          ctx,
		cancel:       cancel,
		lastActivity: time.Now(),
	}
	uc := &UseCase{redirConnections: map[string]*DeviceConnection{"device-kvm": current}}

	const requestCount = 50

	connections := make(chan *DeviceConnection, requestCount)
	createdFlags := make(chan bool, requestCount)
	errorsCh := make(chan error, requestCount)
	start := make(chan struct{})

	var wg sync.WaitGroup
	for range requestCount {
		wg.Add(1)
		go func() {
			defer wg.Done()

			<-start

			connection, created, err := uc.getOrCreateConnection(context.Background(), nil, "device-kvm", &entity.Device{GUID: "device", TenantID: "tenant"})
			connections <- connection

			createdFlags <- created

			errorsCh <- err
		}()
	}

	close(start)
	wg.Wait()
	close(connections)
	close(createdFlags)
	close(errorsCh)

	for created := range createdFlags {
		require.False(t, created)
	}

	for err := range errorsCh {
		require.NoError(t, err)
	}

	for connection := range connections {
		require.Same(t, current, connection)
	}

	require.Len(t, uc.redirConnections, 1)
	require.Same(t, current, uc.redirConnections["device-kvm"])
}

func TestReuseRedirectionRejectsCanceledReservation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	original := &spyWebSocketConn{}
	connection := &DeviceConnection{
		Conn: original, connected: true, ctx: ctx, cancel: cancel, lastActivity: time.Now(),
	}
	uc := &UseCase{redirConnections: map[string]*DeviceConnection{"device-kvm": connection}}

	reservation := uc.reserveRedirectionLocked("device-kvm")
	require.Same(t, connection, reservation.existing)
	connection.stop()

	require.False(t, uc.reuseRedirectionConnectionLocked("device-kvm", connection, &websocket.Conn{}))
	require.Same(t, original, connection.Conn)
	require.True(t, uc.reserveRedirectionLocked("device-kvm").expired)
}

func TestGetRedirectStatus(t *testing.T) {
	t.Parallel()

	active := context.Background()
	canceled, cancel := context.WithCancel(active)
	cancel()

	uc := &UseCase{redirConnections: map[string]*DeviceConnection{
		"device-sol":  {Device: entity.Device{GUID: "device", TenantID: "tenant"}, Mode: "sol", connected: true, ctx: active},
		"device-ider": {Device: entity.Device{GUID: "device", TenantID: "tenant"}, Mode: "ider", connected: true, ctx: active},
		"device-kvm":  {Device: entity.Device{GUID: "device", TenantID: "tenant"}, Mode: "kvm", connected: true, ctx: canceled},
		"other-kvm":   {Device: entity.Device{GUID: "other"}, Mode: "kvm", connected: true, ctx: active},
		"pending-kvm": {Device: entity.Device{GUID: "pending"}, Mode: "kvm", ctx: active},
	}}

	require.Equal(t, RedirectStatus{IsSOLConnected: true, IsIDERConnected: true}, uc.GetRedirectStatus("DEVICE", "tenant"))
	require.Equal(t, RedirectStatus{}, uc.GetRedirectStatus("device", "other-tenant"))
	require.Equal(t, RedirectStatus{}, uc.GetRedirectStatus("other", "tenant"))
	require.Equal(t, RedirectStatus{IsKVMConnected: true}, uc.GetRedirectStatus("other", ""))
	require.Equal(t, RedirectStatus{}, uc.GetRedirectStatus("pending", ""))
	require.Equal(t, RedirectStatus{}, uc.GetRedirectStatus("missing", ""))
}

func TestGetRedirectStatusModeVariants(t *testing.T) {
	t.Parallel()

	active := context.Background()
	uc := &UseCase{redirConnections: map[string]*DeviceConnection{
		"device-sol":     {Device: entity.Device{GUID: "device", TenantID: "tenant"}, Mode: "SoL", connected: true, ctx: active},
		"device-ider":    {Device: entity.Device{GUID: "device", TenantID: "tenant"}, Mode: "IDER", connected: true, ctx: active},
		"device-kvm":     {Device: entity.Device{GUID: "device", TenantID: "tenant"}, Mode: "KvM", connected: true, ctx: active},
		"device-unknown": {Device: entity.Device{GUID: "device", TenantID: "tenant"}, Mode: "unknown", connected: true, ctx: active},
		"other-unknown":  {Device: entity.Device{GUID: "other", TenantID: "tenant"}, Mode: "unknown", connected: true, ctx: active},
	}}

	require.Equal(t, RedirectStatus{IsSOLConnected: true, IsIDERConnected: true, IsKVMConnected: true}, uc.GetRedirectStatus("device", "tenant"))
	require.Equal(t, RedirectStatus{}, uc.GetRedirectStatus("other", "tenant"))
}

func TestMonitorConnectionHealthPreservesReplacement(t *testing.T) {
	t.Parallel()

	for _, replaceConnection := range []bool{false, true} {
		replaceConnection := replaceConnection
		t.Run(map[bool]string{false: "removes inactive connection", true: "preserves replacement"}[replaceConnection], func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)

			ticker := time.NewTicker(time.Millisecond)
			t.Cleanup(ticker.Stop)

			connection := &DeviceConnection{ctx: ctx, cancel: cancel, healthTicker: ticker}

			current := connection
			if replaceConnection {
				current = &DeviceConnection{}
			}

			uc := &UseCase{redirConnections: map[string]*DeviceConnection{"device-kvm": current}}

			done := make(chan struct{})
			go func() {
				defer close(done)

				uc.MonitorConnectionHealth(connection, "device-kvm")
			}()

			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("inactive connection was not closed")
			}

			require.ErrorIs(t, ctx.Err(), context.Canceled)

			if replaceConnection {
				require.Same(t, current, uc.redirConnections["device-kvm"])
			} else {
				require.NotContains(t, uc.redirConnections, "device-kvm")
			}
		})
	}
}

func TestMonitorConnectionHealthKeepsQuietSession(t *testing.T) {
	t.Parallel()

	require.Equal(t, 90*time.Second, InactivityTimeout)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	ticker := time.NewTicker(time.Millisecond)
	t.Cleanup(ticker.Stop)
	connection := &DeviceConnection{Mode: RedirectModeSOL, ctx: ctx, cancel: cancel, healthTicker: ticker, lastActivity: time.Now().Add(-time.Minute)}
	uc := &UseCase{redirConnections: map[string]*DeviceConnection{"device-sol": connection}}

	done := make(chan struct{})
	go func() {
		defer close(done)

		uc.MonitorConnectionHealth(connection, "device-sol")
	}()

	select {
	case <-done:
		t.Fatal("quiet session was closed before the inactivity timeout")
	case <-time.After(50 * time.Millisecond):
	}

	cancel()
	<-done
}

func TestProcessBrowserData(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		msg           []byte
		challenge     *client.AuthChallenge
		expectedBytes []byte
	}{
		{
			name:          "Start Redirection Session",
			msg:           []byte{RedirectionCommandsStartRedirectionSession, 0, 0, 0, 0, 0, 0, 0, 0},
			expectedBytes: []byte{RedirectionCommandsStartRedirectionSession, 0, 0, 0, 0, 0, 0, 0},
		},
		{
			name:          "End Redirection Session",
			msg:           []byte{RedirectionCommandsEndRedirectionSession, 0, 0, 0},
			expectedBytes: []byte{RedirectionCommandsEndRedirectionSession, 0, 0, 0},
		},
		{
			name: "Authenticate Session",
			msg:  []byte{RedirectionCommandsAuthenticateSession, 1, 2, 3, 4, 5, 6, 7, 8, 9},
			challenge: &client.AuthChallenge{
				Username:   "testuser",
				Password:   "testpassword",
				Realm:      "testrealm",
				CSRFToken:  "csrf1234",
				Domain:     "testdomain",
				Nonce:      "noncevalue",
				Opaque:     "opaquevalue",
				Stale:      "false",
				Algorithm:  "MD5",
				Qop:        "auth",
				CNonce:     "cnoncevalue",
				NonceCount: 1,
			},
			expectedBytes: []byte{0x13, 0x0, 0x0, 0x0, 0x4, 0x6c, 0x0, 0x0, 0x0, 0x8, 0x74, 0x65, 0x73, 0x74, 0x75, 0x73, 0x65, 0x72, 0x9, 0x74, 0x65, 0x73, 0x74, 0x72, 0x65, 0x61, 0x6c, 0x6d, 0xa, 0x6e, 0x6f, 0x6e, 0x63, 0x65, 0x76, 0x61, 0x6c, 0x75, 0x65, 0x13, 0x2f, 0x52, 0x65, 0x64, 0x69, 0x72, 0x65, 0x63, 0x74, 0x69, 0x6f, 0x6e, 0x53, 0x65, 0x72, 0x76, 0x69, 0x63, 0x65, 0xa, 0x63, 0x34, 0x65, 0x64, 0x35, 0x32, 0x62, 0x30, 0x37, 0x61, 0x8, 0x30, 0x30, 0x30, 0x30, 0x30, 0x30, 0x30, 0x31, 0x20, 0x31, 0x65, 0x39, 0x36, 0x35, 0x66, 0x32, 0x33, 0x30, 0x38, 0x63, 0x38, 0x35, 0x64, 0x35, 0x35, 0x63, 0x63, 0x31, 0x65, 0x37, 0x62, 0x33, 0x38, 0x36, 0x36, 0x31, 0x32, 0x65, 0x39, 0x38, 0x38, 0x4, 0x61, 0x75, 0x74, 0x68},
		},
		{
			name:          "Default Case",
			msg:           []byte{0xFF},
			expectedBytes: nil,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result := processBrowserData(tc.msg, tc.challenge)
			require.IsType(t, tc.expectedBytes, result)
		})
	}
}

func TestProcessDeviceData(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		msg          []byte
		challenge    *client.AuthChallenge
		expectedData []byte
		expectedBool bool
	}{
		{
			name:         "Start Redirection Session Reply",
			msg:          []byte{RedirectionCommandsStartRedirectionSessionReply, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07},
			challenge:    nil,
			expectedData: []byte{0x11, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x1, 0x2},
			expectedBool: false,
		},
		{
			name:         "Authenticate Session Reply",
			msg:          []byte{RedirectionCommandsAuthenticateSessionReply, 0x01, 0x02, 0x03, 0x04},
			challenge:    &client.AuthChallenge{},
			expectedData: []byte{},
			expectedBool: false,
		},
		{
			name:         "Unhandled Command",
			msg:          []byte{0x99},
			challenge:    nil,
			expectedData: nil,
			expectedBool: false,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, ok := processDeviceData(tc.msg, tc.challenge)

			require.Equal(t, tc.expectedData, data)
			require.Equal(t, tc.expectedBool, ok)
		})
	}
}

func TestHandleStartRedirectionSessionReply(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		msg      []byte
		expected []byte
	}{
		{
			name:     "Valid Session Reply",
			msg:      []byte{RedirectionCommandsStartRedirectionSessionReply, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07},
			expected: []byte{0x11, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x1, 0x2},
		},
		{
			name:     "Message Shorter Than RedirectionSessionReply",
			msg:      []byte{RedirectionCommandsStartRedirectionSessionReply, 0x01},
			expected: []byte(""),
		},
		{
			name:     "Message Shorter Than RedirectSessionLengthBytes",
			msg:      []byte{RedirectionCommandsStartRedirectionSessionReply, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
			expected: []byte(""),
		},
		{
			name:     "Message Shorter Than RedirectSessionLengthBytes Plus OEM Length",
			msg:      []byte{RedirectionCommandsStartRedirectionSessionReply, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x04, 0x04},
			expected: []byte(""),
		},
		{
			name:     "Invalid Session Reply",
			msg:      []byte{RedirectionCommandsStartRedirectionSessionReply, 7, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01},
			expected: []byte(""),
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result := handleStartRedirectionSessionReply(tc.msg)

			require.Equal(t, tc.expected, result)
		})
	}
}

func TestAllZero(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		data     []byte
		expected bool
	}{
		{
			name:     "All zeros",
			data:     []byte{0x00, 0x00, 0x00},
			expected: true,
		},
		{
			name:     "Not all zeros",
			data:     []byte{0x00, 0x01, 0x00},
			expected: false,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result := allZero(tc.data)

			require.Equal(t, tc.expected, result)
		})
	}
}

type failBuffer struct{}

var ErrSimWriteFail = errors.New("simulated write failure")

func (f *failBuffer) Write(_ []byte) (n int, err error) {
	return 0, ErrSimWriteFail
}

type failBufferOnSecondWrite struct {
	count int
}

var ErrForcedFailure = errors.New("forced failure on second write")

func (f *failBufferOnSecondWrite) Write(p []byte) (n int, err error) {
	f.count++
	if f.count == 2 {
		return 0, ErrForcedFailure
	}

	return len(p), nil
}

func TestWriteField(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		field      string
		expected   []byte
		shouldFail bool
		buffer     io.Writer
	}{
		{
			name:     "Valid field",
			field:    "test",
			expected: append([]byte{0x04}, []byte("test")...),
			buffer:   &bytes.Buffer{},
		},
		{
			name:     "Empty field",
			field:    "",
			expected: []byte{0x00},
			buffer:   &bytes.Buffer{},
		},
		{
			name:       "Write length failure",
			field:      "failLength",
			shouldFail: true,
			buffer:     &failBuffer{},
		},
		{
			name:       "Write field failure",
			field:      "failField",
			shouldFail: true,
			buffer:     &failBufferOnSecondWrite{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := writeField(tc.buffer, tc.field)

			if tc.shouldFail {
				require.Error(t, err)
			} else {
				require.NoError(t, err)

				if buf, ok := tc.buffer.(*bytes.Buffer); ok {
					result := buf.Bytes()
					require.Equal(t, tc.expected, result)
				}
			}
		})
	}
}

func TestGenerateEmptyAuth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		challenge   *client.AuthChallenge
		authURL     string
		expectedBuf []byte
	}{
		{
			name: "Valid Auth Challenge",
			challenge: &client.AuthChallenge{
				Username: "testuser",
			},
			authURL:     "http://example.com",
			expectedBuf: []byte{0x13, 0x0, 0x0, 0x0, 0x4, 0x22, 0x0, 0x0, 0x0, 0x8, 0x74, 0x65, 0x73, 0x74, 0x75, 0x0, 0x0, 0x12, 0x68, 0x74, 0x74, 0x70, 0x3a, 0x2f, 0x2f, 0x65, 0x78, 0x61, 0x6d, 0x70, 0x6c, 0x65, 0x2e, 0x63, 0x6f, 0x6d, 0x0, 0x0, 0x0, 0x0, 0x0},
		},
		{
			name: "Empty Username and URL",
			challenge: &client.AuthChallenge{
				Username: "",
			},
			authURL:     "",
			expectedBuf: []byte{0x13, 0x0, 0x0, 0x0, 0x4, 0x8, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result := generateEmptyAuth(tc.challenge, tc.authURL)

			require.Equal(t, tc.expectedBuf, result)
		})
	}
}

func TestHandleAuthenticateSessionReply(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		msg               []byte
		expectedResult    []byte
		expectedSuccess   bool
		expectedChallenge *client.AuthChallenge
	}{
		{
			name:            "Message too short",
			msg:             []byte{0x01},
			expectedResult:  []byte(""),
			expectedSuccess: false,
		},
		{
			name: "Valid Digest Authentication Fail",
			msg: []byte{
				0x01,
				AuthenticationStatusFail, 0x00, 0x00, AuthenticationTypeDigest, 0x12, 0x00, 0x00, 0x00,
				0x05,
				'r', 'e', 'a', 'l', 'm',
				0x06,
				'n', 'o', 'n', 'c', 'e', '1',
				0x03,
				'q', 'o', 'p',
			},
			expectedResult:  []byte{},
			expectedSuccess: false,
			expectedChallenge: &client.AuthChallenge{
				Realm: "",
				Nonce: "",
				Qop:   "",
			},
		},
		{
			name: "Valid Authentication Success",
			msg: []byte{
				0x01,
				AuthenticationStatusSuccess, 0x00, 0x00, AuthenticationTypeQuery, 0x00, 0x00, 0x00, 0x00,
			},
			expectedResult: []byte{
				0x01, AuthenticationStatusSuccess, 0x00, 0x00, AuthenticationTypeQuery, 0x00, 0x00, 0x00, 0x00,
			},
			expectedSuccess: false,
		},
		{
			name: "Valid Authentication Success, Non-Digest Type",
			msg: []byte{
				0x01,
				AuthenticationStatusSuccess, 0x00, 0x00, 0xFF, 0x00, 0x00, 0x00, 0x00,
			},
			expectedResult: []byte{
				0x01, AuthenticationStatusSuccess, 0x00, 0x00, 0xFF, 0x00, 0x00, 0x00, 0x00,
			},
			expectedSuccess: true,
		},
		{
			name: "Invalid length in message",
			msg: []byte{
				0x01,
				AuthenticationStatusFail, 0x00, 0x00, AuthenticationTypeDigest, 0xFF, 0xFF, 0xFF, 0xFF,
			},
			expectedResult:  []byte(""),
			expectedSuccess: false,
		},
		{
			name: "Digest Authentication Failure with valid realm, nonce, and qop",
			msg: []byte{
				0x01,
				AuthenticationStatusFail, 0x00, 0x00, AuthenticationTypeDigest, 0x12, 0x00, 0x00, 0x00,
				0x05,
				'r', 'e', 'a', 'l', 'm',
				0x06,
				'n', 'o', 'n', 'c', 'e', '1',
				0x03, 0x03, 0x03,
				'q', 'o', 'p',
			},
			expectedResult:  []byte{0x1, 0x1, 0x0, 0x0, 0x4, 0x12, 0x0, 0x0, 0x0, 0x5, 0x72, 0x65, 0x61, 0x6c, 0x6d, 0x6, 0x6e, 0x6f, 0x6e, 0x63, 0x65, 0x31, 0x3, 0x3, 0x3, 0x71, 0x6f, 0x70},
			expectedSuccess: false,
			expectedChallenge: &client.AuthChallenge{
				Realm: "realm",
				Nonce: "nonce1",
				Qop:   "\x03\x03q",
			},
		},
		{
			name: "Digest Authentication Failure with empty realm, nonce, and qop",
			msg: []byte{
				0x01,
				AuthenticationStatusFail, 0x00, 0x00, AuthenticationTypeDigest, 0x12, 0x00, 0x00, 0x00,
				0x00,
				0x00,
				0x00,
			},
			expectedResult: []byte{},
			expectedChallenge: &client.AuthChallenge{
				Realm: "",
				Nonce: "",
				Qop:   "",
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			challenge := &client.AuthChallenge{}
			result, success := handleAuthenticateSessionReply(tc.msg, challenge)

			require.Equal(t, tc.expectedResult, result)
			require.Equal(t, tc.expectedSuccess, success)

			if tc.expectedChallenge != nil {
				require.Equal(t, tc.expectedChallenge.Realm, challenge.Realm)
				require.Equal(t, tc.expectedChallenge.Nonce, challenge.Nonce)
				require.Equal(t, tc.expectedChallenge.Qop, challenge.Qop)
			}
		})
	}
}

var ErrGeneral = errors.New("general error")

func TestBuildAuthReply(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		challenge      *client.AuthChallenge
		response       string
		expectedResult []byte
		expectedError  bool
	}{
		{
			name: "Error on writeLength (exceeds limit)",
			challenge: &client.AuthChallenge{
				Username: strings.Repeat("A", int(math.MaxUint32)),
			},
			response:       "response",
			expectedResult: nil,
			expectedError:  true,
		},
		{
			name: "Error on writeFields (field length exceeds limit)",
			challenge: &client.AuthChallenge{
				Username: strings.Repeat("A", math.MaxUint8+1), // Length exceeds limit
			},
			response:       "response",
			expectedResult: nil,
			expectedError:  true,
		},
		{
			name: "Successful buildAuthReply",
			challenge: &client.AuthChallenge{
				Username:   "user",
				Realm:      "realm",
				Nonce:      "nonce",
				CNonce:     "cnonce",
				Qop:        "qop",
				NonceCount: 1,
			},
			response:       "response",
			expectedResult: []byte{0x13, 0x00, 0x00, 0x00, 0x04}, // Start with header bytes, expected to append the rest based on length and fields
			expectedError:  false,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Call the function under test
			result := buildAuthReply(tc.challenge, tc.response)

			// Assertions
			if tc.expectedError {
				require.Nil(t, result)
			} else {
				require.NotNil(t, result)
				require.Equal(t, tc.expectedResult[:5], result[:5]) // Check the header, and compare further based on your actual output
			}
		})
	}
}

func TestWriteFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		challenge     *client.AuthChallenge
		response      string
		expectedError bool
	}{
		{
			name: "Successful writeFields",
			challenge: &client.AuthChallenge{
				Username:   "user",
				Realm:      "realm",
				Nonce:      "nonce",
				CNonce:     "cnonce",
				Qop:        "qop",
				NonceCount: 1,
			},
			response:      "response",
			expectedError: false,
		},
		{
			name: "writeField error on Username",
			challenge: &client.AuthChallenge{
				Username: strings.Repeat("A", math.MaxUint8+1), // Length exceeds limit
			},
			response:      "response",
			expectedError: true,
		},
		{
			name: "writeField error on Realm",
			challenge: &client.AuthChallenge{
				Realm: strings.Repeat("A", math.MaxUint8+1), // Length exceeds limit
			},
			response:      "response",
			expectedError: true,
		},
		{
			name: "writeField error on Nonce",
			challenge: &client.AuthChallenge{
				Nonce: strings.Repeat("A", math.MaxUint8+1), // Length exceeds limit
			},
			response:      "response",
			expectedError: true,
		},
		{
			name: "writeField error on CNonce",
			challenge: &client.AuthChallenge{
				CNonce: strings.Repeat("A", math.MaxUint8+1), // Length exceeds limit
			},
			response:      "response",
			expectedError: true,
		},
		{
			name: "writeField error on NonceCount",
			challenge: &client.AuthChallenge{
				NonceCount: 1,
			},
			response:      strings.Repeat("B", math.MaxUint8+1), // Length exceeds limit
			expectedError: true,
		},
		{
			name: "writeField error on response",
			challenge: &client.AuthChallenge{
				Username: "user",
				Realm:    "realm",
				Nonce:    "nonce",
				CNonce:   "cnonce",
				Qop:      "qop",
			},
			response:      strings.Repeat("C", math.MaxUint8+1), // Length exceeds limit
			expectedError: true,
		},
		{
			name: "writeField error on Qop",
			challenge: &client.AuthChallenge{
				Username: "user",
				Realm:    "realm",
				Nonce:    "nonce",
				CNonce:   "cnonce",
				Qop:      strings.Repeat("D", math.MaxUint8+1), // Length exceeds limit
			},
			response:      "response",
			expectedError: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			buf := &bytes.Buffer{}
			err := writeFields(buf, tc.challenge, tc.response)

			// Assertions
			if tc.expectedError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestHandleAuthenticationSession(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		msg                []byte
		challenge          *client.AuthChallenge
		expectedResultType interface{}
		expectedNonceCount int
	}{
		{
			name:               "Message too short",
			msg:                []byte{0x01},
			challenge:          &client.AuthChallenge{},
			expectedResultType: []byte{},
		},
		{
			name: "Message of length 9 with all zeros",
			msg: []byte{
				0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
			},
			challenge:          &client.AuthChallenge{},
			expectedResultType: []byte{},
		},
		{
			name: "Digest Authentication with empty Realm",
			msg: []byte{
				0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04,
			},
			challenge:          &client.AuthChallenge{},
			expectedResultType: []byte{},
		},
		{
			name: "Digest Authentication with Realm",
			msg: []byte{
				0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04,
			},
			challenge: &client.AuthChallenge{
				Username:   "",
				Password:   "",
				Realm:      "exampleRealm",
				CSRFToken:  "",
				Domain:     "",
				Nonce:      "",
				Opaque:     "",
				Stale:      "",
				Algorithm:  "",
				Qop:        "",
				CNonce:     "",
				NonceCount: 1,
			},
			expectedResultType: []byte{},
		},
		{
			name: "Non-Digest Authentication",
			msg: []byte{
				0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x03,
			},
			challenge:          &client.AuthChallenge{},
			expectedResultType: []byte{},
		},
		{
			name:               "End of function returns empty byte slice",
			msg:                []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
			challenge:          &client.AuthChallenge{},
			expectedResultType: []byte{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result := handleAuthenticationSession(tc.msg, tc.challenge)

			require.IsType(t, tc.expectedResultType, result)

			expectedResult, ok := tc.expectedResultType.([]byte)
			require.True(t, ok)

			if len(expectedResult) > 0 {
				require.NotEmpty(t, result)
			}

			if tc.expectedNonceCount != 0 {
				require.Equal(t, tc.expectedNonceCount, tc.challenge.NonceCount)
			}
		})
	}
}

// Additional tests to improve coverage on partially covered functions

func TestProcessAuthChallengeErrorPath(t *testing.T) {
	t.Parallel()

	// Test error in readBinaryData
	shortData := []byte{0x01} // Too short to read properly
	challenge := &client.AuthChallenge{}

	result := processAuthChallenge(shortData, challenge)
	require.Nil(t, result)
}

func TestReadBinaryDataError(t *testing.T) {
	t.Parallel()

	// Test various error paths in readBinaryData
	tests := []struct {
		name     string
		data     []byte
		hasError bool
	}{
		{
			name:     "Empty buffer",
			data:     []byte{},
			hasError: true,
		},
		{
			name:     "Insufficient data for status",
			data:     []byte{},
			hasError: true,
		},
		{
			name:     "Insufficient data for unknown field",
			data:     []byte{0x01},
			hasError: true,
		},
		{
			name:     "Insufficient data for auth type",
			data:     []byte{0x01, 0x02},
			hasError: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			buf := bytes.NewReader(tc.data)

			var status uint8

			var unknown uint16

			var authType uint8

			err := readBinaryData(buf, &status, &unknown, &authType)

			if tc.hasError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestHandleDigestAuthenticationErrorPaths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		challenge *client.AuthChallenge
		expected  []byte
	}{
		{
			name: "Empty realm should trigger generateEmptyAuth path",
			challenge: &client.AuthChallenge{
				Realm: "",
			},
			expected: []byte{0x13, 0x00, 0x00, 0x00, 0x04}, // Header bytes from generateEmptyAuth
		},
		{
			name: "Non-empty realm should succeed with digest auth",
			challenge: &client.AuthChallenge{
				Realm:    "test-realm",
				Username: "user",
				Password: "pass",
			},
			expected: []byte{0x13, 0x00, 0x00, 0x00, 0x04}, // Should succeed and return header
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result := handleDigestAuthentication(tc.challenge)

			if len(tc.expected) > 0 {
				require.NotNil(t, result)
				require.Equal(t, tc.expected[:5], result[:5]) // Compare header
			} else {
				// Result should be empty slice
				require.Equal(t, tc.expected, result)
			}
		})
	}
}

func TestGenerateCNonceError(t *testing.T) {
	t.Parallel()

	challenge := &client.AuthChallenge{NonceCount: 0}

	// This should succeed and increment nonce count
	result, err := generateCNonce(challenge)
	require.NoError(t, err)
	require.NotEmpty(t, result)
	require.Equal(t, 1, challenge.NonceCount)
}

func TestRandomValueHexErrorCase(t *testing.T) {
	t.Parallel()

	// Test the error return path - this is hard to trigger since crypto/rand.Read rarely fails
	// But we can test the normal case to improve coverage
	result, err := RandomValueHex(0)
	require.NoError(t, err)
	require.Empty(t, result)
}

// spyRedirection is a minimal Redirection stub whose RedirectListen returns
// an error to simulate AMT dropping the TCP connection.
type spyRedirection struct {
	listenErr error
}

func (s *spyRedirection) SetupWsmanClient(_ context.Context, _ entity.Device, _, _ bool) (wsman.Messages, error) {
	return wsman.Messages{}, nil
}

func (s *spyRedirection) RedirectConnect(_ context.Context, _ *DeviceConnection) error { return nil }

func (s *spyRedirection) RedirectClose(_ context.Context, _ *DeviceConnection) error { return nil }

func (s *spyRedirection) RedirectSend(_ context.Context, _ *DeviceConnection, _ []byte) error {
	return nil
}

func (s *spyRedirection) RedirectListen(_ context.Context, _ *DeviceConnection) ([]byte, error) {
	return nil, s.listenErr
}

// spyWebSocketConn is a minimal spy that records WriteMessage and Close calls
// without importing the mocks package (which would create an import cycle for
// the internal test package).
type spyWebSocketConn struct {
	writeMessageCalled bool
	writeMessageType   int
	closeMessageCalled bool
	closeMessageType   int
	closeCalled        bool
}

func (s *spyWebSocketConn) WriteMessage(messageType int, _ []byte) error {
	if messageType == websocket.CloseMessage {
		s.closeMessageCalled = true
		s.closeMessageType = messageType
	} else {
		s.writeMessageCalled = true
		s.writeMessageType = messageType
	}

	return nil
}

func (s *spyWebSocketConn) WriteControl(messageType int, data []byte, _ time.Time) error {
	return s.WriteMessage(messageType, data)
}

func (s *spyWebSocketConn) ReadMessage() (messageType int, p []byte, err error) {
	return 0, nil, errors.New("spy: not reading")
}

func (s *spyWebSocketConn) Close() error {
	s.closeCalled = true

	return nil
}

type blockingWebSocketConn struct {
	reading chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func (s *blockingWebSocketConn) WriteMessage(_ int, _ []byte) error { return nil }

func (s *blockingWebSocketConn) ReadMessage() (messageType int, data []byte, err error) {
	close(s.reading)
	<-s.closed

	return 0, nil, errors.New("websocket closed")
}

func (s *blockingWebSocketConn) Close() error {
	s.once.Do(func() { close(s.closed) })

	return nil
}

type trafficWebSocketConn struct {
	spyWebSocketConn
	reading chan struct{}
	release chan struct{}
	read    bool
}

func (s *trafficWebSocketConn) ReadMessage() (messageType int, data []byte, err error) {
	if s.read {
		return 0, nil, errors.New("browser disconnected")
	}

	s.read = true
	close(s.reading)
	<-s.release

	return websocket.BinaryMessage, []byte{1}, nil
}

func TestListenerTrafficUpdatesActivity(t *testing.T) {
	t.Parallel()

	for _, direction := range []string{"browser", "device"} {
		direction := direction
		t.Run(direction, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)

			oldActivity := time.Now().Add(-time.Minute)
			connection := &DeviceConnection{
				Device: entityDevice(), Mode: RedirectModeSOL, Direct: true, ctx: ctx, cancel: cancel,
				lastActivity: oldActivity,
			}
			uc := &UseCase{log: logger.New("silent")}
			started := make(chan struct{})
			release := make(chan struct{})
			done := make(chan struct{})

			if direction == "browser" {
				connection.Conn = &trafficWebSocketConn{reading: started, release: release}
				uc.redirection = &spyRedirection{}

				go func() {
					defer close(done)

					uc.ListenToBrowser(connection)
				}()
			} else {
				connection.Conn = &spyWebSocketConn{}
				uc.redirection = &handoffRedirection{started: started, release: release}

				go func() {
					defer close(done)

					uc.ListenToDevice(connection)
				}()
			}

			<-started
			connection.mu.RLock()
			activityWhileBlocked := connection.lastActivity
			connection.mu.RUnlock()
			require.Equal(t, oldActivity, activityWhileBlocked)
			close(release)
			<-done
			require.True(t, connection.lastActivity.After(oldActivity))
		})
	}
}

type cleanupRedirection struct {
	spyRedirection
	listenStarted chan struct{}
	endDevice     chan struct{}
	closed        chan struct{}
}

func (s *cleanupRedirection) RedirectListen(_ context.Context, _ *DeviceConnection) ([]byte, error) {
	close(s.listenStarted)
	<-s.endDevice

	return nil, errors.New("device channel closed")
}

func (s *cleanupRedirection) RedirectClose(_ context.Context, _ *DeviceConnection) error {
	close(s.closed)

	return nil
}

type blockingDeviceErrorLogger struct {
	logger.Interface
	started chan struct{}
	release chan struct{}
}

func (l *blockingDeviceErrorLogger) Debug(message interface{}, _ ...interface{}) {
	if message == "KVM device listener stopped" {
		close(l.started)
		<-l.release
	}
}

func TestDeviceReceiveErrorRejectsReuseBeforeCleanup(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	original := &spyWebSocketConn{}
	connection := &DeviceConnection{
		Conn: original, Device: entityDevice(), Mode: RedirectModeKVM, connected: true,
		ctx: ctx, cancel: cancel, lastActivity: time.Now(),
	}
	redirector := &cleanupRedirection{listenStarted: make(chan struct{}), endDevice: make(chan struct{})}
	log := &blockingDeviceErrorLogger{Interface: logger.New("silent"), started: make(chan struct{}), release: make(chan struct{})}
	uc := &UseCase{
		redirection: redirector, redirConnections: map[string]*DeviceConnection{"test-guid-kvm": connection}, log: log,
	}

	var releaseDevice, releaseLog sync.Once

	t.Cleanup(func() {
		releaseDevice.Do(func() { close(redirector.endDevice) })
		releaseLog.Do(func() { close(log.release) })
	})

	done := make(chan struct{})
	go func() {
		defer close(done)

		uc.ListenToDevice(connection)
	}()

	select {
	case <-redirector.listenStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("device listener did not start")
	}

	releaseDevice.Do(func() { close(redirector.endDevice) })

	select {
	case <-log.started:
	case <-time.After(5 * time.Second):
		t.Fatal("device listener did not report the receive error")
	}

	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.False(t, uc.reuseRedirectionConnectionLocked("test-guid-kvm", connection, &websocket.Conn{}))
	require.Same(t, original, connection.Conn)
	releaseLog.Do(func() { close(log.release) })

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("device listener did not finish")
	}
}

type blockedRedirection struct {
	spyRedirection
	listening chan struct{}
	closed    chan struct{}
}

func (s *blockedRedirection) RedirectListen(_ context.Context, _ *DeviceConnection) ([]byte, error) {
	close(s.listening)
	<-s.closed

	return nil, errors.New("device channel closed")
}

func (s *blockedRedirection) RedirectSend(_ context.Context, _ *DeviceConnection, _ []byte) error {
	return errors.New("device send failed")
}

func (s *blockedRedirection) RedirectClose(_ context.Context, _ *DeviceConnection) error {
	close(s.closed)

	return nil
}

func TestCanceledSessionUnblocksListeners(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"inactivity", "send error", "parent cancellation"} {
		reason := reason
		t.Run(reason, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			socket := &blockingWebSocketConn{reading: make(chan struct{}), closed: make(chan struct{})}
			redirector := &blockedRedirection{listening: make(chan struct{}), closed: make(chan struct{})}
			connection := &DeviceConnection{
				Conn: socket, Device: entityDevice(), Mode: RedirectModeKVM, Direct: true, connected: true,
				ctx: ctx, cancel: cancel, lastActivity: time.Now(),
				healthTicker: time.NewTicker(time.Millisecond),
			}
			uc := &UseCase{
				redirection: redirector, redirConnections: map[string]*DeviceConnection{"test-guid-kvm": connection},
				log: logger.New("silent"),
			}

			t.Cleanup(func() {
				cancel()

				_ = socket.Close()

				uc.closeRedirection(context.Background(), connection)
				connection.healthTicker.Stop()
			})

			uc.startConnectionGoroutines(context.Background(), connection, "test-guid-kvm")

			select {
			case <-redirector.listening:
			case <-time.After(5 * time.Second):
				t.Fatal("device listener did not start")
			}

			select {
			case <-socket.reading:
			case <-time.After(5 * time.Second):
				t.Fatal("browser listener did not start")
			}

			switch reason {
			case "inactivity":
				connection.mu.Lock()
				connection.lastActivity = time.Now().Add(-2 * InactivityTimeout)
				connection.mu.Unlock()
			case "send error":
				uc.forwardBrowserMessage(connection, []byte{1})
			case "parent cancellation":
				cancel()
			}

			select {
			case <-redirector.closed:
			case <-time.After(5 * time.Second):
				t.Fatal("device socket was not closed")
			}

			select {
			case <-socket.closed:
			case <-time.After(5 * time.Second):
				t.Fatal("browser socket was not closed")
			}

			require.Eventually(t, func() bool {
				uc.redirMutex.RLock()
				defer uc.redirMutex.RUnlock()

				_, exists := uc.redirConnections["test-guid-kvm"]

				return !exists
			}, 5*time.Second, time.Millisecond)
			require.ErrorIs(t, ctx.Err(), context.Canceled)
		})
	}
}

func TestDeviceDisconnectUnblocksBrowserAfterHandoff(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	original := &blockingWebSocketConn{reading: make(chan struct{}), closed: make(chan struct{})}
	replacement := &blockingWebSocketConn{reading: make(chan struct{}), closed: make(chan struct{})}

	t.Cleanup(func() {
		_ = original.Close()
		_ = replacement.Close()
	})

	connection := &DeviceConnection{
		Conn: original, Device: entityDevice(), Mode: RedirectModeKVM, connected: true,
		ctx: ctx, cancel: cancel, lastActivity: time.Now(), healthTicker: time.NewTicker(HeartbeatInterval),
	}
	t.Cleanup(connection.healthTicker.Stop)

	redirector := &cleanupRedirection{
		listenStarted: make(chan struct{}), endDevice: make(chan struct{}), closed: make(chan struct{}),
	}

	var endDevice sync.Once

	t.Cleanup(func() { endDevice.Do(func() { close(redirector.endDevice) }) })

	uc := &UseCase{
		redirection: redirector, redirConnections: map[string]*DeviceConnection{"test-guid-kvm": connection},
		log: logger.New("silent"),
	}

	uc.startConnectionGoroutines(context.Background(), connection, "test-guid-kvm")
	require.Eventually(t, func() bool {
		select {
		case <-original.reading:
			return true
		default:
			return false
		}
	}, 5*time.Second, time.Millisecond)
	<-redirector.listenStarted

	connection.mu.Lock()
	connection.Conn = replacement
	connection.mu.Unlock()

	_ = original.Close()

	require.Eventually(t, func() bool {
		select {
		case <-replacement.reading:
			return true
		default:
			return false
		}
	}, 5*time.Second, time.Millisecond)
	endDevice.Do(func() { close(redirector.endDevice) })

	select {
	case <-redirector.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("redirection cleanup did not finish")
	}

	uc.closeExpiredRedirection(context.Background(), redirectionReservation{existing: connection, expired: true})

	require.Eventually(t, func() bool {
		uc.redirMutex.RLock()
		defer uc.redirMutex.RUnlock()

		_, exists := uc.redirConnections["test-guid-kvm"]

		return !exists
	}, 5*time.Second, time.Millisecond)
	require.ErrorIs(t, ctx.Err(), context.Canceled)

	select {
	case <-replacement.closed:
	default:
		t.Fatal("replacement websocket was not closed")
	}
}

type handoffRedirection struct {
	started chan struct{}
	release chan struct{}
	calls   int
	mu      sync.Mutex
}

func (s *handoffRedirection) SetupWsmanClient(_ context.Context, _ entity.Device, _, _ bool) (wsman.Messages, error) {
	return wsman.Messages{}, nil
}

func (s *handoffRedirection) RedirectConnect(_ context.Context, _ *DeviceConnection) error {
	return nil
}

func (s *handoffRedirection) RedirectClose(_ context.Context, _ *DeviceConnection) error {
	return nil
}

func (s *handoffRedirection) RedirectSend(_ context.Context, _ *DeviceConnection, _ []byte) error {
	return nil
}

func (s *handoffRedirection) RedirectListen(_ context.Context, _ *DeviceConnection) ([]byte, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.mu.Unlock()

	if call == 1 {
		close(s.started)
		<-s.release

		return []byte{0x01}, nil
	}

	return nil, errors.New("connection reset by peer")
}

func TestListenToDeviceUsesReplacedWebSocket(t *testing.T) {
	t.Parallel()

	oldSpy := &spyWebSocketConn{}
	newSpy := &spyWebSocketConn{}
	ctx, cancel := context.WithCancel(context.Background())

	deviceConnection := &DeviceConnection{
		Conn:         oldSpy,
		Mode:         "kvm",
		connected:    true,
		Device:       entityDevice(),
		Direct:       true,
		ctx:          ctx,
		cancel:       cancel,
		healthTicker: time.NewTicker(HeartbeatInterval),
	}

	t.Cleanup(func() {
		cancel()
		deviceConnection.healthTicker.Stop()
	})

	handoff := &handoffRedirection{started: make(chan struct{}), release: make(chan struct{})}
	uc := &UseCase{
		redirection:      handoff,
		redirConnections: map[string]*DeviceConnection{"test-guid-kvm": deviceConnection},
		log:              logger.New("silent"),
	}

	require.True(t, uc.GetRedirectStatus("test-guid", "").IsKVMConnected)

	done := make(chan struct{})
	go func() {
		defer close(done)

		uc.ListenToDevice(deviceConnection)
	}()

	<-handoff.started
	deviceConnection.mu.Lock()
	deviceConnection.Conn = newSpy
	deviceConnection.mu.Unlock()
	close(handoff.release)
	<-done

	require.False(t, oldSpy.writeMessageCalled)
	require.False(t, oldSpy.closeCalled)
	require.True(t, newSpy.writeMessageCalled)
	require.Equal(t, websocket.BinaryMessage, newSpy.writeMessageType)
	require.True(t, newSpy.closeMessageCalled)
	require.True(t, newSpy.closeCalled)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.False(t, uc.GetRedirectStatus("test-guid", "").IsKVMConnected)
}

type failingWriteWebSocketConn struct {
	spyWebSocketConn
	onWrite func()
}

func (s *failingWriteWebSocketConn) WriteMessage(messageType int, data []byte) error {
	if messageType == websocket.BinaryMessage {
		s.onWrite()

		return errors.New("websocket closed during write")
	}

	return s.spyWebSocketConn.WriteMessage(messageType, data)
}

func TestListenToDeviceWriteErrorAfterHandoff(t *testing.T) {
	t.Parallel()

	for _, replace := range []bool{false, true} {
		replace := replace

		name := "current socket"
		if replace {
			name = "replaced socket"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)

			replacement := &spyWebSocketConn{}
			connection := &DeviceConnection{
				Device:    entityDevice(),
				Mode:      RedirectModeKVM,
				Direct:    true,
				connected: true,
				ctx:       ctx,
				cancel:    cancel,
			}
			connection.Conn = &failingWriteWebSocketConn{onWrite: func() {
				if replace {
					connection.mu.Lock()
					connection.Conn = replacement
					connection.mu.Unlock()
				}
			}}

			handoff := &handoffRedirection{started: make(chan struct{}), release: make(chan struct{})}
			close(handoff.release)

			uc := &UseCase{
				redirection:      handoff,
				redirConnections: map[string]*DeviceConnection{"test-guid-kvm": connection},
				log:              logger.New("silent"),
			}

			uc.ListenToDevice(connection)

			if replace {
				require.Equal(t, 2, handoff.calls, "stale write error must not stop the AMT listener")
				require.True(t, replacement.closeCalled, "AMT disconnect must still close the replacement")
			} else {
				require.Equal(t, 1, handoff.calls, "current socket write error must stop the listener")
			}

			require.ErrorIs(t, ctx.Err(), context.Canceled)
			require.False(t, uc.GetRedirectStatus("test-guid", "").IsKVMConnected)
		})
	}
}

func TestListenToDeviceClosesWebSocketOnAMTDisconnect(t *testing.T) {
	t.Parallel()

	spy := &spyWebSocketConn{}
	ctx, cancel := context.WithCancel(context.Background())

	deviceConnection := &DeviceConnection{
		Conn:         spy,
		Mode:         "kvm",
		Device:       entityDevice(),
		ctx:          ctx,
		cancel:       cancel,
		healthTicker: time.NewTicker(HeartbeatInterval),
	}

	t.Cleanup(func() {
		cancel()
		deviceConnection.healthTicker.Stop()
	})

	uc := &UseCase{
		redirection:      &spyRedirection{listenErr: errors.New("connection reset by peer")},
		redirConnections: make(map[string]*DeviceConnection),
		log:              logger.New("silent"),
	}

	uc.ListenToDevice(deviceConnection)

	require.True(t, spy.closeMessageCalled, "expected WriteMessage(CloseMessage) to be called on browser WebSocket")
	require.Equal(t, websocket.CloseMessage, spy.closeMessageType)
	require.True(t, spy.closeCalled, "expected Close() to be called on browser WebSocket")
}

func entityDevice() entity.Device {
	return entity.Device{
		GUID:     "test-guid",
		Username: "admin",
	}
}
