package v1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/internal/usecase/devices"
)

func TestDeviceListRoute(t *testing.T) {
	t.Parallel()
	feature, engine := devicesTest(t)
	feature.EXPECT().ListDevices(gomock.Any(), "", gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, query entity.DeviceListQuery) ([]dto.Device, int, error) {
			require.Equal(t, 0, query.Top)
			require.Equal(t, "lab", query.Tags)
			require.True(t, query.Count)
			require.Equal(t, "vpro", query.Filter.Value)
			require.True(t, query.Order[0].Descending)

			return []dto.Device{}, 3, nil
		},
	)

	values := url.Values{"$filter": {"skuType eq 'vPro'"}, "$orderby": {"amtVersion desc"}, "$top": {"0"}, "$count": {"true"}, "tags": {"lab"}}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/devices?"+values.Encode(), http.NoBody))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.JSONEq(t, `{"totalCount":3,"data":[]}`, recorder.Body.String())
}

func TestDeviceListUnsupportedRoute(t *testing.T) {
	t.Parallel()
	feature, engine := devicesTest(t)
	feature.EXPECT().ListDevices(gomock.Any(), "", gomock.Any()).Return(nil, 0, devices.ErrDeviceListUnsupported)

	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/devices?$orderby=hostname", http.NoBody))
	require.Equal(t, http.StatusNotImplemented, recorder.Code)
}

func TestDeviceListInvalidRoute(t *testing.T) {
	t.Parallel()

	for _, query := range []string{"$orderby=invalid", "$orderby=hostname+sideways", "$filter=lmsInstalled+ne+true", "$filter=&$filter=", "$orderby=hostname&$top="} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			_, engine := devicesTest(t)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/devices?"+query, http.NoBody))
			require.Equal(t, http.StatusBadRequest, recorder.Code)
		})
	}
}
