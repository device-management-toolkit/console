package cira

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/apf"

	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/usecase/devices"
	"github.com/device-management-toolkit/console/internal/usecase/devices/wsman"
	"github.com/device-management-toolkit/console/pkg/logger"
)

type cleanupTestCase struct {
	name             string
	setupSession     func() *apf.Session
	authenticated    bool
	deviceID         string
	wantPanic        bool
	wantTimerStopped bool
}

var cleanupTests = []cleanupTestCase{
	{
		name:             "cleanup with nil session",
		setupSession:     func() *apf.Session { return nil },
		authenticated:    false,
		deviceID:         "",
		wantPanic:        false,
		wantTimerStopped: false,
	},
	{
		name: "cleanup with session but nil timer",
		setupSession: func() *apf.Session {
			return &apf.Session{Timer: nil}
		},
		authenticated:    false,
		deviceID:         "",
		wantPanic:        false,
		wantTimerStopped: false,
	},
	{
		name: "cleanup with timer that stops successfully",
		setupSession: func() *apf.Session {
			return &apf.Session{Timer: time.NewTimer(1 * time.Hour)}
		},
		authenticated:    false,
		deviceID:         "",
		wantPanic:        false,
		wantTimerStopped: true,
	},
	{
		name: "cleanup with timer that fails to stop should drain channel",
		setupSession: func() *apf.Session {
			timer := time.NewTimer(1 * time.Nanosecond)

			time.Sleep(2 * time.Millisecond)

			return &apf.Session{Timer: timer}
		},
		authenticated:    false,
		deviceID:         "",
		wantPanic:        false,
		wantTimerStopped: false,
	},
	{
		name: "cleanup with timer stop failure and empty channel hits default case",
		setupSession: func() *apf.Session {
			timer := time.NewTimer(100 * time.Nanosecond)

			time.Sleep(2 * time.Millisecond)

			select {
			case <-timer.C:
			default:
			}

			return &apf.Session{Timer: timer}
		},
		authenticated:    false,
		deviceID:         "",
		wantPanic:        false,
		wantTimerStopped: false,
	},
	{
		name: "cleanup with authenticated connection removes from connections map",
		setupSession: func() *apf.Session {
			return &apf.Session{Timer: time.NewTimer(10 * time.Second)}
		},
		authenticated:    true,
		deviceID:         "test-device",
		wantPanic:        false,
		wantTimerStopped: true,
	},
}

func TestConnectionContext_cleanup_UpdateConnectionStatusError(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
	mockDevices.EXPECT().ClearConnectionInstance(gomock.Any(), "test-device", "console-instance").Return(errors.New("db error"))

	log := logger.New("error")
	handler := NewAPFHandler(mockDevices, log)
	handler.deviceID = "test-device"

	session := &apf.Session{Timer: time.NewTimer(10 * time.Second)}
	ctx := &connectionContext{
		session:       session,
		authenticated: true,
		handler:       handler,
		devices:       mockDevices,
		log:           log,
		instanceName:  "console-instance",
	}

	wsman.SetConnectionEntry("test-device", &wsman.ConnectionEntry{})

	require.NotPanics(t, func() {
		ctx.cleanup()
	})

	assert.Nil(t, wsman.GetConnectionEntry("test-device"), "Connection should still be removed even on status update failure")
}

func TestConnectionContext_cleanup_MissingEntryClearsOwnership(t *testing.T) {
	t.Parallel()

	const deviceID = "cleanup-missing-entry-device"

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
	mockDevices.EXPECT().ClearConnectionInstance(gomock.Any(), deviceID, "console-instance").Return(nil)

	log := logger.New("error")
	handler := NewAPFHandler(mockDevices, log)
	handler.deviceID = deviceID
	ctx := &connectionContext{
		authenticated: true,
		handler:       handler,
		devices:       mockDevices,
		device:        &wsman.ConnectionEntry{IsCIRA: true},
		instanceName:  "console-instance",
		log:           log,
	}

	ctx.cleanup()
	assert.Nil(t, wsman.GetConnectionEntry(deviceID))
}

func TestConnectionContext_cleanup(t *testing.T) {
	t.Parallel()

	for _, tt := range cleanupTests {
		tt := tt // capture range variable

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			runCleanupTest(t, tt)
		})
	}
}

func runCleanupTest(t *testing.T, tt cleanupTestCase) {
	t.Helper()

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)

	var devicesFeature devices.Feature

	if tt.authenticated && tt.deviceID != "" {
		mockDevices.EXPECT().ClearConnectionInstance(gomock.Any(), tt.deviceID, "console-instance").Return(nil)
		devicesFeature = mockDevices
	}

	// Setup
	session := tt.setupSession()
	ctx := setupConnectionContext(t, session, tt.authenticated, tt.deviceID, devicesFeature)

	setupConnectionsMap(t, tt.authenticated, tt.deviceID)

	// Execute
	require.NotPanics(t, func() {
		ctx.cleanup()
	})

	// Verify
	verifyTimerState(t, session, tt.wantTimerStopped)
	verifyConnectionRemoved(t, tt.authenticated, tt.deviceID)
}

func setupConnectionContext(t *testing.T, session *apf.Session, authenticated bool, deviceID string, devicesFeature devices.Feature) *connectionContext {
	t.Helper()

	// Create a proper APFHandler with mock deviceID
	log := logger.New("error")
	handler := NewAPFHandler(devicesFeature, log)
	handler.deviceID = deviceID

	return &connectionContext{
		session:       session,
		authenticated: authenticated,
		handler:       handler,
		devices:       devicesFeature,
		instanceName:  "console-instance",
	}
}

func setupConnectionsMap(t *testing.T, authenticated bool, deviceID string) {
	t.Helper()

	if authenticated && deviceID != "" {
		wsman.SetConnectionEntry(deviceID, &wsman.ConnectionEntry{})
	}
}

func verifyTimerState(t *testing.T, session *apf.Session, wantTimerStopped bool) {
	t.Helper()

	if wantTimerStopped && session != nil && session.Timer != nil {
		select {
		case <-session.Timer.C:
			// Timer was stopped and channel was drained, or timer expired naturally
		default:
			// Timer was stopped before it could fire
		}
	}
}

func verifyConnectionRemoved(t *testing.T, authenticated bool, deviceID string) {
	t.Helper()

	if authenticated && deviceID != "" {
		exists := wsman.GetConnectionEntry(deviceID) != nil

		assert.False(t, exists, "Connection should be removed from map")
	}
}

// fakeConn is a minimal net.Conn implementation for tests.
type fakeConn struct{ net.Conn }

func TestConnectionContext_registerDevice(t *testing.T) {
	t.Parallel()

	t.Run("successful registration updates connection status", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)

		mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
		mockDevices.EXPECT().SetConnectionInstance(gomock.Any(), "dev-123", "console-instance").Return(nil)

		log := logger.New("error")
		handler := NewAPFHandler(mockDevices, log)
		handler.deviceID = "dev-123"

		ctx := &connectionContext{
			conn:         &fakeConn{},
			handler:      handler,
			devices:      mockDevices,
			log:          log,
			instanceName: "console-instance",
		}

		ctx.registerDevice()

		assert.True(t, ctx.authenticated)
		assert.NotNil(t, ctx.device)
		assert.NotNil(t, wsman.GetConnectionEntry("dev-123"))

		t.Cleanup(func() { wsman.RemoveConnection("dev-123") })
	})

	t.Run("registration fails without replacing the existing connection when ownership update fails", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)

		mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
		mockDevices.EXPECT().SetConnectionInstance(gomock.Any(), "dev-456", "console-instance").Return(errors.New("db error"))

		log := logger.New("error")
		handler := NewAPFHandler(mockDevices, log)
		handler.deviceID = "dev-456"

		ctx := &connectionContext{
			conn:         &fakeConn{},
			handler:      handler,
			devices:      mockDevices,
			log:          log,
			instanceName: "console-instance",
		}

		previous := &wsman.ConnectionEntry{}
		wsman.SetConnectionEntry("dev-456", previous)
		t.Cleanup(func() { wsman.RemoveConnection("dev-456") })

		assert.False(t, ctx.registerDevice())
		assert.False(t, ctx.authenticated)
		assert.Same(t, previous, wsman.GetConnectionEntry("dev-456"))
	})
}

func TestConnectionContext_cleanup_StaleConnectionDoesNotClearOwnership(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)

	log := logger.New("error")
	handler := NewAPFHandler(mockDevices, log)
	handler.deviceID = "stale-test-device"
	oldDevice := &wsman.ConnectionEntry{}

	wsman.SetConnectionEntry("stale-test-device", &wsman.ConnectionEntry{})
	t.Cleanup(func() { wsman.RemoveConnection("stale-test-device") })

	ctx := &connectionContext{
		session:       &apf.Session{Timer: time.NewTimer(time.Hour)},
		authenticated: true,
		handler:       handler,
		devices:       mockDevices,
		device:        oldDevice,
		instanceName:  "console-instance",
		log:           log,
	}

	ctx.cleanup()

	assert.NotNil(t, wsman.GetConnectionEntry("stale-test-device"))
}

func TestServer_ShutdownAfterListenerStartFailureDoesNotClearInstance(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
	mockDevices.EXPECT().ClearInstanceStatus(gomock.Any(), gomock.Any()).Times(0)

	server := &Server{devices: mockDevices, instanceName: "console-instance", log: logger.New("error")}
	require.NoError(t, server.Shutdown())
}

func TestServer_ShutdownClearsInstanceStatus(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
	mockDevices.EXPECT().ClearInstanceStatus(gomock.Any(), "console-instance").Return(nil)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	s := &Server{
		listener:     listener,
		devices:      mockDevices,
		instanceName: "console-instance",
		log:          logger.New("error"),
	}

	require.NoError(t, s.Shutdown())
}

func TestConnectionContext_CleanupSerializesReconnect(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
	cleanupStarted := make(chan struct{})
	allowCleanup := make(chan struct{})
	cleanupDone := make(chan struct{})
	reconnectDone := make(chan bool, 1)
	registrationStarted := make(chan struct{})

	const deviceID = "concurrent-reconnect-device"

	mockDevices.EXPECT().ClearConnectionInstance(gomock.Any(), deviceID, "console-instance").
		DoAndReturn(func(_ context.Context, _, _ string) error {
			close(cleanupStarted)
			<-allowCleanup

			return nil
		})
	mockDevices.EXPECT().SetConnectionInstance(gomock.Any(), deviceID, "console-instance").Return(nil)

	log := logger.New("error")
	handler := NewAPFHandler(mockDevices, log)
	handler.deviceID = deviceID
	oldDevice := &wsman.ConnectionEntry{}
	wsman.SetConnectionEntry(deviceID, oldDevice)
	t.Cleanup(func() { wsman.RemoveConnection(deviceID) })

	oldContext := &connectionContext{
		authenticated: true,
		handler:       handler,
		devices:       mockDevices,
		device:        oldDevice,
		instanceName:  "console-instance",
		log:           log,
	}
	newContext := &connectionContext{
		conn:         &fakeConn{},
		handler:      handler,
		devices:      mockDevices,
		instanceName: "console-instance",
		log:          log,
	}

	go func() {
		oldContext.cleanup()
		close(cleanupDone)
	}()

	<-cleanupStarted

	go func() {
		close(registrationStarted)

		reconnectDone <- newContext.registerDevice()
	}()

	<-registrationStarted
	close(allowCleanup)
	<-cleanupDone
	require.True(t, <-reconnectDone)
	assert.Same(t, newContext.device, wsman.GetConnectionEntry(deviceID))
}

func TestServer_ShutdownDoesNotWaitForQueuedRegistration(t *testing.T) {
	t.Parallel()

	const deviceID = "shutdown-queued-device"

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
	mockDevices.EXPECT().SetConnectionInstance(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	log := logger.New("error")
	server := &Server{devices: mockDevices, instanceName: "console-instance", log: log}
	handler := NewAPFHandler(mockDevices, log)
	handler.deviceID = deviceID
	ctx := &connectionContext{handler: handler, devices: mockDevices, server: server, log: log}

	lock := ownershipLock(deviceID)
	lock.Lock()

	locked := true
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()

	registrationStarted := make(chan struct{})
	registrationDone := make(chan bool, 1)

	go func() {
		close(registrationStarted)

		registrationDone <- ctx.registerDevice()
	}()

	<-registrationStarted

	select {
	case <-registrationDone:
		t.Fatal("registration completed while its ownership stripe was locked")
	case <-time.After(20 * time.Millisecond):
	}

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- server.Shutdown() }()

	select {
	case err := <-shutdownDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for a registration queued on an ownership stripe")
	}

	lock.Unlock()

	locked = false

	select {
	case registered := <-registrationDone:
		assert.False(t, registered)
	case <-time.After(time.Second):
		t.Fatal("queued registration did not return after shutdown")
	}
}

func TestServer_ShutdownPreventsDeviceRegistration(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	mockDevices.EXPECT().ClearInstanceStatus(gomock.Any(), "console-instance").
		DoAndReturn(func(_ context.Context, _ string) error {
			_, acceptErr := listener.Accept()
			assert.ErrorIs(t, acceptErr, net.ErrClosed)

			return nil
		})

	log := logger.New("error")
	server := &Server{
		listener:     listener,
		devices:      mockDevices,
		instanceName: "console-instance",
		log:          log,
	}
	require.NoError(t, server.Shutdown())

	handler := NewAPFHandler(mockDevices, log)
	handler.deviceID = "shutdown-device"
	ctx := &connectionContext{
		conn:         &fakeConn{},
		handler:      handler,
		devices:      mockDevices,
		instanceName: "console-instance",
		server:       server,
		log:          log,
	}
	assert.False(t, ctx.registerDevice())
	assert.Nil(t, wsman.GetConnectionEntry("shutdown-device"))
}

func TestNewServer_InvalidCertificate(t *testing.T) {
	t.Parallel()

	server, err := NewServer("missing-cert.pem", "missing-key.pem", "console-instance", nil, logger.New("error"))
	require.Error(t, err)
	assert.Nil(t, server)
}

func TestConnectionContext_ResolveInstanceName(t *testing.T) {
	t.Parallel()

	ctx := &connectionContext{instanceName: "console-replica"}
	assert.Equal(t, "console-replica", ctx.resolveInstanceName())

	ctx.instanceName = ""
	hostname, err := os.Hostname()
	require.NoError(t, err)
	assert.Equal(t, hostname, ctx.resolveInstanceName())
}

func TestServer_ShutdownReportsOwnershipError(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockDevices := mocks.NewMockDeviceManagementFeature(ctrl)
	ownershipErr := errors.New("database unavailable")
	mockDevices.EXPECT().ClearInstanceStatus(gomock.Any(), "console-instance").Return(ownershipErr)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	server := &Server{listener: listener, devices: mockDevices, instanceName: "console-instance", log: logger.New("error")}
	assert.ErrorIs(t, server.Shutdown(), ownershipErr)
	assert.NoError(t, server.Shutdown())
}
