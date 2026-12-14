package sqldb

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Masterminds/squirrel"

	"github.com/device-management-toolkit/console/internal/entity"
)

var errInvalidDeviceQuery = errors.New("invalid device query")

const (
	deviceListGUIDColumn     = "guid"
	deviceListHostnameColumn = "hostname"
)

var deviceListColumns = map[string]string{
	entity.DeviceSKU: "list_sku", entity.DeviceOS: "list_os", entity.DeviceAMTVersion: "list_version",
	entity.DeviceMode: "list_mode", entity.DeviceLMS: "list_lms",
	deviceListHostnameColumn: deviceListHostnameColumn, "friendlyName": "friendlyname", deviceListGUIDColumn: deviceListGUIDColumn,
	"mpsInstance": "mpsinstance", "mpsusername": "mpsusername", "dnsSuffix": "dnssuffix", "connectionStatus": "connectionstatus",
}

func deviceListFilter(filter *entity.DeviceFilter) (squirrel.Sqlizer, error) {
	if filter == nil {
		return nil, fmt.Errorf("%w: missing device filter", errInvalidDeviceQuery)
	}

	if filter.Operator == "and" || filter.Operator == "or" {
		return deviceListFilterGroup(filter)
	}

	return deviceListFilterLeaf(filter)
}

func deviceListFilterGroup(filter *entity.DeviceFilter) (squirrel.Sqlizer, error) {
	children := make([]squirrel.Sqlizer, 0, len(filter.Children))
	if len(filter.Children) == 0 {
		return nil, fmt.Errorf("%w: empty filter group", errInvalidDeviceQuery)
	}

	for _, child := range filter.Children {
		predicate, err := deviceListFilter(child)
		if err != nil {
			return nil, err
		}

		children = append(children, predicate)
	}

	if filter.Operator == "or" {
		return squirrel.Or(children), nil
	}

	return squirrel.And(children), nil
}

func deviceListFilterLeaf(filter *entity.DeviceFilter) (squirrel.Sqlizer, error) {
	column := deviceListColumns[filter.Field]
	switch {
	case filter.Operator == "eq" && (filter.Field == entity.DeviceSKU || filter.Field == entity.DeviceMode):
		return squirrel.Eq{column: filter.Value}, nil
	case filter.Operator == "eq" && filter.Field == entity.DeviceLMS && (filter.Value == "true" || filter.Value == "false"):
		return squirrel.Eq{column: filter.Value == "true"}, nil
	case filter.Operator == "contains" && filter.Field == entity.DeviceOS,
		filter.Operator == "startswith" && filter.Field == entity.DeviceAMTVersion:
		value := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(filter.Value) + "%"
		if filter.Operator == "contains" {
			value = "%" + value
		}

		return squirrel.Expr(column+" LIKE ? ESCAPE '!'", value), nil
	default:
		return nil, fmt.Errorf("%w: unsupported predicate", errInvalidDeviceQuery)
	}
}

func deviceListLegacyPredicate(query entity.DeviceListQuery) squirrel.And {
	where := squirrel.And{}
	if query.Managed {
		where = append(where, squirrel.Expr(activatedWhere))
	}

	if query.Discovered {
		where = append(where, squirrel.Eq{"discovered": true})
	}

	if query.Hostname != "" {
		where = append(where, squirrel.Eq{deviceListHostnameColumn: query.Hostname})
	}

	if query.FriendlyName != "" {
		where = append(where, squirrel.Eq{"friendlyname": query.FriendlyName})
	}

	if query.Tags != "" {
		matches := make([]squirrel.Sqlizer, 0)
		for _, tag := range strings.Split(query.Tags, ",") {
			matches = append(matches, squirrel.Expr("(',' || tags || ',') LIKE ?", "%,"+tag+",%"))
		}

		if query.TagMethod == "AND" {
			where = append(where, squirrel.And(matches))
		} else {
			where = append(where, squirrel.Or(matches))
		}
	}

	return where
}

func (repo *DeviceRepo) deviceListBase(tenant string, query entity.DeviceListQuery) (squirrel.SelectBuilder, error) {
	source, args, err := squirrel.Select("*").From("devices").Where(squirrel.Eq{"tenantid": tenant}).
		Where(deviceListLegacyPredicate(query)).ToSql()
	if err != nil {
		return squirrel.SelectBuilder{}, err
	}

	withVersion := false
	withSKU := deviceFilterUsesField(query.Filter, entity.DeviceSKU)

	withInventory := query.Filter != nil
	for _, order := range query.Order {
		withVersion = withVersion || order.Field == entity.DeviceAMTVersion
		withSKU = withSKU || order.Field == entity.DeviceSKU
		withInventory = withInventory || strings.HasPrefix(deviceListColumns[order.Field], "list_")
	}

	cte := "WITH list_inventory AS (" + source + ")"
	if withInventory {
		cte = repo.deviceInventoryCTE(source, withVersion, withSKU)
	}

	base := repo.Builder.Select().Prefix(cte, args...).From("list_inventory")

	if query.Filter != nil {
		predicate, err := deviceListFilter(query.Filter)
		if err != nil {
			return squirrel.SelectBuilder{}, err
		}

		base = base.Where(predicate)
	}

	return base, nil
}

func (repo *DeviceRepo) ListDevices(ctx context.Context, tenant string, query entity.DeviceListQuery) ([]entity.Device, int, error) {
	result := make([]entity.Device, 0)

	if query.Top < 0 || query.Skip < 0 {
		return nil, 0, fmt.Errorf("%w: negative pagination", errInvalidDeviceQuery)
	}

	base, err := repo.deviceListBase(tenant, query)
	if err != nil {
		return nil, 0, err
	}

	var count int

	if query.Count {
		statement, parameters, err := base.Columns("COUNT(*)").ToSql()
		if err != nil {
			return nil, 0, err
		}

		if err := repo.Pool.QueryRowContext(ctx, statement, parameters...).Scan(&count); err != nil {
			return nil, 0, fmt.Errorf("count matching devices: %w", err)
		}
	}

	if query.Top == 0 {
		return result, count, nil
	}

	order, err := repo.deviceListOrder(query.Order)
	if err != nil {
		return nil, 0, err
	}

	statement, parameters, err := base.Columns(
		"COALESCE(guid, '')", "COALESCE(hostname, '')", "COALESCE(tags, '')", "COALESCE(mpsinstance, '')",
		"COALESCE(connectionstatus, false)", "COALESCE(mpsusername, '')", "COALESCE(tenantid, '')",
		"COALESCE(friendlyname, '')", "COALESCE(dnssuffix, '')", "COALESCE(deviceinfo, '')",
		"COALESCE(username, '')", "COALESCE(password, '')", "COALESCE(usetls, false)", "COALESCE(allowselfsigned, false)",
		"COALESCE(certhash, '')",
	).OrderBy(order...).Limit(uint64(query.Top)).Offset(uint64(query.Skip)).ToSql()
	if err != nil {
		return nil, 0, err
	}

	rows, err := repo.Pool.QueryContext(ctx, statement, parameters...)
	if err != nil {
		return nil, 0, fmt.Errorf("list matching devices: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var device entity.Device
		if err := rows.Scan(&device.GUID, &device.Hostname, &device.Tags, &device.MPSInstance,
			&device.ConnectionStatus, &device.MPSUsername, &device.TenantID, &device.FriendlyName,
			&device.DNSSuffix, &device.DeviceInfo, &device.Username, &device.Password, &device.UseTLS,
			&device.AllowSelfSigned, &device.CertHash); err != nil {
			return nil, 0, err
		}

		result = append(result, device)
	}

	return result, count, rows.Err()
}

func deviceFilterUsesField(filter *entity.DeviceFilter, field string) bool {
	if filter == nil {
		return false
	}

	if filter.Field == field {
		return true
	}

	for _, child := range filter.Children {
		if deviceFilterUsesField(child, field) {
			return true
		}
	}

	return false
}

func (repo *DeviceRepo) deviceListOrder(order []entity.DeviceSort) ([]string, error) {
	binary := ` COLLATE "C"`
	if repo.IsEmbedded {
		binary = " COLLATE BINARY"
	}

	result := make([]string, 0, len(order)+1)
	hasGUID := false

	for _, item := range order {
		column, exists := deviceListColumns[item.Field]
		if !exists {
			return nil, fmt.Errorf("%w: unsupported sort field %q", errInvalidDeviceQuery, item.Field)
		}

		direction := " ASC"
		if item.Descending {
			direction = " DESC"
		}

		switch item.Field {
		case entity.DeviceAMTVersion:
			result = append(result, "list_version_key"+binary+direction)
		case entity.DeviceLMS, "connectionStatus":
			result = append(result, column+direction+map[bool]string{true: " NULLS LAST", false: " NULLS FIRST"}[item.Descending])
		case deviceListGUIDColumn:
			hasGUID = true

			result = append(result, column+binary+direction)
		default:
			result = append(result, repo.deviceLower("COALESCE("+column+", '')")+binary+direction)
		}
	}

	if !hasGUID {
		result = append(result, "guid"+binary+" ASC")
	}

	return result, nil
}
