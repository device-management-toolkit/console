package sqldb

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Masterminds/squirrel"

	"github.com/device-management-toolkit/console/internal/entity"
)

var deviceLikeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

const (
	deviceGUIDColumn         = "guid"
	deviceHostnameColumn     = "hostname"
	deviceTenantColumn       = "tenantid"
	deviceFriendlyNameColumn = "friendlyname"
)

func sqlDeviceFilter(filter *entity.DeviceFilter) squirrel.Sqlizer {
	if len(filter.Children) > 0 {
		children := make([]squirrel.Sqlizer, 0, len(filter.Children))
		for _, child := range filter.Children {
			children = append(children, sqlDeviceFilter(child))
		}

		if filter.Operator == "or" {
			return squirrel.Or(children)
		}

		return squirrel.And(children)
	}

	column := entity.DeviceListColumn(filter.Field)
	if filter.Field == entity.DeviceLMS {
		return squirrel.Eq{column: filter.Value == "true"}
	}

	switch filter.Operator {
	case "contains":
		return squirrel.Expr(column+" LIKE ? ESCAPE '!'", "%"+deviceLikeEscaper.Replace(filter.Value)+"%")
	case "startswith":
		return squirrel.Expr(column+" LIKE ? ESCAPE '!'", deviceLikeEscaper.Replace(filter.Value)+"%")
	default:
		return squirrel.Eq{column: filter.Value}
	}
}

func (r *DeviceRepo) deviceListPredicate(tenantID string, query entity.DeviceListQuery) squirrel.And {
	where := squirrel.And{squirrel.Eq{deviceTenantColumn: tenantID}}
	if query.Managed {
		where = append(where, squirrel.Expr(activatedWhere))
	}

	if query.Discovered {
		where = append(where, squirrel.Eq{"discovered": true})
	}

	if query.Hostname != "" {
		where = append(where, squirrel.Eq{deviceHostnameColumn: query.Hostname})
	}

	if query.FriendlyName != "" {
		where = append(where, squirrel.Eq{deviceFriendlyNameColumn: query.FriendlyName})
	}

	if query.Tags != "" {
		where = append(where, r.deviceListTags(query.Tags, query.TagMethod))
	}

	if query.Filter != nil {
		where = append(where, sqlDeviceFilter(query.Filter))
	}

	return where
}

func (r *DeviceRepo) deviceListTags(tags, method string) squirrel.Sqlizer {
	var matches []squirrel.Sqlizer

	for tag := range strings.SplitSeq(tags, ",") {
		token := "," + tag + ","
		if r.IsEmbedded {
			matches = append(matches, squirrel.Expr("instr(',' || tags || ',', ?) > 0", token))
		} else {
			matches = append(matches, squirrel.Expr("strpos(',' || tags || ',', ?) > 0", token))
		}
	}

	if method == "AND" {
		return squirrel.And(matches)
	}

	return squirrel.Or(matches)
}

func (r *DeviceRepo) deviceListOrder(order []entity.DeviceSort) []string {
	collation := ` COLLATE "C"`
	if r.IsEmbedded {
		collation = " COLLATE BINARY"
	}

	fields := make([]string, 0, len(order)+1)
	hasGUID := false

	for _, item := range order {
		column := entity.DeviceListColumn(item.Field)
		if item.Field == entity.DeviceAMTVersion {
			column = entity.DeviceVersionSortColumn
		}

		if column == deviceGUIDColumn {
			hasGUID = true
		}

		if item.Field != "connectionStatus" && item.Field != entity.DeviceLMS {
			column += collation
		}

		fields = append(fields, column+deviceOrderDirection(item))
	}

	if !hasGUID {
		fields = append(fields, deviceGUIDColumn+collation)
	}

	return fields
}

func deviceOrderDirection(item entity.DeviceSort) string {
	if item.Field == entity.DeviceLMS {
		if item.Descending {
			return " DESC NULLS LAST"
		}

		return " ASC NULLS FIRST"
	}

	if item.Descending {
		return " DESC"
	}

	return ""
}

func (r *DeviceRepo) ListDevices(ctx context.Context, tenantID string, query entity.DeviceListQuery) ([]entity.Device, int, error) {
	const defaultTop = 100

	top := defaultTop
	if query.Top > 0 {
		top = query.Top
	}

	where := r.deviceListPredicate(tenantID, query)

	var count int

	if query.Count {
		statement, args, err := r.Builder.Select("COUNT(*)").From("devices").Where(where).ToSql()
		if err != nil {
			return nil, 0, fmt.Errorf("build device count: %w", err)
		}

		if err := r.Pool.QueryRowContext(ctx, statement, args...).Scan(&count); err != nil {
			return nil, 0, fmt.Errorf("count matching devices: %w", err)
		}
	}

	rows, err := r.readDeviceList(ctx, r.deviceListRows().Where(where).
		OrderBy(r.deviceListOrder(query.Order)...).Limit(uint64(top)).Offset(uint64(max(query.Skip, 0))), "ListDevices")

	return rows, count, err
}

// BackfillDeviceInventory resumes from rows without an inventory projection.
// Each atomic update checks the original source fields to avoid writing a stale projection.
func (r *DeviceRepo) BackfillDeviceInventory(ctx context.Context) error {
	const batchSize = 500
	for {
		devices, err := r.pendingDeviceInventory(ctx, batchSize)
		if err != nil {
			return err
		}

		if len(devices) == 0 {
			return nil
		}

		for i := range devices {
			if err := r.backfillDeviceInventory(ctx, &devices[i]); err != nil {
				return err
			}
		}
	}
}

func (r *DeviceRepo) pendingDeviceInventory(ctx context.Context, batchSize uint64) ([]entity.Device, error) {
	fields := []string{deviceGUIDColumn, deviceTenantColumn, deviceHostnameColumn, deviceFriendlyNameColumn, "mpsinstance", "mpsusername", "dnssuffix", "deviceinfo"}
	for index, field := range fields {
		fields[index] = "COALESCE(" + field + ", '')"
	}

	statement, args, err := r.Builder.Select(fields...).From("devices").
		Where("skutype IS NULL").Limit(batchSize).ToSql()
	if err != nil {
		return nil, fmt.Errorf("build inventory backfill read: %w", err)
	}

	rows, err := r.Pool.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, fmt.Errorf("read inventory backfill batch: %w", err)
	}
	defer rows.Close()

	var devices []entity.Device

	for rows.Next() {
		var device entity.Device
		if err := rows.Scan(&device.GUID, &device.TenantID, &device.Hostname, &device.FriendlyName,
			&device.MPSInstance, &device.MPSUsername, &device.DNSSuffix, &device.DeviceInfo); err != nil {
			return nil, fmt.Errorf("scan device for inventory backfill: %w", err)
		}

		devices = append(devices, device)
	}

	return devices, rows.Err()
}

func (r *DeviceRepo) backfillDeviceInventory(ctx context.Context, device *entity.Device) error {
	projection := entity.DeviceListFields(device)

	update := r.Builder.Update("devices").
		Where(squirrel.Eq{deviceGUIDColumn: device.GUID, deviceTenantColumn: device.TenantID}).
		Where("skutype IS NULL").
		Where(squirrel.Eq{
			"COALESCE(deviceinfo, '')": device.DeviceInfo, "COALESCE(hostname, '')": device.Hostname,
			"COALESCE(friendlyname, '')": device.FriendlyName, "COALESCE(mpsinstance, '')": device.MPSInstance,
			"COALESCE(mpsusername, '')": device.MPSUsername, "COALESCE(dnssuffix, '')": device.DNSSuffix,
		})
	for _, field := range slices.Sorted(maps.Keys(projection)) {
		update = update.Set(field, projection[field])
	}

	statement, args, err := update.ToSql()
	if err != nil {
		return fmt.Errorf("build inventory backfill write: %w", err)
	}

	if _, err := r.Pool.ExecContext(ctx, statement, args...); err != nil {
		return fmt.Errorf("backfill inventory for %s: %w", device.GUID, err)
	}

	return nil
}
