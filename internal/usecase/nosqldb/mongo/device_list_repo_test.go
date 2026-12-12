package mongo_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/event"

	"github.com/device-management-toolkit/console/internal/entity"
	mongo "github.com/device-management-toolkit/console/internal/usecase/nosqldb/mongo"
)

const deviceListNamespace = "testdb." + mongo.CollectionDevices

func TestDeviceRepo_ListDevices(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		count     bool
		responses []bson.D
		errText   string
	}{
		{
			name:  "count before pagination",
			count: true,
			responses: []bson.D{
				findResponse(deviceListNamespace, bson.D{{Key: "n", Value: int64(3)}}),
				findResponse(deviceListNamespace, bson.D{{Key: "guid", Value: "g2"}}),
			},
		},
		{name: "count error", count: true, responses: []bson.D{commandErrorResponse()}, errText: "count matching devices"},
		{name: "find error", responses: []bson.D{commandErrorResponse()}, errText: "query matching devices"},
		{
			name:      "decode error",
			responses: []bson.D{findResponse(deviceListNamespace, bson.D{{Key: "guid", Value: bson.A{"bad"}}})},
			errText:   "decode matching devices",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			db, deployment := newMockedDB(t)
			deployment.AddResponses(test.responses...)

			repo := mongo.NewDeviceRepo(db)
			query := entity.DeviceListQuery{
				Count: test.count, Top: 1, Skip: 1, Discovered: true, Tags: "lab,qa", TagMethod: "AND",
				Filter: &entity.DeviceFilter{Field: entity.DeviceAMTVersion, Operator: "startswith", Value: "16"},
				Order:  []entity.DeviceSort{{Field: entity.DeviceAMTVersion, Descending: true}},
			}

			rows, count, err := repo.ListDevices(t.Context(), "tenant", query)
			if test.errText != "" {
				require.ErrorContains(t, err, test.errText)

				return
			}

			require.NoError(t, err)
			require.Equal(t, 3, count)
			require.Len(t, rows, 1)
			require.Equal(t, "g2", rows[0].GUID)
		})
	}
}

func TestDeviceInventoryMongoBackfill(t *testing.T) {
	t.Parallel()

	legacy := bson.D{{Key: "guid", Value: "old"}, {Key: "deviceinfo", Value: `{"fwVersion":"16.2"}`}}

	for _, test := range []struct {
		name      string
		responses []bson.D
		errText   string
	}{
		{
			name: "populates legacy record then creates indexes",
			responses: []bson.D{
				findResponse(deviceListNamespace, legacy),
				updateResponse(1),
				{{Key: "ok", Value: 1}},
			},
		},
		{
			name:      "no pending records still ensures indexes",
			responses: []bson.D{findResponse(deviceListNamespace), {{Key: "ok", Value: 1}}},
		},
		{name: "find error", responses: []bson.D{commandErrorResponse()}, errText: "read devices"},
		{
			name:      "decode error",
			responses: []bson.D{findResponse(deviceListNamespace, bson.D{{Key: "guid", Value: bson.A{"bad"}}})},
			errText:   "decode device",
		},
		{
			name:      "update error",
			responses: []bson.D{findResponse(deviceListNamespace, legacy), commandErrorResponse()},
			errText:   "backfill inventory for old",
		},
		{
			name:      "index error",
			responses: []bson.D{findResponse(deviceListNamespace), commandErrorResponse()},
			errText:   "create inventory indexes",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			db, deployment := newMockedDB(t)
			deployment.AddResponses(test.responses...)

			err := mongo.MigrateDeviceInventoryForTest(t.Context(), db)
			if test.errText != "" {
				require.ErrorContains(t, err, test.errText)

				return
			}

			require.NoError(t, err)
		})
	}
}

func TestDeviceRepo_ListDevicesSendsLiteralQueryValues(t *testing.T) {
	t.Parallel()

	var countFilter, findFilter, findSort bson.Raw

	monitor := &event.CommandMonitor{Started: func(_ context.Context, command *event.CommandStartedEvent) {
		switch command.CommandName {
		case "aggregate":
			steps, err := command.Command.Lookup("pipeline").Array().Values()
			require.NoError(t, err)
			require.NotEmpty(t, steps)
			countFilter = append(bson.Raw(nil), steps[0].Document().Lookup("$match").Document()...)
		case "find":
			findFilter = append(bson.Raw(nil), command.Command.Lookup("filter").Document()...)
			findSort = append(bson.Raw(nil), command.Command.Lookup("sort").Document()...)
		}
	}}
	db, deployment := newMockedDBWithMonitor(t, monitor)
	deployment.AddResponses(
		findResponse(deviceListNamespace, bson.D{{Key: "n", Value: int64(0)}}),
		findResponse(deviceListNamespace),
	)
	query := entity.DeviceListQuery{
		Top: 25, Count: true, Hostname: "lab:01", FriendlyName: "Rack (A) #2", Tags: "R&D.*",
		Filter: &entity.DeviceFilter{Field: entity.DeviceOS, Operator: "contains", Value: "os [test].*"},
		Order:  []entity.DeviceSort{{Field: entity.DeviceAMTVersion, Descending: true}},
	}

	_, _, err := mongo.NewDeviceRepo(db).ListDevices(t.Context(), "tenant", query)
	require.NoError(t, err)
	require.NotEmpty(t, findFilter)
	require.Equal(t, findFilter, countFilter)

	clauses, err := findFilter.Lookup("$and").Array().Values()
	require.NoError(t, err)
	require.Len(t, clauses, 5)
	require.Equal(t, "tenant", clauses[0].Document().Lookup("tenantid", "$eq").StringValue())
	require.Equal(t, query.Hostname, clauses[1].Document().Lookup("hostname", "$eq").StringValue())
	require.Equal(t, query.FriendlyName, clauses[2].Document().Lookup("friendlyname", "$eq").StringValue())

	tags, err := clauses[3].Document().Lookup("$or").Array().Values()
	require.NoError(t, err)
	require.Len(t, tags, 1)
	require.Equal(t, `(^|,)R&D\.\*(,|$)`, tags[0].Document().Lookup("tags", "$regex").StringValue())
	require.Equal(t, `os \[test\]\.\*`, clauses[4].Document().Lookup("os", "$regex").StringValue())

	var sort bson.D

	require.NoError(t, bson.Unmarshal(findSort, &sort))
	require.Equal(t, bson.D{
		{Key: entity.DeviceVersionSortColumn, Value: int32(-1)},
		{Key: "guid", Value: int32(1)},
	}, sort)
}

func TestDeviceRepo_ListDevicesWithZeroTopOnlyCounts(t *testing.T) {
	t.Parallel()

	db, deployment := newMockedDB(t)
	deployment.AddResponses(findResponse(deviceListNamespace, bson.D{{Key: "n", Value: int64(2)}}))

	rows, count, err := mongo.NewDeviceRepo(db).ListDevices(t.Context(), "tenant", entity.DeviceListQuery{
		Top: 0, Skip: 10, Count: true,
		Filter: &entity.DeviceFilter{Field: entity.DeviceSKU, Operator: "eq", Value: "vpro"},
	})
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.NotNil(t, rows)
	require.Empty(t, rows)
}
