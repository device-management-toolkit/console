package entity_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/device-management-toolkit/console/internal/entity"
)

func TestDeviceOrderBy_Column(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		orderBy  entity.DeviceOrderBy
		column   string
		tieBreak bool
	}{
		{"zero value sorts by guid", entity.DeviceOrderBy{}, "guid", false},
		{"guid", entity.DeviceOrderBy{Field: entity.DeviceSortGUID, Descending: true}, "guid", false},
		{"hostname", entity.DeviceOrderBy{Field: entity.DeviceSortHostname}, "hostname", true},
		{"connection status", entity.DeviceOrderBy{Field: entity.DeviceSortConnectionStatus}, "connectionstatus", true},
		{"unknown field falls back to guid", entity.DeviceOrderBy{Field: "password; DROP TABLE devices"}, "guid", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.column, tc.orderBy.Column())
			assert.Equal(t, tc.tieBreak, tc.orderBy.TieBreak())
		})
	}
}
