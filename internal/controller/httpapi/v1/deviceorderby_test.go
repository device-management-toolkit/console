package v1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity"
)

func TestParseDeviceOrderBy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value   string
		want    entity.DeviceOrderBy
		wantErr bool
	}{
		{value: "", want: entity.DeviceOrderBy{}},
		{value: "   ", want: entity.DeviceOrderBy{}},
		{value: "hostname", want: entity.DeviceOrderBy{Field: entity.DeviceSortHostname}},
		{value: "hostname asc", want: entity.DeviceOrderBy{Field: entity.DeviceSortHostname}},
		{value: "hostName DESC", want: entity.DeviceOrderBy{Field: entity.DeviceSortHostname, Descending: true}},
		{value: "guid desc", want: entity.DeviceOrderBy{Field: entity.DeviceSortGUID, Descending: true}},
		{value: "connectionStatus", want: entity.DeviceOrderBy{Field: entity.DeviceSortConnectionStatus}},
		{value: "connectionstatus desc", want: entity.DeviceOrderBy{Field: entity.DeviceSortConnectionStatus, Descending: true}},
		{value: "password", wantErr: true},
		{value: "tags", wantErr: true},
		{value: "hostname sideways", wantErr: true},
		{value: "hostname desc guid", wantErr: true},
		{value: "hostname,guid", wantErr: true},
		{value: "hostname; DROP TABLE devices", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.value, func(t *testing.T) {
			t.Parallel()

			got, err := parseDeviceOrderBy(tc.value)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrInvalidOrderBy)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDevicesRoutes_InvalidOrderByMessage(t *testing.T) {
	t.Parallel()

	_, engine := devicesTest(t)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/devices?$orderby=password", http.NoBody)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid $orderby parameter")
}
