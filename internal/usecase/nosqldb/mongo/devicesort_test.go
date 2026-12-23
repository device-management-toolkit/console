package mongo

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/device-management-toolkit/console/internal/entity"
)

func TestDeviceSort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		orderBy entity.DeviceOrderBy
		sort    bson.D
	}{
		{"default is guid ascending", entity.DeviceOrderBy{}, bson.D{{Key: "guid", Value: 1}}},
		{"guid descending", entity.DeviceOrderBy{Field: entity.DeviceSortGUID, Descending: true}, bson.D{{Key: "guid", Value: -1}}},
		{
			"connection status descending with guid tie-break",
			entity.DeviceOrderBy{Field: entity.DeviceSortConnectionStatus, Descending: true},
			bson.D{{Key: "connectionstatus", Value: -1}, {Key: "guid", Value: 1}},
		},
		{"unknown field falls back to guid", entity.DeviceOrderBy{Field: "password"}, bson.D{{Key: "guid", Value: 1}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.sort, deviceSort(tc.orderBy))
		})
	}
}

func TestHostnameSortPipeline(t *testing.T) {
	t.Parallel()

	filter := bson.M{fieldTenantID: "TenantA"}

	t.Run("descending page", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, mongo.Pipeline{
			// The filter is matched as given, with no collation, so tenant ids stay case-sensitive.
			{{Key: "$match", Value: filter}},
			{{Key: "$addFields", Value: bson.D{{Key: "hostnamesortkey", Value: bson.D{{Key: "$toLower", Value: "$hostname"}}}}}},
			{{Key: "$sort", Value: bson.D{{Key: "hostnamesortkey", Value: -1}, {Key: "guid", Value: 1}}}},
			{{Key: "$skip", Value: int64(20)}},
			{{Key: "$limit", Value: int64(10)}},
			{{Key: "$project", Value: bson.D{{Key: "hostnamesortkey", Value: 0}}}},
		}, hostnameSortPipeline(filter, true, 10, 20))
	})

	t.Run("ascending with no limit", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, mongo.Pipeline{
			{{Key: "$match", Value: filter}},
			{{Key: "$addFields", Value: bson.D{{Key: "hostnamesortkey", Value: bson.D{{Key: "$toLower", Value: "$hostname"}}}}}},
			{{Key: "$sort", Value: bson.D{{Key: "hostnamesortkey", Value: 1}, {Key: "guid", Value: 1}}}},
			{{Key: "$skip", Value: int64(0)}},
			{{Key: "$project", Value: bson.D{{Key: "hostnamesortkey", Value: 0}}}},
		}, hostnameSortPipeline(filter, false, 0, 0))
	})
}
