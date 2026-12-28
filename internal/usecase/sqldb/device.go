package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Masterminds/squirrel"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	"github.com/device-management-toolkit/console/pkg/consoleerrors"
	"github.com/device-management-toolkit/console/pkg/db"
	"github.com/device-management-toolkit/console/pkg/logger"
)

// DeviceRepo -.
type DeviceRepo struct {
	*db.SQL
	log logger.Interface
}

const (
	deviceInfoField     = "deviceinfo"
	connectionTypeField = "connectiontype"
)

var (
	ErrDeviceDatabase  = repoerrors.DatabaseError{Console: consoleerrors.CreateConsoleError("DeviceRepo")}
	ErrDeviceNotUnique = repoerrors.NotUniqueError{Console: consoleerrors.CreateConsoleError("DeviceRepo")}
	errDuplicateDevice = errors.New("duplicate device found for guid and tenant")
)

const (
	// activatedWhere is retained as the internal/API predicate name for managed
	// devices: everything the user has not left in Discovered, including legacy
	// rows with no discovery information. Activation state does not matter; a
	// device found by discovery stays Discovered until it is moved to Managed.
	activatedWhere = "(discovered IS NOT TRUE)"
	// discoveredWhere matches devices found by discovery and not yet moved to Managed,
	// whatever their AMT activation state.
	discoveredWhere = "(discovered = ?)"
	// liveWhere hides soft-deleted rows from every read and from Update. Only
	// Restore, which matches deletedWhere, reaches a flagged row.
	liveWhere    = "isdeleted IS NOT TRUE"
	deletedWhere = "isdeleted IS TRUE"
)

// New -.
func NewDeviceRepo(database *db.SQL, log logger.Interface) *DeviceRepo {
	return &DeviceRepo{database, log}
}

// GetCount -.
func (r *DeviceRepo) GetCount(_ context.Context, tenantID string) (int, error) {
	sqlQuery, _, err := r.Builder.
		Select("COUNT(*) OVER() AS total_count").
		From("devices").
		Where("tenantid = ?", tenantID).
		Where(liveWhere).
		ToSql()
	if err != nil {
		return 0, ErrDeviceDatabase.Wrap("GetCount", "r.Builder: ", err)
	}

	var count int

	err = r.Pool.QueryRowContext(context.Background(), sqlQuery, tenantID).Scan(&count)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}

		return 0, ErrDeviceDatabase.Wrap("GetCount", "r.Pool.QueryRow", err)
	}

	return count, nil
}

// Get -.
func (r *DeviceRepo) Get(_ context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error) {
	const defaultTop = 100

	if top == 0 {
		top = defaultTop
	}

	limitedTop := uint64(defaultTop)
	if top > 0 {
		limitedTop = uint64(top)
	}

	limitedSkip := uint64(0)
	if skip > 0 {
		limitedSkip = uint64(skip)
	}

	sqlQuery, _, err := r.Builder.
		Select("guid",
			"hostname",
			"tags",
			"mpsinstance",
			"connectionstatus",
			"mpsusername",
			"tenantid",
			"friendlyname",
			"dnssuffix",
			"deviceinfo",
			"username",
			"password",
			"usetls",
			"allowselfsigned",
			"certhash",
			"id",
			"createddate",
			"lastupdated",
			"producttype",
			"connectiontype", "isdeleted", "deleteddate").
		From("devices").
		Where("tenantid = ?", tenantID).
		Where(liveWhere).
		OrderBy(deviceOrderByClauses(orderBy)...).
		Limit(limitedTop).
		Offset(limitedSkip).
		ToSql()
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "r.Builder: ", err)
	}

	rows, err := r.Pool.QueryContext(context.Background(), sqlQuery, tenantID)
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "r.Pool.Query", err)
	}

	if rows.Err() != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "rows.Err", rows.Err())
	}

	defer rows.Close()

	devices := make([]entity.Device, 0)

	for rows.Next() {
		d := entity.Device{}

		err = rows.Scan(&d.GUID, &d.Hostname, &d.Tags, &d.MPSInstance, &d.ConnectionStatus, &d.MPSUsername, &d.TenantID, &d.FriendlyName, &d.DNSSuffix, &d.DeviceInfo, &d.Username, &d.Password, &d.UseTLS, &d.AllowSelfSigned, &d.CertHash, &d.ID, &d.CreatedDate, &d.LastUpdated, &d.ProductType, &d.ConnectionType, &d.IsDeleted, &d.DeletedDate)
		if err != nil {
			return nil, ErrDeviceDatabase.Wrap("Get", "rows.Scan: ", err)
		}

		devices = append(devices, d)
	}

	return devices, nil
}

// deviceOrderByClauses turns a device sort order into ORDER BY terms. The
// column comes from entity.DeviceOrderBy.Column, an allowlist, so request text
// never reaches the query. Host names sort case-insensitively, and guid breaks
// ties so paging stays stable. LOWER folds only ASCII letters on SQLite (as
// $toLower does on MongoDB); PostgreSQL folds by its locale, so names with
// other letters may order differently between backends.
func deviceOrderByClauses(orderBy entity.DeviceOrderBy) []string {
	expr := orderBy.Column()
	if expr == string(entity.DeviceSortHostname) {
		expr = "LOWER(" + expr + ")"
	}

	if orderBy.Descending {
		expr += " DESC"
	}

	if orderBy.TieBreak() {
		return []string{expr, string(entity.DeviceSortGUID)}
	}

	return []string{expr}
}

// GetActivated returns managed devices: anything not left in Discovered.
func (r *DeviceRepo) GetActivated(_ context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error) {
	return r.getFiltered("GetActivated", activatedWhere, nil, top, skip, orderBy, tenantID)
}

// GetDiscovered returns devices found by discovery that have not been moved to Managed.
func (r *DeviceRepo) GetDiscovered(_ context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error) {
	return r.getFiltered("GetDiscovered", discoveredWhere, []any{true}, top, skip, orderBy, tenantID)
}

// GetDeviceStateCounts returns the number of activated and discovered devices for a tenant.
func (r *DeviceRepo) GetDeviceStateCounts(_ context.Context, tenantID string) (activated, discovered int, err error) {
	activated, err = r.countFiltered("GetDeviceStateCounts", activatedWhere, nil, tenantID)
	if err != nil {
		return 0, 0, err
	}

	discovered, err = r.countFiltered("GetDeviceStateCounts", discoveredWhere, []any{true}, tenantID)
	if err != nil {
		return 0, 0, err
	}

	return activated, discovered, nil
}

// getFiltered runs a paginated, ordered device query constrained by an extra WHERE clause.
func (r *DeviceRepo) getFiltered(op, whereClause string, whereArgs []any, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error) {
	const defaultTop = 100

	limitedTop := uint64(defaultTop)
	if top > 0 {
		limitedTop = uint64(top)
	}

	limitedSkip := uint64(0)
	if skip > 0 {
		limitedSkip = uint64(skip)
	}

	sqlQuery, args, err := r.Builder.
		Select(
			"guid",
			"hostname",
			"tags",
			"mpsinstance",
			"connectionstatus",
			"mpsusername",
			"tenantid",
			"friendlyname",
			"dnssuffix",
			"deviceinfo",
			"username",
			"password",
			"usetls",
			"allowselfsigned",
			"certhash",
			"id", "createddate", "lastupdated", "producttype", "connectiontype", "isdeleted", "deleteddate",
		).
		From("devices").
		Where("tenantid = ?", tenantID).
		Where(liveWhere).
		Where(whereClause, whereArgs...).
		OrderBy(deviceOrderByClauses(orderBy)...).
		Limit(limitedTop).
		Offset(limitedSkip).
		ToSql()
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap(op, "r.Builder: ", err)
	}

	rows, err := r.Pool.QueryContext(context.Background(), sqlQuery, args...)
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap(op, "r.Pool.Query", err)
	}
	defer rows.Close()

	devices := make([]entity.Device, 0)

	for rows.Next() {
		d := entity.Device{}

		err = rows.Scan(&d.GUID, &d.Hostname, &d.Tags, &d.MPSInstance, &d.ConnectionStatus, &d.MPSUsername, &d.TenantID, &d.FriendlyName, &d.DNSSuffix, &d.DeviceInfo, &d.Username, &d.Password, &d.UseTLS, &d.AllowSelfSigned, &d.CertHash, &d.ID, &d.CreatedDate, &d.LastUpdated, &d.ProductType, &d.ConnectionType, &d.IsDeleted, &d.DeletedDate)
		if err != nil {
			return nil, ErrDeviceDatabase.Wrap(op, "rows.Scan: ", err)
		}

		devices = append(devices, d)
	}

	if err := rows.Err(); err != nil {
		return nil, ErrDeviceDatabase.Wrap(op, "rows.Err", err)
	}

	return devices, nil
}

// countFiltered counts devices constrained by an extra WHERE clause.
func (r *DeviceRepo) countFiltered(op, whereClause string, whereArgs []any, tenantID string) (int, error) {
	sqlQuery, args, err := r.Builder.
		Select("COUNT(*)").
		From("devices").
		Where("tenantid = ?", tenantID).
		Where(liveWhere).
		Where(whereClause, whereArgs...).
		ToSql()
	if err != nil {
		return 0, ErrDeviceDatabase.Wrap(op, "r.Builder: ", err)
	}

	var count int

	err = r.Pool.QueryRowContext(context.Background(), sqlQuery, args...).Scan(&count)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}

		return 0, ErrDeviceDatabase.Wrap(op, "r.Pool.QueryRow", err)
	}

	return count, nil
}

// GetByID -.
func (r *DeviceRepo) GetByID(_ context.Context, guid, tenantID string) (*entity.Device, error) {
	sqlQuery, _, err := r.Builder.
		Select(
			"guid",
			"hostname",
			"tags",
			"mpsinstance",
			"connectionstatus",
			"mpsusername",
			"tenantid",
			"friendlyname",
			"dnssuffix",
			"deviceinfo",
			"username",
			"password",
			"mpspassword",
			"mebxpassword",
			"usetls",
			"allowselfsigned",
			"certhash",
			"id",
			"createddate",
			"lastupdated",
			"producttype",
			"connectiontype",
			"isdeleted",
			"deleteddate",
		).
		From("devices").
		Where("guid = ? and tenantid = ?").
		Where(liveWhere).
		ToSql()
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "r.Builder: ", err)
	}

	rows, err := r.Pool.QueryContext(context.Background(), sqlQuery, guid, tenantID)
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "r.Pool.Query", err)
	}

	defer rows.Close()

	if rows.Err() != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "rows.Err", rows.Err())
	}

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, ErrDeviceDatabase.Wrap("Get", "rows.Err", err)
		}

		return nil, nil
	}

	d := &entity.Device{}

	err = rows.Scan(&d.GUID, &d.Hostname, &d.Tags, &d.MPSInstance, &d.ConnectionStatus, &d.MPSUsername, &d.TenantID, &d.FriendlyName, &d.DNSSuffix, &d.DeviceInfo, &d.Username, &d.Password, &d.MPSPassword, &d.MEBXPassword, &d.UseTLS, &d.AllowSelfSigned, &d.CertHash, &d.ID, &d.CreatedDate, &d.LastUpdated, &d.ProductType, &d.ConnectionType, &d.IsDeleted, &d.DeletedDate)
	if err != nil {
		return d, ErrDeviceDatabase.Wrap("Get", "rows.Scan: ", err)
	}

	if rows.Next() {
		return nil, ErrDeviceNotUnique.Wrap(errDuplicateDevice.Error())
	}

	if err := rows.Err(); err != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "rows.Err", err)
	}

	return d, nil
}

func (r *DeviceRepo) GetByGUID(ctx context.Context, guid string) (*entity.Device, error) {
	sqlQuery, _, err := r.Builder.
		Select(
			"guid",
			"hostname",
			"tags",
			"mpsinstance",
			"connectionstatus",
			"mpsusername",
			"tenantid",
			"friendlyname",
			"dnssuffix",
			"deviceinfo",
			"username",
			"password",
			"mpspassword",
			"mebxpassword",
			"usetls",
			"allowselfsigned",
			"certhash",
			"id",
			"createddate",
			"lastupdated",
			"producttype",
			"connectiontype",
			"isdeleted",
			"deleteddate",
		).
		From("devices").
		Where("guid = ?").
		Where(liveWhere).
		ToSql()
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("GetByGUID", "r.Builder: ", err)
	}

	rows, err := r.Pool.QueryContext(ctx, sqlQuery, guid)
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("GetByGUID", "r.Pool.Query", err)
	}

	defer rows.Close()

	if rows.Err() != nil {
		return nil, ErrDeviceDatabase.Wrap("GetByGUID", "rows.Err", rows.Err())
	}

	if rows.Next() {
		d := &entity.Device{}

		err = rows.Scan(&d.GUID, &d.Hostname, &d.Tags, &d.MPSInstance, &d.ConnectionStatus, &d.MPSUsername, &d.TenantID, &d.FriendlyName, &d.DNSSuffix, &d.DeviceInfo, &d.Username, &d.Password, &d.MPSPassword, &d.MEBXPassword, &d.UseTLS, &d.AllowSelfSigned, &d.CertHash, &d.ID, &d.CreatedDate, &d.LastUpdated, &d.ProductType, &d.ConnectionType, &d.IsDeleted, &d.DeletedDate)
		if err != nil {
			return d, ErrDeviceDatabase.Wrap("GetByGUID", "rows.Scan: ", err)
		}

		return d, nil
	}

	if err := rows.Err(); err != nil {
		return nil, ErrDeviceDatabase.Wrap("GetByGUID", "rows.Err", err)
	}

	return nil, nil
}

func (r *DeviceRepo) GetDistinctTags(_ context.Context, tenantID string) ([]string, error) {
	sqlQuery, _, err := r.Builder.
		Select("DISTINCT tags as tag").
		From("devices").
		Where("tenantid = ?", tenantID).
		Where(liveWhere).
		ToSql()
	if err != nil {
		return []string{}, ErrDeviceDatabase.Wrap("GetDistinctTags", "r.Builder: ", err)
	}

	rows, err := r.Pool.QueryContext(context.Background(), sqlQuery, tenantID)
	if err != nil {
		return []string{}, ErrDeviceDatabase.Wrap("GetDistinctTags", "r.Pool.Query", err)
	}

	defer rows.Close()

	if rows.Err() != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "rows.Err", rows.Err())
	}

	tags := make([]string, 0)

	for rows.Next() {
		var tag string

		err = rows.Scan(&tag)
		if err != nil {
			return []string{tag}, ErrDeviceDatabase.Wrap("GetDistinctTags", "rows.Scan: ", err)
		}

		tags = append(tags, tag)
	}

	if len(tags) == 0 {
		return []string{}, nil
	}

	return tags, nil
}

func (r *DeviceRepo) GetByTags(_ context.Context, tags []string, method string, limit, offset int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error) {
	builder := r.Builder.
		Select("guid",
			"hostname",
			"tags",
			"mpsinstance",
			"connectionstatus",
			"mpsusername",
			"tenantid",
			"friendlyname",
			"dnssuffix",
			"deviceinfo",
			"id",
			"createddate",
			"lastupdated",
			"producttype",
			"connectiontype", "isdeleted", "deleteddate").
		From("devices").
		Where(liveWhere)

	if method == "AND" {
		// All tags must be present (simulating an 'AND' operation)
		for _, tag := range tags {
			builder = builder.Where("(',' || tags || ',') LIKE ? AND tenantId = ?", "%,"+tag+",%", tenantID)
		}
	} else {
		var params []interface{}
		// Any tag is present (simulating an 'OR' operation)
		var conditions []string
		for _, tag := range tags {
			conditions = append(conditions, "(',' || tags || ',') LIKE ?")
			params = append(params, "%,"+tag+",%")
		}

		tagsCondition := strings.Join(conditions, " OR ")

		builder = builder.Where("("+tagsCondition+") AND tenantId = ?", append(params, tenantID)...)
	}

	limitedLimit := uint64(0)
	if limit > 0 {
		limitedLimit = uint64(limit)
	}

	limitedOffset := uint64(0)
	if offset > 0 {
		limitedOffset = uint64(offset)
	}

	sqlQuery, args, err := builder.OrderBy(deviceOrderByClauses(orderBy)...).
		Limit(limitedLimit).
		Offset(limitedOffset).
		ToSql()
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("GetByTags", "r.Builder: ", err)
	}

	rows, err := r.Pool.QueryContext(context.Background(), sqlQuery, args...)
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("GetByTags", "r.Pool.QueryContext", err)
	}
	defer rows.Close()

	if rows.Err() != nil {
		return nil, ErrDeviceDatabase.Wrap("GetByTags", "rows.Err", rows.Err())
	}

	devices := make([]entity.Device, 0)

	for rows.Next() {
		var d entity.Device
		if err := rows.Scan(&d.GUID, &d.Hostname, &d.Tags, &d.MPSInstance, &d.ConnectionStatus, &d.MPSUsername, &d.TenantID, &d.FriendlyName, &d.DNSSuffix, &d.DeviceInfo, &d.ID, &d.CreatedDate, &d.LastUpdated, &d.ProductType, &d.ConnectionType, &d.IsDeleted, &d.DeletedDate); err != nil {
			return nil, ErrDeviceDatabase.Wrap("GetByTags", "rows.Scan", err)
		}

		devices = append(devices, d)
	}

	return devices, nil
}

// Delete -.
func (r *DeviceRepo) Delete(_ context.Context, guid, tenantID string) (bool, error) {
	sqlQuery, _, err := r.Builder.
		Delete("devices").
		Where("guid = ? AND tenantid = ?", guid, tenantID).
		ToSql()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("Delete", "r.Builder", err)
	}

	res, err := r.Pool.ExecContext(context.Background(), sqlQuery, guid, tenantID)
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("Delete", "r.Pool.Exec", err)
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("Delete", "res.RowsAffected", err)
	}

	return rowsAffected > 0, nil
}

// recordUpdate sets every client-editable column of d. id, createddate, and
// the soft-delete pair are left to the callers.
func (r *DeviceRepo) recordUpdate(d *entity.Device) squirrel.UpdateBuilder {
	return r.Builder.
		Update("devices").
		Set("guid", d.GUID).
		Set("hostname", d.Hostname).
		Set("tags", d.Tags).
		Set("mpsusername", d.MPSUsername).
		Set("tenantid", d.TenantID).
		Set("friendlyname", d.FriendlyName).
		Set("dnssuffix", d.DNSSuffix).
		Set("deviceinfo", d.DeviceInfo).
		Set("username", d.Username).
		Set("password", d.Password).
		Set("mpspassword", d.MPSPassword).
		Set("mebxpassword", d.MEBXPassword).
		Set("useTLS", d.UseTLS).
		Set("allowSelfSigned", d.AllowSelfSigned).
		Set("certhash", d.CertHash).
		Set("currentmode", d.CurrentMode).
		Set("discovered", d.Discovered).
		Set("producttype", d.ProductType).
		Set("connectiontype", d.ConnectionType).
		// Refreshed on every record edit; the use case stamps d.LastUpdated first.
		Set("lastupdated", d.LastUpdated).
		Where("guid = ? AND tenantid = ?", d.GUID, d.TenantID)
}

func (r *DeviceRepo) Update(ctx context.Context, d *entity.Device) (bool, error) {
	return r.UpdateFields(ctx, d, nil)
}

func (r *DeviceRepo) UpdateFields(ctx context.Context, d *entity.Device, fields map[string]bool) (bool, error) {
	builder := r.recordUpdate(d)
	if fields != nil {
		builder = r.partialUpdate(d, fields)
	} else {
		builder = builder.
			Set("mpsinstance", d.MPSInstance).
			Set("connectionstatus", d.ConnectionStatus)
	}

	sqlQuery, args, err := builder.
		Where(liveWhere).
		ToSql()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("Update", "r.Builder", err)
	}

	res, err := r.Pool.ExecContext(ctx, sqlQuery, args...)
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("Update", "r.Pool.Exec", err)
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("Delete", "res.RowsAffected", err)
	}

	return rowsAffected > 0, nil
}

func (r *DeviceRepo) partialUpdate(d *entity.Device, fields map[string]bool) squirrel.UpdateBuilder {
	builder := r.Builder.
		Update("devices").
		Set("lastupdated", d.LastUpdated).
		Where("guid = ? AND tenantid = ?", d.GUID, d.TenantID)

	for field, value := range deviceUpdateValues(d) {
		if fields[field] && field != deviceInfoField && field != connectionTypeField {
			builder = builder.Set(field, value)
		}
	}

	if fields["mpsusername"] || fields[connectionTypeField] {
		builder = builder.Set(connectionTypeField, d.ConnectionType)
	}

	if updatesDeviceInfo(fields) {
		builder = builder.
			Set(deviceInfoField, d.DeviceInfo).
			Set("currentmode", d.CurrentMode).
			Set("discovered", d.Discovered)
	}

	return builder
}

func deviceUpdateValues(d *entity.Device) map[string]any {
	return map[string]any{
		"mpsinstance":      d.MPSInstance,
		"connectionstatus": d.ConnectionStatus,
		"hostname":         d.Hostname,
		"mpsusername":      d.MPSUsername,
		"tags":             d.Tags,
		"friendlyname":     d.FriendlyName,
		"dnssuffix":        d.DNSSuffix,
		"username":         d.Username,
		"password":         d.Password,
		"mpspassword":      d.MPSPassword,
		"mebxpassword":     d.MEBXPassword,
		"usetls":           d.UseTLS,
		"allowselfsigned":  d.AllowSelfSigned,
		"certhash":         d.CertHash,
		"producttype":      d.ProductType,
		"connectiontype":   d.ConnectionType,
		"deviceinfo":       d.DeviceInfo,
	}
}

func updatesDeviceInfo(fields map[string]bool) bool {
	for field := range fields {
		if field == deviceInfoField || strings.HasPrefix(field, deviceInfoField+".") || field == "password" {
			return true
		}
	}

	return false
}

// UpdateConnectionStatus updates only the connection status and timestamps.
// It must not touch lastupdated (that tracks record edits, not connection churn).
func (r *DeviceRepo) UpdateConnectionStatus(_ context.Context, guid string, status bool) error {
	now := time.Now().Format("2006-01-02 15:04:05")

	builder := r.Builder.
		Update("devices").
		Set("connectionstatus", status).
		Where("guid = ?", guid)

	if status {
		builder = builder.Set("lastconnected", now)
	} else {
		builder = builder.Set("lastdisconnected", now)
	}

	sqlQuery, args, err := builder.ToSql()
	if err != nil {
		return ErrDeviceDatabase.Wrap("UpdateConnectionStatus", "r.Builder", err)
	}

	_, err = r.Pool.ExecContext(context.Background(), sqlQuery, args...)
	if err != nil {
		return ErrDeviceDatabase.Wrap("UpdateConnectionStatus", "r.Pool.Exec", err)
	}

	return nil
}

// SetConnectionInstance records this Console instance and connected status for a device.
func (r *DeviceRepo) SetConnectionInstance(ctx context.Context, guid, instanceName string) error {
	now := time.Now().Format("2006-01-02 15:04:05")
	builder := r.Builder.
		Update("devices").
		Set("mpsinstance", instanceName).
		Set("connectionstatus", true).
		Set("lastconnected", now).
		Where("guid = ?", guid)

	sqlQuery, args, err := builder.ToSql()
	if err != nil {
		return ErrDeviceDatabase.Wrap("SetConnectionInstance", "r.Builder", err)
	}

	result, err := r.Pool.ExecContext(ctx, sqlQuery, args...)
	if err != nil {
		return ErrDeviceDatabase.Wrap("SetConnectionInstance", "r.Pool.Exec", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return ErrDeviceDatabase.Wrap("SetConnectionInstance", "result.RowsAffected", err)
	}

	if rowsAffected == 0 {
		return ErrDeviceDatabase.Wrap("SetConnectionInstance", "device not found", sql.ErrNoRows)
	}

	return nil
}

// ClearConnectionInstance clears a device only when it is still owned by instanceName.
func (r *DeviceRepo) ClearConnectionInstance(ctx context.Context, guid, instanceName string) error {
	now := time.Now().Format("2006-01-02 15:04:05")
	builder := r.Builder.
		Update("devices").
		Set("mpsinstance", "").
		Set("connectionstatus", false).
		Set("lastdisconnected", now).
		Where("guid = ?", guid).
		Where("mpsinstance = ?", instanceName)

	sqlQuery, args, err := builder.ToSql()
	if err != nil {
		return ErrDeviceDatabase.Wrap("ClearConnectionInstance", "r.Builder", err)
	}

	_, err = r.Pool.ExecContext(ctx, sqlQuery, args...)
	if err != nil {
		return ErrDeviceDatabase.Wrap("ClearConnectionInstance", "r.Pool.Exec", err)
	}

	return nil
}

// ClearInstanceStatus clears all devices owned by a shutdown Console instance.
func (r *DeviceRepo) ClearInstanceStatus(ctx context.Context, instanceName string) error {
	now := time.Now().Format("2006-01-02 15:04:05")
	builder := r.Builder.
		Update("devices").
		Set("mpsinstance", "").
		Set("connectionstatus", false).
		Set("lastdisconnected", now).
		Where("mpsinstance = ?", instanceName)

	sqlQuery, args, err := builder.ToSql()
	if err != nil {
		return ErrDeviceDatabase.Wrap("ClearInstanceStatus", "r.Builder", err)
	}

	_, err = r.Pool.ExecContext(ctx, sqlQuery, args...)
	if err != nil {
		return ErrDeviceDatabase.Wrap("ClearInstanceStatus", "r.Pool.Exec", err)
	}

	return nil
}

// UpdateLastSeen updates the lastseen timestamp. Fires on every CIRA heartbeat,
// so it touches only lastseen — never lastupdated (would amplify writes at scale).
func (r *DeviceRepo) UpdateLastSeen(_ context.Context, guid string) error {
	now := time.Now().Format("2006-01-02 15:04:05")

	sqlQuery, args, err := r.Builder.
		Update("devices").
		Set("lastseen", now).
		Where("guid = ?", guid).
		ToSql()
	if err != nil {
		return ErrDeviceDatabase.Wrap("UpdateLastSeen", "r.Builder", err)
	}

	_, err = r.Pool.ExecContext(context.Background(), sqlQuery, args...)
	if err != nil {
		return ErrDeviceDatabase.Wrap("UpdateLastSeen", "r.Pool.Exec", err)
	}

	return nil
}

// Insert -.
func (r *DeviceRepo) Insert(_ context.Context, d *entity.Device) (string, error) {
	insertBuilder := r.Builder.
		Insert("devices").
		Columns("guid", "hostname", "tags", "mpsinstance", "connectionstatus", "mpsusername", "tenantid", "friendlyname", "dnssuffix", "deviceinfo", "username", "password", "mpspassword", "mebxpassword", "usetls", "allowselfsigned", "certhash", "currentmode", "discovered", "id", "createddate", "lastupdated", "producttype", "connectiontype", "isdeleted", "deleteddate").
		Values(d.GUID, d.Hostname, d.Tags, d.MPSInstance, d.ConnectionStatus, d.MPSUsername, d.TenantID, d.FriendlyName, d.DNSSuffix, d.DeviceInfo, d.Username, d.Password, d.MPSPassword, d.MEBXPassword, d.UseTLS, d.AllowSelfSigned, d.CertHash, d.CurrentMode, d.Discovered, d.ID, d.CreatedDate, d.LastUpdated, d.ProductType, d.ConnectionType, d.IsDeleted, d.DeletedDate)

	if !r.IsEmbedded {
		insertBuilder = insertBuilder.Suffix("RETURNING xmin::text")
	}

	sqlQuery, args, err := insertBuilder.ToSql()
	if err != nil {
		return "", ErrDeviceDatabase.Wrap("Insert", "r.Builder", err)
	}

	version := ""

	if r.IsEmbedded {
		_, err = r.Pool.ExecContext(context.Background(), sqlQuery, args...)
	} else {
		err = r.Pool.QueryRowContext(context.Background(), sqlQuery, args...).Scan(&version)
	}

	if err != nil {
		if db.CheckNotUnique(err) {
			return "", ErrDeviceNotUnique
		}

		return "", ErrDeviceDatabase.Wrap("Insert", "r.Pool.QueryRow", err)
	}

	return version, nil
}

func (r *DeviceRepo) GetByColumn(_ context.Context, columnName, queryValue, tenantID string) ([]entity.Device, error) {
	sqlQuery, _, err := r.Builder.
		Select(
			"guid",
			"hostname",
			"tags",
			"mpsinstance",
			"connectionstatus",
			"mpsusername",
			"tenantid",
			"friendlyname",
			"dnssuffix",
			"deviceinfo",
			"username",
			"password",
			"usetls",
			"allowselfsigned",
			"certhash",
			"id",
			"createddate",
			"lastupdated",
			"producttype",
			"connectiontype",
			"isdeleted",
			"deleteddate",
		).
		From("devices").
		Where(columnName+" = ? AND tenantid = ?", queryValue, tenantID).
		Where(liveWhere).
		ToSql()
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "r.Builder: ", err)
	}

	rows, err := r.Pool.QueryContext(context.Background(), sqlQuery, queryValue, tenantID)
	if err != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "r.Pool.Query", err)
	}

	if rows.Err() != nil {
		return nil, ErrDeviceDatabase.Wrap("Get", "rows.Err", rows.Err())
	}

	defer rows.Close()

	devices := make([]entity.Device, 0)

	for rows.Next() {
		d := entity.Device{}

		err = rows.Scan(&d.GUID, &d.Hostname, &d.Tags, &d.MPSInstance, &d.ConnectionStatus, &d.MPSUsername, &d.TenantID, &d.FriendlyName, &d.DNSSuffix, &d.DeviceInfo, &d.Username, &d.Password, &d.UseTLS, &d.AllowSelfSigned, &d.CertHash, &d.ID, &d.CreatedDate, &d.LastUpdated, &d.ProductType, &d.ConnectionType, &d.IsDeleted, &d.DeletedDate)
		if err != nil {
			return nil, ErrDeviceDatabase.Wrap("Get", "rows.Scan: ", err)
		}

		devices = append(devices, d)
	}

	return devices, nil
}

// Restore revives the soft-deleted device with d's GUID and tenant, writing
// d over it in one statement so a concurrent delete or restore cannot be
// undone. The record keeps its id and createddate; d's values are used only
// when it has none. Returns false when no deleted device matches.
func (r *DeviceRepo) Restore(_ context.Context, d *entity.Device) (bool, error) {
	sqlQuery, args, err := r.recordUpdate(d).
		Set("mpsinstance", d.MPSInstance).
		Set("connectionstatus", d.ConnectionStatus).
		Set("isdeleted", false).
		Set("deleteddate", "").
		// What RPS stored for the device belongs to the activation the delete ended.
		Set("pendingpassword", nil).
		Set("pendingmebxpassword", nil).
		Set("tlsissuedcert", nil).
		Set("id", squirrel.Expr("CASE WHEN id = '' THEN ? ELSE id END", d.ID)).
		Set("createddate", squirrel.Expr("CASE WHEN createddate = '' THEN ? ELSE createddate END", d.CreatedDate)).
		Where(deletedWhere).
		ToSql()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("Restore", "r.Builder", err)
	}

	res, err := r.Pool.ExecContext(context.Background(), sqlQuery, args...)
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("Restore", "r.Pool.Exec", err)
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("Restore", "res.RowsAffected", err)
	}

	return rowsAffected > 0, nil
}

// SoftDelete flags a live device as deleted, stamps deleteddate and clears its
// passwords. The row stays in place so Restore can revive it; every read hides
// it. Returns false when no live device matches.
func (r *DeviceRepo) SoftDelete(_ context.Context, guid, tenantID string) (bool, error) {
	sqlQuery, args, err := r.Builder.
		Update("devices").
		Set("isdeleted", true).
		Set("deleteddate", entity.Timestamp(time.Now())).
		// A deleted record needs no credentials; Restore writes new ones.
		Set("password", "").
		Set("mpspassword", nil).
		Set("mebxpassword", nil).
		Set("pendingpassword", nil).
		Set("pendingmebxpassword", nil).
		Set("tlsissuedcert", nil).
		Where("guid = ? AND tenantid = ?", guid, tenantID).
		Where(liveWhere).
		ToSql()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("SoftDelete", "r.Builder", err)
	}

	res, err := r.Pool.ExecContext(context.Background(), sqlQuery, args...)
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("SoftDelete", "r.Pool.Exec", err)
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("SoftDelete", "res.RowsAffected", err)
	}

	return rowsAffected > 0, nil
}

// ChangeGUID moves a live device record from oldGUID to newGUID in one
// statement, with deviceInfo and lastUpdated and no other column. It returns
// false when no live record matches oldGUID and readDeviceInfo, so one edited
// or deleted since the caller read it, and ErrDeviceNotUnique when another
// record already uses newGUID.
func (r *DeviceRepo) ChangeGUID(_ context.Context, oldGUID, newGUID, tenantID, readDeviceInfo, deviceInfo, lastUpdated string) (bool, error) {
	sqlQuery, args, err := r.Builder.
		Update("devices").
		Set("guid", newGUID).
		Set("deviceinfo", deviceInfo).
		Set("lastupdated", lastUpdated).
		Where("guid = ? AND tenantid = ? AND deviceinfo = ?", oldGUID, tenantID, readDeviceInfo).
		Where(liveWhere).
		ToSql()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("ChangeGUID", "r.Builder", err)
	}

	res, err := r.Pool.ExecContext(context.Background(), sqlQuery, args...)
	if err != nil {
		if db.CheckNotUnique(err) {
			return false, ErrDeviceNotUnique
		}

		return false, ErrDeviceDatabase.Wrap("ChangeGUID", "r.Pool.Exec", err)
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return false, ErrDeviceDatabase.Wrap("ChangeGUID", "res.RowsAffected", err)
	}

	return rowsAffected > 0, nil
}
