package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/Masterminds/squirrel"

	"github.com/device-management-toolkit/console/internal/entity"
)

// deviceListDefaultTop is the page size when the caller asks for none.
const deviceListDefaultTop = 100

// List returns one page of the tenant's devices matching every filter in q,
// in q.OrderBy order, and the number of devices that match in total.
func (r *DeviceRepo) List(ctx context.Context, tenantID string, q entity.DeviceListQuery) ([]entity.Device, int, error) {
	where := squirrel.And{squirrel.Eq{"tenantid": tenantID}}

	switch q.State {
	case entity.DeviceStateActivated:
		where = append(where, squirrel.Expr(activatedWhere))
	case entity.DeviceStateDiscovered:
		where = append(where, squirrel.Expr(discoveredWhere, true))
	case entity.DeviceStateAll:
	}

	if len(q.Tags) > 0 {
		where = append(where, tagsWhere(q.Tags, q.MatchAllTags))
	}

	if q.Filter != nil {
		where = append(where, r.filterWhere(*q.Filter))
	}

	count, err := r.countWhere(ctx, where)
	if err != nil {
		return nil, 0, err
	}

	top := uint64(deviceListDefaultTop)
	if q.Top > 0 {
		top = uint64(q.Top)
	}

	skip := uint64(0)
	if q.Skip > 0 {
		skip = uint64(q.Skip)
	}

	sqlQuery, args, err := r.Builder.
		Select("guid", "hostname", "tags", "mpsinstance", "connectionstatus", "mpsusername", "tenantid",
			"friendlyname", "dnssuffix", "deviceinfo", "username", "password", "usetls", "allowselfsigned", "certhash").
		From("devices").
		Where(where).
		OrderBy(deviceOrderByClauses(q.OrderBy)...).
		Limit(top).
		Offset(skip).
		ToSql()
	if err != nil {
		return nil, 0, ErrDeviceDatabase.Wrap("List", "r.Builder: ", err)
	}

	rows, err := r.Pool.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, 0, ErrDeviceDatabase.Wrap("List", "r.Pool.Query", err)
	}
	defer rows.Close()

	devices := make([]entity.Device, 0)

	for rows.Next() {
		d := entity.Device{}

		err = rows.Scan(&d.GUID, &d.Hostname, &d.Tags, &d.MPSInstance, &d.ConnectionStatus, &d.MPSUsername, &d.TenantID,
			&d.FriendlyName, &d.DNSSuffix, &d.DeviceInfo, &d.Username, &d.Password, &d.UseTLS, &d.AllowSelfSigned, &d.CertHash)
		if err != nil {
			return nil, 0, ErrDeviceDatabase.Wrap("List", "rows.Scan: ", err)
		}

		devices = append(devices, d)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, ErrDeviceDatabase.Wrap("List", "rows.Err", err)
	}

	return devices, count, nil
}

func (r *DeviceRepo) countWhere(ctx context.Context, where squirrel.Sqlizer) (int, error) {
	sqlQuery, args, err := r.Builder.Select("COUNT(*)").From("devices").Where(where).ToSql()
	if err != nil {
		return 0, ErrDeviceDatabase.Wrap("List", "r.Builder: ", err)
	}

	var count int

	err = r.Pool.QueryRowContext(ctx, sqlQuery, args...).Scan(&count)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, ErrDeviceDatabase.Wrap("List", "r.Pool.QueryRow", err)
	}

	return count, nil
}

// tagsWhere matches devices carrying any (or, with all set, every) tag. Tags
// are stored comma-joined.
func tagsWhere(tags []string, all bool) squirrel.Sqlizer {
	conds := make([]squirrel.Sqlizer, 0, len(tags))
	for _, tag := range tags {
		conds = append(conds, squirrel.Expr(`(',' || tags || ',') LIKE ? ESCAPE '\'`, "%,"+escapeLike(tag)+",%"))
	}

	if all {
		return squirrel.And(conds)
	}

	return squirrel.Or(conds)
}

// filterWhere turns a parsed $filter into a WHERE condition. Field names come
// from fixed strings; only the operand text is a bound parameter.
func (r *DeviceRepo) filterWhere(f entity.DeviceFilter) squirrel.Sqlizer {
	switch f.Op {
	case entity.DeviceFilterOpAnd, entity.DeviceFilterOpOr:
		conds := make([]squirrel.Sqlizer, 0, len(f.Operands))
		for _, operand := range f.Operands {
			conds = append(conds, r.filterWhere(operand))
		}

		if f.Op == entity.DeviceFilterOpAnd {
			return squirrel.And(conds)
		}

		return squirrel.Or(conds)
	case entity.DeviceFilterOpTerm:
	}

	t := f.Term

	switch t.Field {
	case entity.FilterSKUType:
		return squirrel.Expr(r.skuTypeWhere(t.SKUType))
	case entity.FilterControlMode:
		return squirrel.Expr(controlModeWhere(t.ControlMode))
	case entity.FilterLMSInstalled:
		return squirrel.Expr(r.lmsInstalledWhere(t.LMSInstalled))
	case entity.FilterOSContains:
		os := "COALESCE(NULLIF(" + r.reported("osDistro") + ", ''), " + r.reported("osName") + ")"

		return squirrel.Expr("LOWER("+os+`) LIKE ? ESCAPE '\'`, "%"+escapeLike(t.Text)+"%")
	case entity.FilterAMTVersionPrefix:
		return squirrel.Expr("LOWER("+r.reported("fwVersion")+`) LIKE ? ESCAPE '\'`, escapeLike(t.Text)+"%")
	}

	return squirrel.Expr("1 = 0")
}

// reported reads a string field of the deviceinfo JSON, or NULL. SQLite reads
// the JSON (guarded, since json_extract fails on invalid JSON). PostgreSQL pulls
// the value out of the text with a regex, so it needs no jsonb cast, no
// valid-JSON check and no particular server version. field is a fixed name.
func (r *DeviceRepo) reported(field string) string {
	if r.IsEmbedded {
		return "(CASE WHEN json_valid(deviceinfo) THEN json_extract(deviceinfo, '$." + field + "') END)"
	}

	return `substring(deviceinfo from '"` + field + `":"([^"]*)"')`
}

// skuTypeWhere matches devices of one product family from the fwSku bits.
// Rows with no fwSku match no family.
func (r *DeviceRepo) skuTypeWhere(t entity.SKUType) string {
	sku := "CAST(" + r.reported("fwSku") + " AS INTEGER)"
	if !r.IsEmbedded {
		sku = "NULLIF(" + r.reported("fwSku") + ", '')::bigint"
	}

	switch t {
	case entity.SKUTypeISM:
		return "(" + sku + " & 16) <> 0"
	case entity.SKUTypeVPro:
		return "(" + sku + " & 24) = 8"
	case entity.SKUTypeNone:
		return "(" + sku + " & 24) = 0"
	}

	return "1 = 0"
}

// lmsInstalledWhere matches lmsInstalled true or false. A device that did not
// report it matches neither.
func (r *DeviceRepo) lmsInstalledWhere(installed bool) string {
	value := "false"
	if installed {
		value = "true"
	}

	if r.IsEmbedded {
		return "(CASE WHEN json_valid(deviceinfo) THEN json_type(deviceinfo, '$.lmsInstalled') END) = '" + value + "'"
	}

	return `substring(deviceinfo from '"lmsInstalled":(true|false)') = '` + value + "'"
}

// controlModeWhere matches devices in one control mode from currentmode, the
// column copied out of deviceinfo on every write.
func controlModeWhere(m entity.ControlMode) string {
	switch m {
	case entity.ControlModeACM:
		return "LOWER(currentmode) LIKE '%admin%'"
	case entity.ControlModeCCM:
		return "LOWER(currentmode) LIKE '%client%'"
	case entity.ControlModeNotActivated:
		return "(currentmode IS NULL OR TRIM(currentmode) = '' OR LOWER(TRIM(currentmode)) IN ('not activated', 'pre-provisioning state'))"
	}

	return "1 = 0"
}

// escapeLike makes s match literally inside a LIKE pattern that uses ESCAPE '\'.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
