package v1

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/controller/httpapi/middleware"
	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	"github.com/device-management-toolkit/console/internal/usecase/adminauth"
	"github.com/device-management-toolkit/console/internal/usecase/devices"
	"github.com/device-management-toolkit/console/pkg/logger"
)

var testConfigOnce sync.Once

func setupTestConfig() {
	testConfigOnce.Do(func() {
		if config.ConsoleConfig == nil {
			config.ConsoleConfig = &config.Config{
				Auth: config.Auth{
					JWTKey:                   "test-key",
					JWTExpiration:            24 * time.Hour,
					RedirectionJWTExpiration: 5 * time.Minute,
				},
			}
		}
	})
}

func devicesTest(t *testing.T) (*mocks.MockDeviceManagementFeature, *gin.Engine) {
	t.Helper()
	setupTestConfig()

	mockCtl := gomock.NewController(t)
	defer mockCtl.Finish()

	log := logger.New("error")
	device := mocks.NewMockDeviceManagementFeature(mockCtl)

	engine := gin.New()
	engine.Use(middleware.ResolveTenant(log))
	handler := engine.Group("/api/v1")

	NewDeviceRoutes(handler, device, log, nil)

	return device, engine
}

type deviceTest struct {
	name         string
	method       string
	url          string
	mock         func(repo *mocks.MockDeviceManagementFeature)
	response     interface{}
	requestBody  dto.Device
	tenantID     string
	expectedCode int
}

var (
	timeNow        = time.Now().UTC()
	requestDevice  = dto.Device{ConnectionStatus: true, MPSInstance: "mpsInstance", Hostname: "hostname", GUID: "guid", MPSUsername: "mpsusername", Tags: []string{"tag1", "tag2"}, TenantID: "tenantId", FriendlyName: "friendlyName", DNSSuffix: "dnsSuffix", Username: "admin", Password: "password", UseTLS: true, AllowSelfSigned: true, LastConnected: &timeNow, LastSeen: &timeNow, LastDisconnected: &timeNow}
	responseDevice = dto.Device{ConnectionStatus: true, MPSInstance: "mpsInstance", Hostname: "hostname", GUID: "guid", MPSUsername: "mpsusername", Tags: []string{"tag1", "tag2"}, TenantID: "tenantId", FriendlyName: "friendlyName", DNSSuffix: "dnsSuffix", Username: "admin", Password: "password", UseTLS: true, AllowSelfSigned: true, LastConnected: &timeNow, LastSeen: &timeNow, LastDisconnected: &timeNow}

	requestDeviceFields = map[string]bool{
		"connectionstatus": true,
		"mpsinstance":      true,
		"hostname":         true,
		"guid":             true,
		"mpsusername":      true,
		"tags":             true,
		"tenantid":         true,
		"friendlyname":     true,
		"dnssuffix":        true,
		"lastconnected":    true,
		"lastseen":         true,
		"lastdisconnected": true,
		"username":         true,
		"password":         true,
		"usetls":           true,
		"allowselfsigned":  true,
		"certhash":         true,
	}
)

// deviceRequestBody encodes d with its password properties, which Device.MarshalJSON omits.
func deviceRequestBody(d dto.Device) []byte {
	type withPasswords dto.Device

	body, _ := json.Marshal(withPasswords(d))

	return body
}

// insertTestedOnly stands in for Insert and fails unless the handler set
// TestConnection from the query string.
func insertTestedOnly(_ context.Context, d *dto.Device) (*dto.Device, error) {
	if !d.TestConnection {
		return nil, devices.ErrDatabase
	}

	return &dto.Device{GUID: "placeholder"}, nil
}

// updateTestedOnly stands in for Update and fails unless the handler set
// TestConnection from the query string.
func updateTestedOnly(_ context.Context, d *dto.Device, _ map[string]bool) (*dto.Device, error) {
	if !d.TestConnection {
		return nil, devices.ErrDatabase
	}

	return &dto.Device{GUID: "guid"}, nil
}

func TestDevicesRoutes(t *testing.T) {
	t.Parallel()

	tests := []deviceTest{
		{
			name:   "get all devices",
			method: http.MethodGet,
			url:    "/api/v1/devices",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().Get(context.Background(), 25, 0, entity.DeviceOrderBy{}, "").Return([]dto.Device{{
					GUID: "guid", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname",
				}}, nil)
			},
			response:     []dto.Device{{GUID: "guid", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname"}},
			expectedCode: http.StatusOK,
		},
		{
			name:   "get activated devices",
			method: http.MethodGet,
			url:    "/api/v1/devices?activated=true",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetActivated(context.Background(), 25, 0, entity.DeviceOrderBy{}, "").Return([]dto.Device{{
					GUID: "guid", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname",
				}}, nil)
			},
			response:     []dto.Device{{GUID: "guid", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname"}},
			expectedCode: http.StatusOK,
		},
		{
			name:   "get discovered devices",
			method: http.MethodGet,
			url:    "/api/v1/devices?discovered=true",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetDiscovered(context.Background(), 25, 0, entity.DeviceOrderBy{}, "").Return([]dto.Device{{
					GUID: "guid", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname",
				}}, nil)
			},
			response:     []dto.Device{{GUID: "guid", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname"}},
			expectedCode: http.StatusOK,
		},
		{
			name:   "get all devices - ordered by hostname desc",
			method: http.MethodGet,
			url:    "/api/v1/devices?$orderby=hostname%20desc",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().Get(context.Background(), 25, 0, entity.DeviceOrderBy{Field: entity.DeviceSortHostname, Descending: true}, "").Return([]dto.Device{{GUID: "guid", Hostname: "hostname"}}, nil)
			},
			response:     []dto.Device{{GUID: "guid", Hostname: "hostname"}},
			expectedCode: http.StatusOK,
		},
		{
			name:   "get activated devices - ordered by connection status",
			method: http.MethodGet,
			url:    "/api/v1/devices?activated=true&$orderby=connectionStatus",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetActivated(context.Background(), 25, 0, entity.DeviceOrderBy{Field: entity.DeviceSortConnectionStatus}, "").Return([]dto.Device{{GUID: "guid", Hostname: "hostname"}}, nil)
			},
			response:     []dto.Device{{GUID: "guid", Hostname: "hostname"}},
			expectedCode: http.StatusOK,
		},
		{
			name:   "get discovered devices - ordered by guid desc",
			method: http.MethodGet,
			url:    "/api/v1/devices?discovered=true&$orderby=guid%20desc",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetDiscovered(context.Background(), 25, 0, entity.DeviceOrderBy{Field: entity.DeviceSortGUID, Descending: true}, "").Return([]dto.Device{{GUID: "guid", Hostname: "hostname"}}, nil)
			},
			response:     []dto.Device{{GUID: "guid", Hostname: "hostname"}},
			expectedCode: http.StatusOK,
		},
		{
			name:   "get devices by tags - ordered by hostname",
			method: http.MethodGet,
			url:    "/api/v1/devices?tags=lab&$orderby=hostname%20asc",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetByTags(context.Background(), "lab", "", 25, 0, entity.DeviceOrderBy{Field: entity.DeviceSortHostname}, "").Return([]dto.Device{{GUID: "guid", Hostname: "hostname"}}, nil)
			},
			response:     []dto.Device{{GUID: "guid", Hostname: "hostname"}},
			expectedCode: http.StatusOK,
		},
		{
			name:         "get all devices - invalid $orderby field",
			method:       http.MethodGet,
			url:          "/api/v1/devices?$orderby=password",
			mock:         func(_ *mocks.MockDeviceManagementFeature) {},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "get all devices - invalid $orderby direction",
			method:       http.MethodGet,
			url:          "/api/v1/devices?$orderby=hostname%20sideways",
			mock:         func(_ *mocks.MockDeviceManagementFeature) {},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:   "get activated devices - failed",
			method: http.MethodGet,
			url:    "/api/v1/devices?activated=true",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetActivated(context.Background(), 25, 0, entity.DeviceOrderBy{}, "").Return(nil, devices.ErrDatabase)
			},
			response:     devices.ErrDatabase,
			expectedCode: http.StatusBadRequest,
		},
		{
			name:   "get all devices - with count",
			method: http.MethodGet,
			url:    "/api/v1/devices?$top=10&$skip=1&$count=true",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().Get(context.Background(), 10, 1, entity.DeviceOrderBy{}, "").Return([]dto.Device{{
					GUID: "guid", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname",
				}}, nil)
				device.EXPECT().GetCount(context.Background(), "").Return(1, nil)
			},
			response:     dto.DeviceCountResponse{Count: 1, Data: []dto.Device{{GUID: "guid", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname"}}},
			expectedCode: http.StatusOK,
		},
		{
			name:   "get device by id",
			method: http.MethodGet,
			url:    "/api/v1/devices/123e4567-e89b-12d3-a456-426614174000",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetByID(context.Background(), "123e4567-e89b-12d3-a456-426614174000", "", false).Return(&dto.Device{
					GUID: "123e4567-e89b-12d3-a456-426614174000", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname",
				}, nil)
			},
			response:     &dto.Device{GUID: "123e4567-e89b-12d3-a456-426614174000", MPSUsername: "mpsusername", Username: "admin", Password: "password", ConnectionStatus: true, Hostname: "hostname"},
			expectedCode: http.StatusOK,
		},
		{
			name:   "get device by id - failed",
			method: http.MethodGet,
			url:    "/api/v1/devices/123e4567-e89b-12d3-a456-426614174000",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetByID(context.Background(), "123e4567-e89b-12d3-a456-426614174000", "", false).Return(nil, devices.ErrDatabase)
			},
			response:     devices.ErrDatabase,
			expectedCode: http.StatusBadRequest,
		},
		{
			name:   "get all devices - failed",
			method: http.MethodGet,
			url:    "/api/v1/devices",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().Get(context.Background(), 25, 0, entity.DeviceOrderBy{}, "").Return(nil, devices.ErrDatabase)
			},
			response:     devices.ErrDatabase,
			expectedCode: http.StatusBadRequest,
		},
		{
			name:   "insert device",
			method: http.MethodPost,
			url:    "/api/v1/devices",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				deviceTest := &dto.Device{
					ConnectionStatus: true,
					MPSInstance:      "mpsInstance",
					Hostname:         "hostname",
					GUID:             "guid",
					MPSUsername:      "mpsusername",
					Tags:             []string{"tag1", "tag2"},
					TenantID:         "tenantId",
					FriendlyName:     "friendlyName",
					DNSSuffix:        "dnsSuffix",
					Username:         "admin",
					Password:         "password",
					UseTLS:           true,
					AllowSelfSigned:  true,
					LastConnected:    &timeNow,
					LastSeen:         &timeNow,
					LastDisconnected: &timeNow,
				}
				device.EXPECT().Insert(context.Background(), deviceTest).Return(deviceTest, nil)
			},
			response:     responseDevice,
			requestBody:  requestDevice,
			tenantID:     "tenantId",
			expectedCode: http.StatusCreated,
		},
		{
			name:   "insert device - failed",
			method: http.MethodPost,
			url:    "/api/v1/devices",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				deviceTest := &dto.Device{
					ConnectionStatus: true,
					MPSInstance:      "mpsInstance",
					Hostname:         "hostname",
					GUID:             "guid",
					MPSUsername:      "mpsusername",
					Tags:             []string{"tag1", "tag2"},
					TenantID:         "tenantId",
					FriendlyName:     "friendlyName",
					DNSSuffix:        "dnsSuffix",
					Username:         "admin",
					Password:         "password",
					UseTLS:           true,
					AllowSelfSigned:  true,
					LastConnected:    &timeNow,
					LastSeen:         &timeNow,
					LastDisconnected: &timeNow,
				}
				device.EXPECT().Insert(context.Background(), deviceTest).Return(nil, devices.ErrDatabase)
			},
			response:     devices.ErrDatabase,
			requestBody:  requestDevice,
			tenantID:     "tenantId",
			expectedCode: http.StatusBadRequest,
		},
		{
			name:   "delete device",
			method: http.MethodDelete,
			url:    "/api/v1/devices/profile",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().Delete(context.Background(), "profile", "").Return(nil)
			},
			response:     nil,
			expectedCode: http.StatusNoContent,
		},
		{
			name:   "delete device - failed",
			method: http.MethodDelete,
			url:    "/api/v1/devices/profile",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().Delete(context.Background(), "profile", "").Return(devices.ErrDatabase)
			},
			response:     devices.ErrDatabase,
			expectedCode: http.StatusBadRequest,
		},
		{
			name:   "insert device - testConnection is passed to the use case",
			method: http.MethodPost,
			url:    "/api/v1/devices?testConnection=true",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().Insert(context.Background(), gomock.Any()).DoAndReturn(insertTestedOnly)
			},
			response:     &dto.Device{GUID: "placeholder"},
			requestBody:  requestDevice,
			tenantID:     "tenantId",
			expectedCode: http.StatusCreated,
		},
		{
			name:   "resolve device guid",
			method: http.MethodPost,
			url:    "/api/v1/devices/resolve/placeholder",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().ResolveGUID(context.Background(), "placeholder", "").Return(&dto.Device{GUID: "amt-uuid"}, nil)
			},
			response:     &dto.Device{GUID: "amt-uuid"},
			expectedCode: http.StatusOK,
		},
		{
			name:   "resolve device guid - already registered",
			method: http.MethodPost,
			url:    "/api/v1/devices/resolve/placeholder",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().ResolveGUID(context.Background(), "placeholder", "").Return(nil, repoerrors.NotUniqueError{})
			},
			response:     repoerrors.NotUniqueError{},
			expectedCode: http.StatusConflict,
		},
		{
			name:   "update device",
			method: http.MethodPatch,
			url:    "/api/v1/devices",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				deviceTest := &dto.Device{
					ConnectionStatus: true,
					MPSInstance:      "mpsInstance",
					Hostname:         "hostname",
					GUID:             "guid",
					MPSUsername:      "mpsusername",
					Tags:             []string{"tag1", "tag2"},
					TenantID:         "tenantId",
					FriendlyName:     "friendlyName",
					DNSSuffix:        "dnsSuffix",
					Username:         "admin",
					Password:         "password",
					UseTLS:           true,
					AllowSelfSigned:  true,
					LastConnected:    &timeNow,
					LastSeen:         &timeNow,
					LastDisconnected: &timeNow,
				}
				device.EXPECT().Update(context.Background(), deviceTest, requestDeviceFields).Return(deviceTest, nil)
			},
			response:     responseDevice,
			requestBody:  requestDevice,
			tenantID:     "tenantId",
			expectedCode: http.StatusOK,
		},
		{
			name:   "update device - testConnection is passed to the use case",
			method: http.MethodPatch,
			url:    "/api/v1/devices?testConnection=true",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().Update(context.Background(), gomock.Any(), requestDeviceFields).DoAndReturn(updateTestedOnly)
			},
			response:     &dto.Device{GUID: "guid"},
			requestBody:  requestDevice,
			tenantID:     "tenantId",
			expectedCode: http.StatusOK,
		},
		{
			name:   "update device - failed",
			method: http.MethodPatch,
			url:    "/api/v1/devices",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				deviceTest := &dto.Device{
					ConnectionStatus: true,
					MPSInstance:      "mpsInstance",
					Hostname:         "hostname",
					GUID:             "guid",
					MPSUsername:      "mpsusername",
					Tags:             []string{"tag1", "tag2"},
					TenantID:         "tenantId",
					FriendlyName:     "friendlyName",
					DNSSuffix:        "dnsSuffix",
					Username:         "admin",
					Password:         "password",
					UseTLS:           true,
					AllowSelfSigned:  true,
					LastConnected:    &timeNow,
					LastSeen:         &timeNow,
					LastDisconnected: &timeNow,
				}
				device.EXPECT().Update(context.Background(), deviceTest, requestDeviceFields).Return(nil, devices.ErrDatabase)
			},
			response:     devices.ErrDatabase,
			requestBody:  requestDevice,
			tenantID:     "tenantId",
			expectedCode: http.StatusBadRequest,
		},
		{
			name:   "tags of a device",
			method: http.MethodGet,
			url:    "/api/v1/devices/tags",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetDistinctTags(context.Background(), "").Return([]string{"tag1", "tag2"}, nil)
			},
			response:     []string{"tag1", "tag2"},
			expectedCode: http.StatusOK,
		},
		{
			name:   "tags of a device - failed",
			method: http.MethodGet,
			url:    "/api/v1/devices/tags",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetDistinctTags(context.Background(), "").Return(nil, devices.ErrDatabase)
			},
			response:     devices.ErrDatabase,
			expectedCode: http.StatusBadRequest,
		},
		{
			name:   "get devices stats",
			method: http.MethodGet,
			url:    "/api/v1/devices/stats",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetCount(context.Background(), "").Return(5, nil)
				device.EXPECT().GetDeviceStateCounts(context.Background(), "").Return(4, 1, nil)
			},
			response:     dto.DeviceStatResponse{TotalCount: 5, ActivatedCount: 4, DiscoveredCount: 1},
			expectedCode: http.StatusOK,
		},
		{
			name:     "get devices stats scoped to tenant",
			method:   http.MethodGet,
			url:      "/api/v1/devices/stats",
			tenantID: "tenant1",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetCount(context.Background(), "tenant1").Return(5, nil)
				device.EXPECT().GetDeviceStateCounts(context.Background(), "tenant1").Return(4, 1, nil)
			},
			response:     dto.DeviceStatResponse{TotalCount: 5, ActivatedCount: 4, DiscoveredCount: 1},
			expectedCode: http.StatusOK,
		},
		{
			name:   "get devices stats - failed",
			method: http.MethodGet,
			url:    "/api/v1/devices/stats",
			mock: func(device *mocks.MockDeviceManagementFeature) {
				device.EXPECT().GetCount(context.Background(), "").Return(5, nil)
				device.EXPECT().GetDeviceStateCounts(context.Background(), "").Return(0, 0, devices.ErrDatabase)
			},
			response:     devices.ErrDatabase,
			expectedCode: http.StatusBadRequest,
		},
	}

	for _, tc := range tests {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			devicesFeature, engine := devicesTest(t)

			tc.mock(devicesFeature)

			var req *http.Request

			var err error

			if tc.method == http.MethodPost || tc.method == http.MethodPatch {
				req, err = http.NewRequestWithContext(context.Background(), tc.method, tc.url, bytes.NewBuffer(deviceRequestBody(tc.requestBody)))
			} else {
				req, err = http.NewRequestWithContext(context.Background(), tc.method, tc.url, http.NoBody)
			}

			if err != nil {
				t.Fatalf("Couldn't create request: %v\n", err)
			}

			if tc.tenantID != "" {
				req.Header.Set(middleware.TenantHeaderName, tc.tenantID)
			}

			w := httptest.NewRecorder()

			engine.ServeHTTP(w, req)

			require.Equal(t, tc.expectedCode, w.Code)

			if tc.expectedCode == http.StatusOK || tc.expectedCode == http.StatusCreated {
				jsonBytes, _ := json.Marshal(tc.response)
				require.Equal(t, string(jsonBytes), w.Body.String())
			}
		})
	}
}

// TestDevicesUpdatePartialPatch verifies that the v1 update controller
// translates the JSON keys actually present in the body into the fields map
// passed to Update, and forwards a DTO containing only those provided values.
// The merge against the existing record is exercised in the usecase tests.
const testDeviceGUID = "4c4c4544-0046-3510-8050-c2c04f365033"

func TestDevicesUpdatePartialPatch(t *testing.T) {
	t.Parallel()

	guid := testDeviceGUID

	incoming := &dto.Device{
		GUID:     guid,
		Hostname: "test-device-renamed",
	}

	expectedFields := map[string]bool{"guid": true, "hostname": true}

	response := &dto.Device{
		GUID:         guid,
		Hostname:     "test-device-renamed",
		Tags:         []string{"lab", "floor-2"},
		MPSUsername:  "admin",
		MPSPassword:  "P@ssw0rd!",
		Username:     "admin",
		Password:     "AmtP@ss123",
		MEBXPassword: "mebxsecret",
	}

	devicesFeature, engine := devicesTest(t)

	devicesFeature.EXPECT().
		Update(context.Background(), incoming, expectedFields).
		Return(response, nil)

	body := []byte(`{"guid":"` + guid + `","hostname":"test-device-renamed"}`)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	expected, _ := json.Marshal(response)
	require.Equal(t, string(expected), w.Body.String())
}

func TestDevicesInsertDefaultsUseTLSToTrueWhenOmitted(t *testing.T) {
	t.Parallel()

	devicesFeature, engine := devicesTest(t)

	expected := &dto.Device{
		ConnectionStatus: false,
		Hostname:         "host-no-tls-field",
		GUID:             "123e4567-e89b-12d3-a456-426614174000",
		Username:         "admin1",
		Password:         "password1",
		UseTLS:           true,
		AllowSelfSigned:  true,
	}

	devicesFeature.EXPECT().Insert(context.Background(), expected).Return(expected, nil)

	body := []byte(`{"connectionStatus":false,"hostname":"host-no-tls-field","guid":"123e4567-e89b-12d3-a456-426614174000","username":"admin1","password":"password1"}`)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code)

	jsonBytes, _ := json.Marshal(expected)
	require.Equal(t, string(jsonBytes), w.Body.String())
}

func TestDevicesInsertDefaultsAllowSelfSignedToTrueWhenOmitted(t *testing.T) {
	t.Parallel()

	devicesFeature, engine := devicesTest(t)

	expected := &dto.Device{
		ConnectionStatus: false,
		Hostname:         "host-no-self-signed-field",
		GUID:             "123e4567-e89b-12d3-a456-426614174001",
		Username:         "admin1",
		Password:         "password1",
		UseTLS:           true,
		AllowSelfSigned:  true,
	}

	devicesFeature.EXPECT().Insert(context.Background(), expected).Return(expected, nil)

	body := []byte(`{"connectionStatus":false,"hostname":"host-no-self-signed-field","guid":"123e4567-e89b-12d3-a456-426614174001","username":"admin1","password":"password1"}`)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code)

	jsonBytes, _ := json.Marshal(expected)
	require.Equal(t, string(jsonBytes), w.Body.String())
}

func TestDevicesInsertHonorsExplicitUseTLSFalse(t *testing.T) {
	t.Parallel()

	devicesFeature, engine := devicesTest(t)

	expected := &dto.Device{
		ConnectionStatus: false,
		Hostname:         "host-explicit-false",
		GUID:             "123e4567-e89b-12d3-a456-426614174001",
		Username:         "admin1",
		Password:         "password1",
		UseTLS:           false,
		AllowSelfSigned:  false,
	}

	devicesFeature.EXPECT().Insert(context.Background(), expected).Return(expected, nil)

	body := []byte(`{"connectionStatus":false,"hostname":"host-explicit-false","guid":"123e4567-e89b-12d3-a456-426614174001","username":"admin1","password":"password1","useTLS":false,"allowSelfSigned":false}`)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code)

	jsonBytes, _ := json.Marshal(expected)
	require.Equal(t, string(jsonBytes), w.Body.String())
}

func TestDevicesInsertNamesTheExistingRecordOnConflict(t *testing.T) {
	t.Parallel()

	devicesFeature, engine := devicesTest(t)

	devicesFeature.EXPECT().
		Insert(context.Background(), gomock.Any()).
		Return(nil, devices.ExistsError{GUID: "123e4567-e89b-12d3-a456-426614174001", Discovered: true, Err: devices.ErrDatabase})

	body := []byte(`{"hostname":"host","guid":"123e4567-e89b-12d3-a456-426614174001","username":"admin1","password":"password1"}`)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusConflict, w.Code)
	require.JSONEq(t, `{"error":"This device is already in Discovered.","message":"This device is already in Discovered.","guid":"123e4567-e89b-12d3-a456-426614174001","discovered":true}`, w.Body.String())
}

func TestDevicesInsertRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	_, engine := devicesTest(t)

	// Invalid JSON should fail during request binding.
	body := []byte(`{invalid json}`)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestDevicesUpdateEchoedListResponseOmitsPasswordProperties(t *testing.T) {
	t.Parallel()

	stored := dto.Device{
		GUID:         testDeviceGUID,
		Hostname:     "test-device",
		Tags:         []string{"lab"},
		Username:     "admin",
		MPSPassword:  "encrypted-mps",
		MEBXPassword: "encrypted-mebx",
	}

	devicesFeature, engine := devicesTest(t)

	devicesFeature.EXPECT().
		Get(context.Background(), 25, 0, entity.DeviceOrderBy{}, "").
		Return([]dto.Device{stored}, nil)

	listReq, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/devices", http.NoBody)
	require.NoError(t, err)

	listResp := httptest.NewRecorder()
	engine.ServeHTTP(listResp, listReq)
	require.Equal(t, http.StatusOK, listResp.Code)

	var listed []map[string]any
	require.NoError(t, json.Unmarshal(listResp.Body.Bytes(), &listed))
	require.Len(t, listed, 1)

	listed[0]["tags"] = []string{"lab", "floor-2"}

	body, err := json.Marshal(listed[0])
	require.NoError(t, err)

	devicesFeature.EXPECT().
		Update(context.Background(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, d *dto.Device, fields map[string]bool) (*dto.Device, error) {
			require.True(t, fields["tags"])
			require.NotContains(t, fields, "password")
			require.NotContains(t, fields, "mpspassword")
			require.NotContains(t, fields, "mebxpassword")

			return d, nil
		})

	patchReq, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	patchResp := httptest.NewRecorder()
	engine.ServeHTTP(patchResp, patchReq)

	require.Equal(t, http.StatusOK, patchResp.Code)
}

// encoding/json unmarshals case-insensitively; the merge must see the field as
// provided regardless of the casing the client used.
func TestDevicesUpdatePartialPatchMixedCaseKeys(t *testing.T) {
	t.Parallel()

	guid := testDeviceGUID

	incoming := &dto.Device{
		GUID:     guid,
		Hostname: "test-device-renamed",
	}

	expectedFields := map[string]bool{"guid": true, "hostname": true}

	devicesFeature, engine := devicesTest(t)

	devicesFeature.EXPECT().
		Update(context.Background(), incoming, expectedFields).
		Return(incoming, nil)

	body := []byte(`{"GUID":"` + guid + `","Hostname":"test-device-renamed"}`)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
}

func TestDevicesUpdatePartialPatchTracksDeviceInfoSubfields(t *testing.T) {
	t.Parallel()

	guid := testDeviceGUID
	discovered := true

	incoming := &dto.Device{
		GUID: guid,
		DeviceInfo: &dto.DeviceInfo{
			FWVersion:  "16.1.30",
			Discovered: &discovered,
		},
	}

	expectedFields := map[string]bool{
		"guid":                  true,
		"deviceinfo":            true,
		"deviceinfo.fwversion":  true,
		"deviceinfo.discovered": true,
	}

	devicesFeature, engine := devicesTest(t)

	devicesFeature.EXPECT().
		Update(context.Background(), incoming, expectedFields).
		Return(incoming, nil)

	body := []byte(`{"guid":"` + guid + `","deviceInfo":{"fwVersion":"16.1.30","discovered":true}}`)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
}

func TestCollectNestedJSONFields(t *testing.T) {
	t.Parallel()

	t.Run("collects nested keys", func(t *testing.T) {
		t.Parallel()

		fields := map[string]bool{}
		collectNestedJSONFields("deviceinfo", json.RawMessage(`{"fwVersion":"16.1.30","upid":{"csmeId":"x"}}`), fields, 0)

		require.True(t, fields["deviceinfo.fwversion"])
		require.True(t, fields["deviceinfo.upid"])
		require.True(t, fields["deviceinfo.upid.csmeid"])
	})

	t.Run("stops at max depth", func(t *testing.T) {
		t.Parallel()

		fields := map[string]bool{}
		collectNestedJSONFields("deviceinfo", json.RawMessage(`{"fwVersion":"16.1.30"}`), fields, maxNestedJSONFieldDepth)

		require.Empty(t, fields)
	})

	t.Run("ignores non-object payload", func(t *testing.T) {
		t.Parallel()

		fields := map[string]bool{}
		collectNestedJSONFields("deviceinfo", json.RawMessage(`"not-an-object"`), fields, 0)

		require.Empty(t, fields)
	})
}

func TestDevicesInsertDefaultsTLSAndSelfSignedWhenOmitted(t *testing.T) {
	t.Parallel()

	incoming := &dto.Device{
		AllowSelfSigned: true,
		GUID:            testDeviceGUID,
		Hostname:        "test-device",
		UseTLS:          true,
	}

	devicesFeature, engine := devicesTest(t)
	devicesFeature.EXPECT().
		Insert(context.Background(), incoming).
		Return(incoming, nil)

	body := []byte(`{
		"guid":"` + testDeviceGUID + `",
		"hostname":"test-device"
	}`)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code)

	expected, _ := json.Marshal(incoming)
	require.Equal(t, string(expected), w.Body.String())
}

func TestDevicesInsertAcceptsFullDeviceInfo(t *testing.T) {
	t.Parallel()

	lmsInstalled := false
	discovered := true
	amtEnabledInBIOS := true
	dhcpEnabled := true
	ethernetAdapterCount := 2
	monitorConnected := true
	ieee8021xEnabled := false

	incoming := &dto.Device{
		GUID:            testDeviceGUID,
		Hostname:        "test-device",
		UseTLS:          true,
		AllowSelfSigned: true,
		DeviceInfo: &dto.DeviceInfo{
			FWVersion:       "16.1.30",
			FWBuild:         "3400",
			FWSku:           "11",
			Discovered:      &discovered,
			CurrentMode:     "Admin",
			Features:        "SOL,IDER,KVM",
			IPAddress:       "10.0.0.12",
			FirstDiscovered: &timeNow,
			LastSynced:      &timeNow,
			TLSMode:         "TLS 1.2",
			UPID: map[string]json.RawMessage{
				"oemPlatformIdType": json.RawMessage(`"Not Set (0)"`),
				"oemId":             json.RawMessage(`""`),
				"csmeId":            json.RawMessage(`"4A45A39C5ED9462082510000"`),
			},
			AMTEnabledInBIOS:     &amtEnabledInBIOS,
			MEInterfaceVersion:   "16.1.25.2124",
			DHCPEnabled:          &dhcpEnabled,
			CertHashes:           []string{"a1b2c3", "d4e5f6"},
			LMSInstalled:         &lmsInstalled,
			LMSVersion:           "2410.5.0.0",
			OSName:               "linux",
			OSVersion:            "6.8.0-51-generic",
			OSDistro:             "Ubuntu 24.04 LTS",
			CPUModel:             "Intel(R) Core(TM) Ultra 7 165H",
			SerialNumber:         "PF4ABCDE",
			OSIPAddress:          "10.49.76.163",
			EthernetAdapterCount: &ethernetAdapterCount,
			MonitorConnected:     &monitorConnected,
			IEEE8021XEnabled:     &ieee8021xEnabled,
		},
	}

	devicesFeature, engine := devicesTest(t)

	devicesFeature.EXPECT().
		Insert(context.Background(), incoming).
		Return(incoming, nil)

	body := []byte(`{
		"guid":"` + testDeviceGUID + `",
		"hostname":"test-device",
		"deviceInfo":{
			"fwVersion":"16.1.30",
			"fwBuild":"3400",
			"fwSku":"11",
			"discovered":true,
			"currentMode":"Admin",
			"features":"SOL,IDER,KVM",
			"ipAddress":"10.0.0.12",
			"firstDiscovered":"` + timeNow.Format(time.RFC3339Nano) + `",
			"lastSynced":"` + timeNow.Format(time.RFC3339Nano) + `",
			"tlsMode":"TLS 1.2",
			"upid":{
				"oemPlatformIdType":"Not Set (0)",
				"oemId":"",
				"csmeId":"4A45A39C5ED9462082510000"
			},
			"amtEnabledInBIOS":true,
			"meInterfaceVersion":"16.1.25.2124",
			"dhcpEnabled":true,
			"certHashes":["a1b2c3","d4e5f6"],
			"lmsInstalled":false,
			"lmsVersion":"2410.5.0.0",
			"osName":"linux",
			"osVersion":"6.8.0-51-generic",
			"osDistro":"Ubuntu 24.04 LTS",
			"cpuModel":"Intel(R) Core(TM) Ultra 7 165H",
			"serialNumber":"PF4ABCDE",
			"osIpAddress":"10.49.76.163",
			"ethernetAdapterCount":2,
			"monitorConnected":true,
			"ieee8021xEnabled":false
		}
	}`)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/devices", bytes.NewBuffer(body))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code)

	expected, _ := json.Marshal(incoming)
	require.Equal(t, string(expected), w.Body.String())
}

// TestLoginRedirection verifies the device redirection token endpoint
func TestLoginRedirection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// deviceID is the GUID as it appears in the request path.
		deviceID string
		// expectedClaim is the deviceId the token must carry; empty means deviceID.
		expectedClaim string
		mock          func(devFeature *mocks.MockDeviceManagementFeature)
		expectedCode  int
		expectedErr   bool
	}{
		{
			name:     "login redirection - success",
			deviceID: "test-device-guid",
			mock: func(devFeature *mocks.MockDeviceManagementFeature) {
				devFeature.EXPECT().GetByID(context.Background(), "test-device-guid", "", false).
					Return(&dto.Device{GUID: "test-device-guid", Hostname: "test-host", TenantID: "tenant-a"}, nil)
			},
			expectedCode: http.StatusOK,
			expectedErr:  false,
		},
		{
			name:          "login redirection - mixed-case guid is normalized in claim",
			deviceID:      "Test-Device-GUID",
			expectedClaim: "test-device-guid",
			mock: func(devFeature *mocks.MockDeviceManagementFeature) {
				devFeature.EXPECT().GetByID(context.Background(), "Test-Device-GUID", "", false).
					Return(&dto.Device{GUID: "test-device-guid", Hostname: "test-host"}, nil)
			},
			expectedCode: http.StatusOK,
			expectedErr:  false,
		},
		{
			name:     "login redirection - device not found",
			deviceID: "invalid-guid",
			mock: func(devFeature *mocks.MockDeviceManagementFeature) {
				devFeature.EXPECT().GetByID(context.Background(), "invalid-guid", "", false).
					Return(nil, devices.ErrNotFound)
			},
			expectedCode: http.StatusNotFound,
			expectedErr:  true,
		},
		{
			name:     "login redirection - database error",
			deviceID: "test-device-guid",
			mock: func(devFeature *mocks.MockDeviceManagementFeature) {
				devFeature.EXPECT().GetByID(context.Background(), "test-device-guid", "", false).
					Return(nil, devices.ErrDatabase)
			},
			expectedCode: http.StatusBadRequest,
			expectedErr:  true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			devicesFeature, engine := devicesTest(t)
			tc.mock(devicesFeature)

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
				"/api/v1/authorize/redirection/"+tc.deviceID, http.NoBody)
			require.NoError(t, err)

			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)

			require.Equal(t, tc.expectedCode, w.Code)

			if !tc.expectedErr && tc.expectedCode == http.StatusOK {
				// Parse response
				var response map[string]string

				err := json.Unmarshal(w.Body.Bytes(), &response)
				require.NoError(t, err)

				tokenString, ok := response["token"]
				require.True(t, ok, "token field not found in response")
				require.NotEmpty(t, tokenString)

				expectedClaim := tc.expectedClaim
				if expectedClaim == "" {
					expectedClaim = tc.deviceID
				}

				// Decode and verify token expiration and device binding
				verifyRedirectionToken(t, tokenString, expectedClaim)
			}
		})
	}
}

// TestLoginRedirection_AuthDisabled checks that auth-off mode hands out an
// unsigned placeholder, which a later auth-enabled run cannot verify.
//
//nolint:paralleltest // shared global config.ConsoleConfig
func TestLoginRedirection_AuthDisabled(t *testing.T) {
	// Consume the sync.Once first so parallel tests keep the shared config after cleanup.
	setupTestConfig()

	prev := config.ConsoleConfig

	t.Cleanup(func() { config.ConsoleConfig = prev })

	config.ConsoleConfig = &config.Config{
		Auth: config.Auth{
			Disabled:                 true,
			JWTKey:                   testJWTKey,
			JWTExpiration:            time.Hour,
			RedirectionJWTExpiration: 5 * time.Minute,
		},
	}

	devicesFeature, engine := devicesTest(t)
	devicesFeature.EXPECT().GetByID(context.Background(), "test-device-guid", "", false).
		Return(&dto.Device{GUID: "test-device-guid"}, nil)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"/api/v1/authorize/redirection/test-device-guid", http.NoBody)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var response map[string]string

	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.Equal(t, authDisabledRedirectionToken, response["token"])

	_, err = jwt.Parse(response["token"], func(_ *jwt.Token) (interface{}, error) {
		return []byte(testJWTKey), nil
	})
	require.Error(t, err, "placeholder must not verify against the configured key")
}

// verifyRedirectionToken checks the token's expiration and AMT-GUID (deviceId) binding.
func verifyRedirectionToken(t *testing.T, tokenString, expectedDeviceID string) {
	t.Helper()

	// Parse the token, verifying its signature against the test signing key.
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(tokenString, &claims, func(_ *jwt.Token) (interface{}, error) {
		return []byte(config.ConsoleConfig.JWTKey), nil
	})
	require.NoError(t, err, "token should be parseable")

	// deviceId must be the device GUID
	require.Equal(t, expectedDeviceID, claims["deviceId"], "token deviceId should be the device GUID")
	// Verify expiration is set
	exp, err := claims.GetExpirationTime()
	require.NoError(t, err)
	require.NotNil(t, exp, "token should have expiration time")

	// Calculate expected expiration window
	now := time.Now()
	timeDiff := exp.Sub(now)

	// Should be approximately 5 minutes (with some tolerance for test execution time)
	expectedDuration := config.ConsoleConfig.RedirectionJWTExpiration
	tolerance := 10 * time.Second

	// Verify expiration is close to configured RedirectionJWTExpiration (5 minutes by default)
	require.True(t, timeDiff > expectedDuration-tolerance && timeDiff < expectedDuration+tolerance,
		"token expiration should be ~5 minutes, got %v", timeDiff)

	// Specifically verify it's NOT 24 hours (the bug)
	maxWrongExpiration := 24 * time.Hour
	require.True(t, timeDiff < maxWrongExpiration-time.Hour,
		"token expiration time %v is suspiciously close to 24 hours (the bug)", timeDiff)
}

type stubAdminAuth struct {
	adminauth.Feature
	tag    string
	tagErr error
}

func (s stubAdminAuth) Tag() (string, error) { return s.tag, s.tagErr }

// TestLoginRedirection_KeyringBindsCredential checks that keyring mode binds
// redirection tokens to the stored password, so a password change revokes them.
//
//nolint:paralleltest // shared global config.ConsoleConfig
func TestLoginRedirection_KeyringBindsCredential(t *testing.T) {
	setupTestConfig()

	prev := config.ConsoleConfig

	t.Cleanup(func() { config.ConsoleConfig = prev })

	config.ConsoleConfig = &config.Config{Auth: config.Auth{
		JWTKey: testJWTKey, JWTExpiration: time.Hour, RedirectionJWTExpiration: 5 * time.Minute,
	}}

	request := func(t *testing.T, auth adminauth.Feature) *httptest.ResponseRecorder {
		t.Helper()

		device := mocks.NewMockDeviceManagementFeature(gomock.NewController(t))
		device.EXPECT().GetByID(gomock.Any(), "guid", "", false).Return(&dto.Device{GUID: "guid"}, nil)

		log := logger.New("error")
		engine := gin.New()
		engine.Use(middleware.ResolveTenant(log))
		NewDeviceRoutes(engine.Group("/api/v1"), device, log, auth)

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
			"/api/v1/authorize/redirection/guid", http.NoBody)
		require.NoError(t, err)

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		return w
	}

	t.Run("token carries the credential tag", func(t *testing.T) { //nolint:paralleltest // shared config
		w := request(t, stubAdminAuth{tag: "current-tag"})
		require.Equal(t, http.StatusOK, w.Code)

		var body map[string]string

		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))

		claims := jwt.MapClaims{}
		_, _, err := jwt.NewParser().ParseUnverified(body["token"], claims)
		require.NoError(t, err)
		require.Equal(t, "current-tag", claims[adminauth.CredentialClaim])
	})

	t.Run("unreadable keyring fails closed", func(t *testing.T) { //nolint:paralleltest // shared config
		w := request(t, stubAdminAuth{tagErr: adminauth.ErrStorageUnavailable})
		require.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
