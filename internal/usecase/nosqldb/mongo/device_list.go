package mongo

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/device-management-toolkit/console/internal/entity"
)

const (
	deviceHostnameField     = "hostname"
	deviceFriendlyNameField = "friendlyname"
)

var (
	errInvalidDeviceFilter = errors.New("invalid MongoDB device filter")
	errInvalidDeviceOrder  = errors.New("invalid MongoDB device sort field")
)

func mongoDeviceFilter(filter *entity.DeviceFilter) (bson.M, error) {
	if filter == nil {
		return nil, errInvalidDeviceFilter
	}

	switch filter.Operator {
	case "and":
		return mongoDeviceFilterGroup(opAnd, filter.Children)
	case "or":
		return mongoDeviceFilterGroup(opOr, filter.Children)
	}

	if len(filter.Children) != 0 {
		return nil, errInvalidDeviceFilter
	}

	return mongoDeviceFilterLeaf(filter)
}

func mongoDeviceFilterGroup(operator string, filters []*entity.DeviceFilter) (bson.M, error) {
	if len(filters) == 0 {
		return nil, errInvalidDeviceFilter
	}

	children := make([]bson.M, 0, len(filters))

	for _, filter := range filters {
		child, err := mongoDeviceFilter(filter)
		if err != nil {
			return nil, err
		}

		children = append(children, child)
	}

	if operator == opAnd {
		return bson.M{opAnd: children}, nil
	}

	return bson.M{opOr: children}, nil
}

func mongoDeviceFilterLeaf(filter *entity.DeviceFilter) (bson.M, error) {
	field := entity.DeviceListColumn(filter.Field)

	switch {
	case filter.Operator == "contains" && filter.Field == entity.DeviceOS:
		return bson.M{field: bson.M{opRegex: regexp.QuoteMeta(filter.Value)}}, nil
	case filter.Operator == "startswith" && filter.Field == entity.DeviceAMTVersion:
		return bson.M{field: bson.M{opRegex: "^" + regexp.QuoteMeta(filter.Value)}}, nil
	case filter.Operator == "eq" && filter.Field == entity.DeviceLMS:
		switch filter.Value {
		case "true":
			return bson.M{field: bson.M{opEq: true}}, nil
		case "false":
			return bson.M{field: bson.M{opEq: false}}, nil
		}
	case filter.Operator == "eq" && (filter.Field == entity.DeviceSKU || filter.Field == entity.DeviceMode):
		return bson.M{field: bson.M{opEq: filter.Value}}, nil
	}

	return nil, errInvalidDeviceFilter
}

func mongoDeviceListTags(tags, method string) bson.M {
	var matches []bson.M
	for tag := range strings.SplitSeq(tags, ",") {
		matches = append(matches, bson.M{fieldTags: bson.M{opRegex: "(^|,)" + regexp.QuoteMeta(tag) + "(,|$)"}})
	}

	if method == "AND" {
		return bson.M{opAnd: matches}
	}

	return bson.M{opOr: matches}
}

func mongoDeviceListPredicate(tenantID string, query entity.DeviceListQuery) (bson.M, error) {
	where := []bson.M{{fieldTenantID: bson.M{opEq: tenantID}}}
	if query.Managed {
		where = append(where, bson.M{opNor: bson.A{discoveredStateFilter()}})
	}

	if query.Discovered {
		where = append(where, discoveredStateFilter())
	}

	if query.Hostname != "" {
		where = append(where, bson.M{deviceHostnameField: bson.M{opEq: query.Hostname}})
	}

	if query.FriendlyName != "" {
		where = append(where, bson.M{deviceFriendlyNameField: bson.M{opEq: query.FriendlyName}})
	}

	if query.Tags != "" {
		where = append(where, mongoDeviceListTags(query.Tags, query.TagMethod))
	}

	if query.Filter != nil {
		inventory, err := mongoDeviceFilter(query.Filter)
		if err != nil {
			return nil, err
		}

		where = append(where, inventory)
	}

	return bson.M{opAnd: where}, nil
}

func mongoDeviceListOrder(order []entity.DeviceSort) (bson.D, error) {
	result := make(bson.D, 0, len(order)+1)
	seen := make(map[string]bool)

	for _, item := range order {
		field := entity.DeviceListColumn(item.Field)
		if field == "" {
			return nil, errInvalidDeviceOrder
		}

		if item.Field == entity.DeviceAMTVersion {
			field = entity.DeviceVersionSortColumn
		}

		if seen[field] {
			continue
		}

		seen[field] = true

		direction := 1
		if item.Descending {
			direction = -1
		}

		result = append(result, bson.E{Key: field, Value: direction})
	}

	if !seen[fieldGUID] {
		result = append(result, bson.E{Key: fieldGUID, Value: 1})
	}

	return result, nil
}

func (r *DeviceRepo) ListDevices(ctx context.Context, tenantID string, query entity.DeviceListQuery) ([]entity.Device, int, error) {
	result := make([]entity.Device, 0)
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return result, 0, nil
	}

	filter, err := mongoDeviceListPredicate(tenantID, query)
	if err != nil {
		return nil, 0, err
	}

	order, err := mongoDeviceListOrder(query.Order)
	if err != nil {
		return nil, 0, err
	}

	var count int64

	if query.Count {
		count, err = r.col.CountDocuments(ctx, filter)
		if err != nil {
			return nil, 0, fmt.Errorf("count matching devices: %w", err)
		}
	}

	// MongoDB treats a limit of zero as unlimited.
	if query.Top <= 0 {
		return result, int(count), nil
	}

	cur, err := r.col.Find(ctx, filter, options.Find().SetSort(order).
		SetSkip(int64(max(query.Skip, 0))).SetLimit(int64(query.Top)))
	if err != nil {
		return nil, 0, fmt.Errorf("query matching devices: %w", err)
	}
	defer cur.Close(ctx)

	if err := cur.All(ctx, &result); err != nil {
		return nil, 0, fmt.Errorf("decode matching devices: %w", err)
	}

	return result, int(count), nil
}

// migrateDeviceInventory resumes after partial runs using skutype as a
// per-device marker. Current writers set the projection in the same operation.
func migrateDeviceInventory(ctx context.Context, db *mongo.Database) error {
	collection := db.Collection(CollectionDevices)
	pending := bson.M{entity.DeviceSKUColumn: bson.M{"$exists": false}}

	cur, err := collection.Find(ctx, pending, options.Find().SetProjection(bson.M{
		fieldGUID: 1, fieldTenantID: 1, deviceHostnameField: 1, deviceFriendlyNameField: 1, "mpsinstance": 1,
		"mpsusername": 1, "dnssuffix": 1, "deviceinfo": 1,
	}))
	if err != nil {
		return fmt.Errorf("read devices for inventory backfill: %w", err)
	}
	defer cur.Close(ctx)

	for cur.Next(ctx) {
		var d entity.Device
		if err := cur.Decode(&d); err != nil {
			return fmt.Errorf("decode device for inventory backfill: %w", err)
		}

		where := bson.M{fieldGUID: d.GUID, entity.DeviceSKUColumn: pending[entity.DeviceSKUColumn]}
		if _, err := collection.UpdateOne(ctx, where, bson.M{"$set": entity.DeviceListFields(&d)}); err != nil {
			return fmt.Errorf("backfill inventory for %s: %w", d.GUID, err)
		}
	}

	if err := cur.Err(); err != nil {
		return fmt.Errorf("scan devices for inventory backfill: %w", err)
	}

	var indexes []mongo.IndexModel
	for _, field := range []string{entity.DeviceSKUColumn, entity.DeviceVersionSortColumn, "activationtype"} {
		indexes = append(indexes, mongo.IndexModel{Keys: bson.D{
			{Key: fieldTenantID, Value: 1}, {Key: field, Value: 1}, {Key: fieldGUID, Value: 1},
		}})
	}

	if _, err := collection.Indexes().CreateMany(ctx, indexes); err != nil {
		return fmt.Errorf("create inventory indexes: %w", err)
	}

	return nil
}
