package v2

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/console/internal/controller/httpapi/middleware"
	dtov2 "github.com/device-management-toolkit/console/internal/entity/dto/v2"
	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/usecase/profiles"
	"github.com/device-management-toolkit/console/pkg/logger"
)

func profilesTest(t *testing.T) (*mocks.MockProfilesFeature, *gin.Engine) {
	t.Helper()

	mockCtl := gomock.NewController(t)
	log := logger.New("error")
	mockProfiles := mocks.NewMockProfilesFeature(mockCtl)

	engine := gin.New()
	engine.Use(middleware.ResolveTenant(log))
	NewProfileRoutes(engine.Group("/api/v2/admin"), mockProfiles, log)

	return mockProfiles, engine
}

func TestProfileExportRoutes(t *testing.T) {
	t.Parallel()

	expiresAt := time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC)

	tests := []struct {
		name         string
		method       string
		url          string
		tenantID     string
		mock         func(*mocks.MockProfilesFeature)
		expectedCode int
		retryAfter   string
		expectedBody any
	}{
		{
			name:   "export withholds key",
			method: http.MethodGet,
			url:    "/api/v2/admin/profiles/export/profile?domainName=test.com",
			mock: func(p *mocks.MockProfilesFeature) {
				p.EXPECT().ExportWithKeyID(gomock.Any(), "profile", "test.com", "").Return("yaml-content", "key-id", expiresAt, nil)
			},
			expectedCode: http.StatusOK,
			expectedBody: dtov2.ProfileExportV2Response{Filename: "profile.yaml", Content: "yaml-content", KeyID: "key-id", KeyExpiresAt: expiresAt},
		},
		{
			name:     "export passes tenant header",
			method:   http.MethodGet,
			url:      "/api/v2/admin/profiles/export/profile?domainName=test.com",
			tenantID: "tenant-id-456",
			mock: func(p *mocks.MockProfilesFeature) {
				p.EXPECT().ExportWithKeyID(gomock.Any(), "profile", "test.com", "tenant-id-456").Return("yaml-content", "key-id", expiresAt, nil)
			},
			expectedCode: http.StatusOK,
			expectedBody: dtov2.ProfileExportV2Response{Filename: "profile.yaml", Content: "yaml-content", KeyID: "key-id", KeyExpiresAt: expiresAt},
		},
		{
			name:   "export failed",
			method: http.MethodGet,
			url:    "/api/v2/admin/profiles/export/profile",
			mock: func(p *mocks.MockProfilesFeature) {
				p.EXPECT().ExportWithKeyID(gomock.Any(), "profile", "", "").Return("", "", time.Time{}, profiles.ErrDatabase)
			},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:   "export key store full",
			method: http.MethodGet,
			url:    "/api/v2/admin/profiles/export/profile",
			mock: func(p *mocks.MockProfilesFeature) {
				p.EXPECT().ExportWithKeyID(gomock.Any(), "profile", "", "").Return("", "", time.Time{}, profiles.ErrExportKeyStoreFull)
			},
			expectedCode: http.StatusServiceUnavailable,
			retryAfter:   "60",
		},
		{
			name:   "claim key",
			method: http.MethodPost,
			url:    "/api/v2/admin/profiles/export/keys/key-id",
			mock: func(p *mocks.MockProfilesFeature) {
				p.EXPECT().ClaimExportKey(gomock.Any(), "key-id", "").Return("secret", nil)
			},
			expectedCode: http.StatusOK,
			expectedBody: dtov2.ProfileExportKeyResponse{Key: "secret"},
		},
		{
			name:     "claim key passes tenant header",
			method:   http.MethodPost,
			url:      "/api/v2/admin/profiles/export/keys/key-id",
			tenantID: "tenant-id-456",
			mock: func(p *mocks.MockProfilesFeature) {
				p.EXPECT().ClaimExportKey(gomock.Any(), "key-id", "tenant-id-456").Return("secret", nil)
			},
			expectedCode: http.StatusOK,
			expectedBody: dtov2.ProfileExportKeyResponse{Key: "secret"},
		},
		{
			name:   "claim key not found",
			method: http.MethodPost,
			url:    "/api/v2/admin/profiles/export/keys/key-id",
			mock: func(p *mocks.MockProfilesFeature) {
				p.EXPECT().ClaimExportKey(gomock.Any(), "key-id", "").Return("", profiles.ErrNotFound)
			},
			expectedCode: http.StatusNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			profileFeature, engine := profilesTest(t)
			tc.mock(profileFeature)

			req, err := http.NewRequestWithContext(context.Background(), tc.method, tc.url, http.NoBody)
			require.NoError(t, err)

			if tc.tenantID != "" {
				req.Header.Set(middleware.TenantHeaderName, tc.tenantID)
			}

			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)

			require.Equal(t, tc.expectedCode, w.Code)

			if tc.retryAfter != "" {
				require.Equal(t, tc.retryAfter, w.Header().Get("Retry-After"))
			}

			if tc.expectedBody == nil {
				return
			}

			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Equal(t, "no-cache", w.Header().Get("Pragma"))

			expected, err := json.Marshal(tc.expectedBody)
			require.NoError(t, err)
			require.JSONEq(t, string(expected), w.Body.String())
		})
	}
}
