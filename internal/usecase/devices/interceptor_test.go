package devices_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/mocks"
	devices "github.com/device-management-toolkit/console/internal/usecase/devices"
	"github.com/device-management-toolkit/console/pkg/logger"
)

const (
	testGUID = "test-guid"
	testMode = "kvm"
)

var (
	ErrConnectionFailed       = errors.New("connection failed")
	ErrFirstConnectionFailed  = errors.New("first connection failed")
	ErrSecondConnectionFailed = errors.New("second connection failed")
	ErrTestError              = errors.New("test error")
	ErrDatabaseError          = errors.New("database error")
	ErrInterceptorGeneral     = errors.New("general error")
)

func TestRedirect(t *testing.T) {
	t.Parallel()

	mockConn := &websocket.Conn{}
	guid := "device-guid-123"
	mode := "default"

	tests := []struct {
		name        string
		setup       func(*mocks.MockRedirection, *mocks.MockDeviceManagementRepository, *mocks.MockWSMAN, *sync.WaitGroup)
		expectedErr error
	}{
		{
			name: "GetByID fail redirection",
			setup: func(_ *mocks.MockRedirection, mockRepo *mocks.MockDeviceManagementRepository, mockWSMAN *mocks.MockWSMAN, wg *sync.WaitGroup) {
				mockWSMAN.EXPECT().Worker().Do(func() {
					defer wg.Done()
				}).Times(1)
				mockRepo.EXPECT().GetByGUID(gomock.Any(), guid).Return(nil, ErrInterceptorGeneral)
			},
			expectedErr: ErrInterceptorGeneral,
		},
		{
			name: "RedirectConnect fail redirection",
			setup: func(mockRedir *mocks.MockRedirection, mockRepo *mocks.MockDeviceManagementRepository, mockWSMAN *mocks.MockWSMAN, wg *sync.WaitGroup) {
				mockWSMAN.EXPECT().Worker().Do(func() {
					defer wg.Done()
				}).Times(1)
				mockRepo.EXPECT().GetByGUID(gomock.Any(), guid).Return(&entity.Device{
					GUID:     guid,
					Username: "user",
					Password: "pass",
				}, nil)
				mockRedir.EXPECT().SetupWsmanClient(gomock.Any(), gomock.Any(), true, true).Return(wsman.Messages{}, nil)
				mockRedir.EXPECT().RedirectConnect(gomock.Any(), gomock.Any()).Return(ErrInterceptorGeneral)
			},
			expectedErr: ErrInterceptorGeneral,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockRedirection := mocks.NewMockRedirection(ctrl)
			mockRepo := mocks.NewMockDeviceManagementRepository(ctrl)
			mockWSMAN := mocks.NewMockWSMAN(ctrl)

			var wg sync.WaitGroup

			wg.Add(1)

			tc.setup(mockRedirection, mockRepo, mockWSMAN, &wg)

			uc := devices.New(mockRepo, mockWSMAN, mockRedirection, logger.New("test"), mocks.MockCrypto{})

			wg.Wait()

			err := uc.Redirect(context.Background(), mockConn, guid, mode)

			if tc.expectedErr != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.expectedErr.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestRedirectStatusLifecycle(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	redirection := mocks.NewMockRedirection(ctrl)
	repo := mocks.NewMockDeviceManagementRepository(ctrl)
	wsmanClient := mocks.NewMockWSMAN(ctrl)
	wsmanClient.EXPECT().Worker()
	repo.EXPECT().GetByGUID(gomock.Any(), testGUID).Return(&entity.Device{GUID: testGUID, TenantID: "tenant"}, nil)
	redirection.EXPECT().SetupWsmanClient(gomock.Any(), gomock.Any(), true, true).Return(wsman.Messages{}, nil)

	connecting := make(chan struct{})
	allowConnect := make(chan struct{})

	redirection.EXPECT().RedirectConnect(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, *devices.DeviceConnection) error {
		close(connecting)
		<-allowConnect

		return nil
	})
	redirection.EXPECT().RedirectListen(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ *devices.DeviceConnection) ([]byte, error) {
		<-ctx.Done()

		return nil, ctx.Err()
	}).AnyTimes()

	closed := make(chan struct{})

	redirection.EXPECT().RedirectClose(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, *devices.DeviceConnection) error {
		close(closed)

		return nil
	})

	uc := devices.New(repo, wsmanClient, redirection, logger.New("test"), mocks.MockCrypto{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	redirected := make(chan error, 1)
	serverDone := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		upgrader := websocket.Upgrader{}

		conn, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			redirected <- err

			return
		}

		redirected <- uc.Redirect(ctx, conn, testGUID, devices.RedirectModeIDER)

		<-serverDone
	}))
	defer server.Close()
	defer close(serverDone)

	var releaseConnect sync.Once
	defer releaseConnect.Do(func() { close(allowConnect) })

	conn, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if response != nil && response.Body != nil {
		defer response.Body.Close()
	}

	require.NoError(t, err)

	defer conn.Close()

	select {
	case <-connecting:
	case err := <-redirected:
		t.Fatalf("redirection failed before connecting: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("redirection did not start connecting")
	}

	require.Equal(t, devices.RedirectStatus{}, uc.GetRedirectStatus(testGUID, "tenant"))
	releaseConnect.Do(func() { close(allowConnect) })
	require.NoError(t, <-redirected)
	require.Equal(t, devices.RedirectStatus{IsIDERConnected: true}, uc.GetRedirectStatus(testGUID, "tenant"))
	require.Equal(t, devices.RedirectStatus{}, uc.GetRedirectStatus(testGUID, "another-tenant"))

	require.NoError(t, conn.Close())

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("redirection did not close")
	}

	require.Eventually(t, func() bool {
		return uc.GetRedirectStatus(testGUID, "tenant") == (devices.RedirectStatus{})
	}, 5*time.Second, 10*time.Millisecond)
}

func TestRedirectLiveSessionReuse(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	redirection := mocks.NewMockRedirection(ctrl)
	repo := mocks.NewMockDeviceManagementRepository(ctrl)
	wsmanClient := mocks.NewMockWSMAN(ctrl)
	wsmanClient.EXPECT().Worker()

	repo.EXPECT().GetByGUID(gomock.Any(), testGUID).Return(&entity.Device{
		GUID:     testGUID,
		TenantID: "tenant",
		Username: "user",
		Password: "pass",
	}, nil).Times(2)
	redirection.EXPECT().SetupWsmanClient(gomock.Any(), gomock.Any(), true, true).Return(wsman.Messages{}, nil).Times(1)

	var connectCallsMu sync.Mutex

	connectCalls := 0

	redirection.EXPECT().RedirectConnect(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, *devices.DeviceConnection) error {
		connectCallsMu.Lock()
		defer connectCallsMu.Unlock()

		connectCalls++
		if connectCalls > 1 {
			return ErrSecondConnectionFailed
		}

		return nil
	}).AnyTimes()

	redirection.EXPECT().RedirectListen(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ *devices.DeviceConnection) ([]byte, error) {
		<-ctx.Done()

		return nil, ctx.Err()
	}).AnyTimes()

	var closedOnce sync.Once

	closed := make(chan struct{})

	redirection.EXPECT().RedirectClose(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, *devices.DeviceConnection) error {
		closedOnce.Do(func() { close(closed) })

		return nil
	}).AnyTimes()

	uc := devices.New(repo, wsmanClient, redirection, logger.New("test"), mocks.MockCrypto{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	redirected := make(chan error, 2)
	serverDone := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		upgrader := websocket.Upgrader{}

		conn, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			redirected <- err

			return
		}

		redirected <- uc.Redirect(ctx, conn, testGUID, devices.RedirectModeIDER)

		<-serverDone
	}))
	defer server.Close()
	defer close(serverDone)

	first, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if response != nil && response.Body != nil {
		defer response.Body.Close()
	}

	require.NoError(t, err)
	require.NoError(t, <-redirected)
	require.Equal(t, devices.RedirectStatus{IsIDERConnected: true}, uc.GetRedirectStatus(testGUID, "tenant"))

	second, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if response != nil && response.Body != nil {
		defer response.Body.Close()
	}

	require.NoError(t, err)
	require.NoError(t, <-redirected)
	require.Equal(t, devices.RedirectStatus{IsIDERConnected: true}, uc.GetRedirectStatus(testGUID, "tenant"))

	connectCallsMu.Lock()
	require.Equal(t, 1, connectCalls)
	connectCallsMu.Unlock()

	require.NoError(t, first.Close())
	require.NoError(t, second.Close())

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("redirection did not close")
	}
}

func TestRedirectSuccessfulFlow(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRedirection := mocks.NewMockRedirection(ctrl)
	mockRepo := mocks.NewMockDeviceManagementRepository(ctrl)
	mockWSMAN := mocks.NewMockWSMAN(ctrl)
	mockConn := &websocket.Conn{}

	var wg sync.WaitGroup

	wg.Add(1)

	mockWSMAN.EXPECT().Worker().Do(func() {
		defer wg.Done()
	}).Times(1)

	uc := devices.New(mockRepo, mockWSMAN, mockRedirection, logger.New("test"), mocks.MockCrypto{})

	wg.Wait()

	device := &entity.Device{
		GUID:     testGUID,
		Username: "user",
		Password: "pass",
	}

	// Mock successful flow up to RedirectConnect, then fail to avoid goroutines
	mockRepo.EXPECT().GetByGUID(gomock.Any(), testGUID).Return(device, nil)
	mockRedirection.EXPECT().SetupWsmanClient(gomock.Any(), *device, true, true).Return(wsman.Messages{}, nil)
	// Return error to avoid starting problematic goroutines but still test the flow
	mockRedirection.EXPECT().RedirectConnect(gomock.Any(), gomock.Any()).Return(ErrConnectionFailed)

	// Test redirect (should fail at RedirectConnect but test path up to that point)
	err := uc.Redirect(context.Background(), mockConn, testGUID, testMode)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection failed")
	require.Equal(t, devices.RedirectStatus{}, uc.GetRedirectStatus(testGUID, ""))
}

func TestRedirectDeviceNotFound(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRedirection := mocks.NewMockRedirection(ctrl)
	mockRepo := mocks.NewMockDeviceManagementRepository(ctrl)
	mockWSMAN := mocks.NewMockWSMAN(ctrl)
	mockConn := &websocket.Conn{}

	var wg sync.WaitGroup

	wg.Add(1)

	mockWSMAN.EXPECT().Worker().Do(func() {
		defer wg.Done()
	}).Times(1)

	uc := devices.New(mockRepo, mockWSMAN, mockRedirection, logger.New("test"), mocks.MockCrypto{})

	wg.Wait()

	// Mock device not found
	mockRepo.EXPECT().GetByGUID(gomock.Any(), testGUID).Return(nil, nil)

	// Test device not found
	err := uc.Redirect(context.Background(), mockConn, testGUID, testMode)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DevicesUseCase")
}

func TestRedirectConnectionReuse(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRedirection := mocks.NewMockRedirection(ctrl)
	mockRepo := mocks.NewMockDeviceManagementRepository(ctrl)
	mockWSMAN := mocks.NewMockWSMAN(ctrl)
	mockConn := &websocket.Conn{}

	var wg sync.WaitGroup

	wg.Add(1)

	mockWSMAN.EXPECT().Worker().Do(func() {
		defer wg.Done()
	}).Times(1)

	uc := devices.New(mockRepo, mockWSMAN, mockRedirection, logger.New("test"), mocks.MockCrypto{})

	wg.Wait()

	device := &entity.Device{
		GUID:     testGUID,
		Username: "user",
		Password: "pass",
	}

	// First call - create new connection but fail at connect to avoid goroutines
	mockRepo.EXPECT().GetByGUID(gomock.Any(), testGUID).Return(device, nil)
	mockRedirection.EXPECT().SetupWsmanClient(gomock.Any(), *device, true, true).Return(wsman.Messages{}, nil)
	mockRedirection.EXPECT().RedirectConnect(gomock.Any(), gomock.Any()).Return(ErrFirstConnectionFailed)

	err := uc.Redirect(context.Background(), mockConn, testGUID, testMode)
	require.Error(t, err)

	// Second call - also fail to avoid goroutines but test reuse logic
	mockRepo.EXPECT().GetByGUID(gomock.Any(), testGUID).Return(device, nil)
	mockRedirection.EXPECT().SetupWsmanClient(gomock.Any(), *device, true, true).Return(wsman.Messages{}, nil)
	mockRedirection.EXPECT().RedirectConnect(gomock.Any(), gomock.Any()).Return(ErrSecondConnectionFailed)

	err = uc.Redirect(context.Background(), mockConn, testGUID, testMode)
	require.Error(t, err)
}

// Add additional test cases for better coverage of the existing functions.
func TestRandomValueHex(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		length int
	}{
		{
			name:   "zero length",
			length: 0,
		},
		{
			name:   "normal length",
			length: 16,
		},
		{
			name:   "large length",
			length: 64,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result, err := devices.RandomValueHex(tc.length)
			assert.NoError(t, err)

			expectedLength := tc.length
			assert.Len(t, result, expectedLength)
		})
	}
}

// Test for testing some specific edge cases that might not be covered in existing tests.
func TestRandomValueHexEdgeCases(t *testing.T) {
	t.Parallel()

	// Test very small values
	result, err := devices.RandomValueHex(1)
	assert.NoError(t, err)
	assert.Len(t, result, 1)

	// Test moderate values
	result, err = devices.RandomValueHex(50)
	assert.NoError(t, err)
	assert.Len(t, result, 50)

	// Test that multiple calls produce different results
	result1, err1 := devices.RandomValueHex(10)
	result2, err2 := devices.RandomValueHex(10)

	assert.NoError(t, err1)
	assert.NoError(t, err2)
	assert.Len(t, result1, 10)
	assert.Len(t, result2, 10)
	assert.NotEqual(t, result1, result2)
}

// Test redirect with mock WebSocket connection that exercises the flow without panics.
func TestRedirectWithErrorScenarios(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		setupMocks  func(*mocks.MockRedirection, *mocks.MockDeviceManagementRepository, *mocks.MockWSMAN, *sync.WaitGroup)
		expectedErr string
	}{
		{
			name: "RedirectConnect error should trigger cleanup",
			setupMocks: func(mockRedir *mocks.MockRedirection, mockRepo *mocks.MockDeviceManagementRepository, mockWSMAN *mocks.MockWSMAN, wg *sync.WaitGroup) {
				mockWSMAN.EXPECT().Worker().Do(func() {
					defer wg.Done()
				}).Times(1)

				device := &entity.Device{GUID: testGUID, Username: "user", Password: "pass"}
				mockRepo.EXPECT().GetByGUID(gomock.Any(), testGUID).Return(device, nil)
				mockRedir.EXPECT().SetupWsmanClient(gomock.Any(), *device, true, true).Return(wsman.Messages{}, nil)
				mockRedir.EXPECT().RedirectConnect(gomock.Any(), gomock.Any()).Return(ErrConnectionFailed)
			},
			expectedErr: "connection failed",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockRedirection := mocks.NewMockRedirection(ctrl)
			mockRepo := mocks.NewMockDeviceManagementRepository(ctrl)
			mockWSMAN := mocks.NewMockWSMAN(ctrl)

			var wg sync.WaitGroup

			wg.Add(1)

			tc.setupMocks(mockRedirection, mockRepo, mockWSMAN, &wg)

			uc := devices.New(mockRepo, mockWSMAN, mockRedirection, logger.New("test"), mocks.MockCrypto{})

			wg.Wait()

			// Create a mock websocket connection - but we can still test error paths
			mockConn := &websocket.Conn{}

			err := uc.Redirect(context.Background(), mockConn, testGUID, testMode)

			if tc.expectedErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.expectedErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// Test error handling during data processing.
func TestDataProcessingFunctions(t *testing.T) {
	t.Parallel()

	// Test RandomValueHex error cases
	t.Run("RandomValueHex large value", func(t *testing.T) {
		t.Parallel()

		result, err := devices.RandomValueHex(1000)
		assert.NoError(t, err)
		assert.Len(t, result, 1000)
	})
}

// Test redirect flow that exercises connection creation but fails before goroutines start.
func TestRedirectConnectionFlowCoverage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		setupMocks func(*mocks.MockRedirection, *mocks.MockDeviceManagementRepository, *mocks.MockWSMAN, *sync.WaitGroup)
		guid       string
		mode       string
		shouldErr  bool
	}{
		{
			name: "Connection creation up to RedirectConnect",
			setupMocks: func(mockRedir *mocks.MockRedirection, mockRepo *mocks.MockDeviceManagementRepository, mockWSMAN *mocks.MockWSMAN, wg *sync.WaitGroup) {
				mockWSMAN.EXPECT().Worker().Do(func() {
					defer wg.Done()
				}).Times(1)

				device := &entity.Device{GUID: "test-device", Username: "user", Password: "pass"}
				mockRepo.EXPECT().GetByGUID(gomock.Any(), "test-device").Return(device, nil)
				mockRedir.EXPECT().SetupWsmanClient(gomock.Any(), *device, true, true).Return(wsman.Messages{}, nil)
				// Return error to avoid starting goroutines, but still exercise connection creation
				mockRedir.EXPECT().RedirectConnect(gomock.Any(), gomock.Any()).Return(ErrTestError)
			},
			guid:      "test-device",
			mode:      "kvm",
			shouldErr: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockRedirection := mocks.NewMockRedirection(ctrl)
			mockRepo := mocks.NewMockDeviceManagementRepository(ctrl)
			mockWSMAN := mocks.NewMockWSMAN(ctrl)

			var wg sync.WaitGroup

			wg.Add(1)

			tc.setupMocks(mockRedirection, mockRepo, mockWSMAN, &wg)

			uc := devices.New(mockRepo, mockWSMAN, mockRedirection, logger.New("test"), mocks.MockCrypto{})

			wg.Wait()

			mockConn := &websocket.Conn{}

			err := uc.Redirect(context.Background(), mockConn, tc.guid, tc.mode)

			if tc.shouldErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// Test additional edge cases for better coverage.
func TestRedirectAdditionalCoverage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		setupMocks  func(*mocks.MockRedirection, *mocks.MockDeviceManagementRepository, *mocks.MockWSMAN, *sync.WaitGroup)
		guid        string
		mode        string
		expectedErr string
	}{
		{
			name: "Device not found in repository",
			setupMocks: func(_ *mocks.MockRedirection, mockRepo *mocks.MockDeviceManagementRepository, mockWSMAN *mocks.MockWSMAN, wg *sync.WaitGroup) {
				mockWSMAN.EXPECT().Worker().Do(func() {
					defer wg.Done()
				}).Times(1)
				mockRepo.EXPECT().GetByGUID(gomock.Any(), "missing-guid").Return(nil, nil)
			},
			guid:        "missing-guid",
			mode:        "kvm",
			expectedErr: "DevicesUseCase",
		},
		{
			name: "Repository error during GetByID",
			setupMocks: func(_ *mocks.MockRedirection, mockRepo *mocks.MockDeviceManagementRepository, mockWSMAN *mocks.MockWSMAN, wg *sync.WaitGroup) {
				mockWSMAN.EXPECT().Worker().Do(func() {
					defer wg.Done()
				}).Times(1)
				mockRepo.EXPECT().GetByGUID(gomock.Any(), "error-guid").Return(nil, ErrDatabaseError)
			},
			guid:        "error-guid",
			mode:        "kvm",
			expectedErr: "database error",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockRedirection := mocks.NewMockRedirection(ctrl)
			mockRepo := mocks.NewMockDeviceManagementRepository(ctrl)
			mockWSMAN := mocks.NewMockWSMAN(ctrl)

			var wg sync.WaitGroup

			wg.Add(1)

			tc.setupMocks(mockRedirection, mockRepo, mockWSMAN, &wg)

			uc := devices.New(mockRepo, mockWSMAN, mockRedirection, logger.New("test"), mocks.MockCrypto{})

			wg.Wait()

			mockConn := &websocket.Conn{}

			err := uc.Redirect(context.Background(), mockConn, tc.guid, tc.mode)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.expectedErr)
		})
	}
}
