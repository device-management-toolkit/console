package mongo

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/device-management-toolkit/console/internal/entity"
)

func TestMongoDeviceListUsesLiteralOperands(t *testing.T) {
	t.Parallel()

	query := entity.DeviceListQuery{
		Hostname: " Lab: A ", FriendlyName: "Rack (A) #2", Tags: "lab.*,R&D",
		Filter: &entity.DeviceFilter{Operator: "or", Children: []*entity.DeviceFilter{
			{Operator: "contains", Field: entity.DeviceOS, Value: "os [test].*"},
			{Operator: "eq", Field: entity.DeviceLMS, Value: "false"},
		}},
	}

	filter, err := mongoDeviceListPredicate("tenant", query)
	require.NoError(t, err)
	require.Equal(t, bson.M{opAnd: []bson.M{
		{fieldTenantID: bson.M{opEq: "tenant"}},
		{deviceHostnameField: bson.M{opEq: " Lab: A "}},
		{deviceFriendlyNameField: bson.M{opEq: "Rack (A) #2"}},
		{opOr: []bson.M{
			{fieldTags: bson.M{opRegex: `(^|,)lab\.\*(,|$)`}},
			{fieldTags: bson.M{opRegex: "(^|,)R&D(,|$)"}},
		}},
		{opOr: []bson.M{
			{entity.DeviceListColumn(entity.DeviceOS): bson.M{opRegex: `os \[test\]\.\*`}},
			{entity.DeviceListColumn(entity.DeviceLMS): bson.M{opEq: false}},
		}},
	}}, filter)
}

func TestMongoDeviceListRejectsUnsupportedFilterTrees(t *testing.T) {
	t.Parallel()

	for _, filter := range []*entity.DeviceFilter{
		{Operator: "unsupported", Children: []*entity.DeviceFilter{{Operator: "eq", Field: entity.DeviceSKU}}},
		{Operator: "eq", Field: "hostname", Value: "lab"},
		{Operator: "and"},
		{Operator: "or", Children: []*entity.DeviceFilter{nil}},
		{Operator: "eq", Field: entity.DeviceLMS, Value: "unknown"},
	} {
		_, err := mongoDeviceListPredicate("tenant", entity.DeviceListQuery{Filter: filter})
		require.ErrorIs(t, err, errInvalidDeviceFilter)
	}
}

func TestMongoDeviceListSortUsesMappedFields(t *testing.T) {
	t.Parallel()

	order, err := mongoDeviceListOrder([]entity.DeviceSort{
		{Field: entity.DeviceAMTVersion, Descending: true},
		{Field: "hostname"},
		{Field: entity.DeviceAMTVersion},
	})
	require.NoError(t, err)
	require.Equal(t, bson.D{
		{Key: entity.DeviceVersionSortColumn, Value: -1},
		{Key: "sorthostname", Value: 1},
		{Key: fieldGUID, Value: 1},
	}, order)

	_, err = mongoDeviceListOrder([]entity.DeviceSort{{Field: "unmapped"}})
	require.ErrorIs(t, err, errInvalidDeviceOrder)
}

var MigrateDeviceInventoryForTest = migrateDeviceInventory
