package authsetup

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/pkg/logger"
	"github.com/device-management-toolkit/console/pkg/secrets"
)

func serve(handler http.Handler, method, path, remoteAddr, origin, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = remoteAddr

	if origin != "" {
		req.Header.Set("Origin", origin)
	}

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	return w
}

func TestHandlerRejectsNonLoopbackRequests(t *testing.T) {
	t.Parallel()

	manager, _ := newTestManager(t)
	handler := NewHandler(manager, logger.New("error"))

	for _, path := range []string{setupStatusPath, setupPath} {
		w := serve(handler, http.MethodGet, path, "192.0.2.10:5000", "", "")
		require.Equal(t, http.StatusForbidden, w.Code, path)
		require.Contains(t, w.Body.String(), codeLocalOnly)
	}

	w := serve(handler, http.MethodGet, setupStatusPath, "127.0.0.1:5000", "https://evil.example", "")
	require.Equal(t, http.StatusForbidden, w.Code, "non-loopback Origin must be rejected")
}

func TestHandlerSetup(t *testing.T) {
	t.Parallel()

	manager, _ := newTestManager(t)
	handler := NewHandler(manager, logger.New("error"))
	token := manager.SetupToken()

	body := `{"token":"` + token + `","username":"admin","password":"` + testPassword + `","confirmPassword":"` + testPassword + `"}`
	require.Equal(t, http.StatusCreated, serve(handler, http.MethodPost, setupPath, "127.0.0.1:5000", "", body).Code)
	require.Equal(t, http.StatusConflict, serve(handler, http.MethodPost, setupPath, "[::1]:5000", "", body).Code)

	require.Equal(t, http.StatusNotFound, serve(handler, http.MethodGet, "/setup/redirect", "127.0.0.1:5000", "", "").Code,
		"no endpoint hands out the setup token")
}

func TestHandlerMethodsAndErrors(t *testing.T) {
	t.Parallel()

	manager, store := newTestManager(t)
	handler := NewHandler(manager, logger.New("error"))
	token := manager.SetupToken()

	const local = "127.0.0.1:5000"

	setupBody := func(tok, password string) string {
		return `{"token":"` + tok + `","username":"admin","password":"` + password + `","confirmPassword":"` + password + `"}`
	}

	tests := []struct {
		name, method, path, body string
		want                     int
		code                     string
	}{
		{"status preflight", http.MethodOptions, setupStatusPath, "", http.StatusNoContent, ""},
		{"status wrong method", http.MethodPost, setupStatusPath, "", http.StatusMethodNotAllowed, ""},
		{"setup preflight", http.MethodOptions, setupPath, "", http.StatusNoContent, ""},
		{"setup wrong method", http.MethodGet, setupPath, "", http.StatusMethodNotAllowed, ""},
		{"malformed JSON", http.MethodPost, setupPath, "{", http.StatusBadRequest, "INVALID_REQUEST"},
		{"weak password", http.MethodPost, setupPath, setupBody(token, "weak"), http.StatusBadRequest, "INVALID_CREDENTIALS"},
		{"wrong token", http.MethodPost, setupPath, setupBody("nope", testPassword), http.StatusUnauthorized, "INVALID_SETUP_TOKEN"},
	}

	for _, tt := range tests {
		w := serve(handler, tt.method, tt.path, local, "", tt.body)
		require.Equal(t, tt.want, w.Code, tt.name)
		require.Contains(t, w.Body.String(), tt.code, tt.name)
	}

	manager.now = func() time.Time { return time.Now().Add(setupTokenLifetime + time.Second) }
	w := serve(handler, http.MethodPost, setupPath, local, "", setupBody(token, testPassword))
	require.Equal(t, http.StatusUnauthorized, w.Code, "expired token")
	require.Contains(t, w.Body.String(), "SETUP_TOKEN_EXPIRED", "expired token")

	manager.now = time.Now

	w = serve(handler, http.MethodGet, setupStatusPath, local, "https://localhost:4200", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "https://localhost:4200", w.Header().Get("Access-Control-Allow-Origin"), "loopback origins get CORS headers")

	store.setErr[secrets.KeyringAdminUsernameKey] = errors.New("keyring locked")
	w = serve(handler, http.MethodPost, setupPath, local, "", setupBody(token, testPassword))
	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.Contains(t, w.Body.String(), "SETUP_FAILED")

	store.getErr = errors.New("keyring locked")
	w = serve(handler, http.MethodGet, setupStatusPath, local, "", "")
	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.Contains(t, w.Body.String(), "SETUP_STATUS_FAILED")
}

func TestHandlerLogsSetupFailureCauses(t *testing.T) {
	t.Parallel()

	manager, store := newTestManager(t)
	log := mocks.NewMockLogger(gomock.NewController(t))
	handler := NewHandler(manager, log)
	token := manager.SetupToken()

	writeErr := errors.New("keyring write denied")
	store.setErr[secrets.KeyringAdminUsernameKey] = writeErr

	log.EXPECT().Error(gomock.Any(), "authsetup - setup").Do(func(err any, _ ...any) {
		logged, ok := err.(error)
		require.True(t, ok)
		require.ErrorIs(t, logged, writeErr)
	})

	body := `{"token":"` + token + `","username":"admin","password":"` + testPassword + `","confirmPassword":"` + testPassword + `"}`
	w := serve(handler, http.MethodPost, setupPath, "127.0.0.1:5000", "", body)
	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.NotContains(t, w.Body.String(), writeErr.Error(), "the cause is logged, not returned")

	readErr := errors.New("keyring locked")
	store.getErr = readErr

	log.EXPECT().Error(gomock.Any(), "authsetup - setup status").Do(func(err any, _ ...any) {
		logged, ok := err.(error)
		require.True(t, ok)
		require.ErrorIs(t, logged, readErr)
	})

	w = serve(handler, http.MethodGet, setupStatusPath, "127.0.0.1:5000", "", "")
	require.Equal(t, http.StatusInternalServerError, w.Code)
}
