package mongo

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/usecase/devices"
)

type DeviceRepo struct {
	col *mongo.Collection
}

type deviceUpdateFields struct {
	LastUpdated      string  `bson:"lastupdated"`
	ProductType      string  `bson:"producttype"`
	ConnectionType   string  `bson:"connectiontype"`
	GUID             string  `bson:"guid"`
	Hostname         string  `bson:"hostname"`
	Tags             string  `bson:"tags"`
	MPSInstance      *string `bson:"mpsinstance,omitempty"`
	ConnectionStatus *bool   `bson:"connectionstatus,omitempty"`
	MPSUsername      string  `bson:"mpsusername"`
	TenantID         string  `bson:"tenantid"`
	FriendlyName     string  `bson:"friendlyname"`
	DNSSuffix        string  `bson:"dnssuffix"`
	DeviceInfo       string  `bson:"deviceinfo"`
	Username         string  `bson:"username"`
	Password         string  `bson:"password"`
	MPSPassword      *string `bson:"mpspassword"`
	MEBXPassword     *string `bson:"mebxpassword"`
	UseTLS           bool    `bson:"usetls"`
	AllowSelfSigned  bool    `bson:"allowselfsigned"`
	CertHash         *string `bson:"certhash"`
	CurrentMode      string  `bson:"currentmode"`
	Discovered       *bool   `bson:"discovered"`
}

type deviceUpdateDocument struct {
	Set any `bson:"$set"`
}

// deviceRestoreFields is a record update that also clears the soft-delete
// pair: the zero values of IsDeleted and DeletedDate are what gets written.
type deviceRestoreFields struct {
	Record deviceUpdateFields `bson:",inline"`

	IsDeleted   bool   `bson:"isdeleted"`
	DeletedDate string `bson:"deleteddate"`
}

const maxGUIDMatches = 2

const deviceConnectionStatus = "connectionstatus"

var _ devices.Repository = (*DeviceRepo)(nil)

func NewDeviceRepo(db *mongo.Database) *DeviceRepo {
	return &DeviceRepo{col: db.Collection(CollectionDevices)}
}

func (r *DeviceRepo) GetCount(ctx context.Context, tenantID string) (int, error) {
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return 0, nil
	}

	n, err := r.col.CountDocuments(ctx, liveFilter(bson.M{fieldTenantID: tenantID}))
	if err != nil {
		return 0, errDeviceDatabase.Wrap("GetCount", "CountDocuments", err)
	}

	return int(n), nil
}

func (r *DeviceRepo) Get(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error) {
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return []entity.Device{}, nil
	}

	limit := int64(DefaultTop)
	if top > 0 {
		limit = int64(top)
	}

	offset := int64(0)
	if skip > 0 {
		offset = int64(skip)
	}

	return r.findSorted(ctx, "Get", liveFilter(bson.M{fieldTenantID: tenantID}), orderBy, limit, offset)
}

func (r *DeviceRepo) GetByID(ctx context.Context, guid, tenantID string) (*entity.Device, error) {
	if !identifierRegex.MatchString(guid) {
		return nil, nil
	}

	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return nil, nil
	}

	d := entity.Device{}

	err := r.col.FindOne(ctx, liveFilter(bson.M{fieldGUID: guid, fieldTenantID: tenantID})).Decode(&d)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil
		}

		return nil, errDeviceDatabase.Wrap("GetByID", "FindOne", err)
	}

	return &d, nil
}

func (r *DeviceRepo) GetByGUID(ctx context.Context, guid string) (*entity.Device, error) {
	if !identifierRegex.MatchString(guid) {
		return nil, nil
	}

	cur, err := r.col.Find(ctx, liveFilter(bson.M{fieldGUID: guid}), options.Find().SetLimit(maxGUIDMatches))
	if err != nil {
		return nil, errDeviceDatabase.Wrap("GetByGUID", "Find", err)
	}
	defer cur.Close(ctx)

	deviceMatches := make([]entity.Device, 0, maxGUIDMatches)
	if err := cur.All(ctx, &deviceMatches); err != nil {
		return nil, errDeviceDatabase.Wrap("GetByGUID", "Cursor.All", err)
	}

	switch len(deviceMatches) {
	case 0:
		return nil, nil
	case 1:
		return &deviceMatches[0], nil
	default:
		return nil, errDeviceNotUnique.Wrap("multiple devices found for guid")
	}
}

func (r *DeviceRepo) GetDistinctTags(ctx context.Context, tenantID string) ([]string, error) {
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return []string{}, nil
	}

	// Tags are a comma-joined string (SQL-compat); split and dedupe in Go.
	var rawStrings []string
	if err := r.col.Distinct(ctx, fieldTags, liveFilter(bson.M{fieldTenantID: tenantID})).Decode(&rawStrings); err != nil {
		return []string{}, errDeviceDatabase.Wrap("GetDistinctTags", "Distinct", err)
	}

	seen := map[string]struct{}{}
	out := make([]string, 0, len(rawStrings))

	for _, s := range rawStrings {
		for _, t := range strings.Split(s, ",") {
			t = strings.TrimSpace(t)
			if t == "" {
				continue
			}

			if _, ok := seen[t]; ok {
				continue
			}

			seen[t] = struct{}{}
			out = append(out, t)
		}
	}

	return out, nil
}

func (r *DeviceRepo) GetByTags(ctx context.Context, tags []string, method string, limit, offset int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error) {
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return []entity.Device{}, nil
	}

	// Tags are a comma-joined string (SQL-compat); regex against it.
	regexes := make([]bson.M, 0, len(tags))
	for _, t := range tags {
		regexes = append(regexes, bson.M{fieldTags: bson.M{opRegex: "(^|,)" + regexp.QuoteMeta(t) + "(,|$)"}})
	}

	filter := liveFilter(bson.M{fieldTenantID: tenantID})

	if len(regexes) > 0 {
		if method == "AND" {
			filter["$and"] = regexes
		} else {
			filter["$or"] = regexes
		}
	}

	// No DefaultTop here — limit<=0 means unbounded (matches sqldb GetByTags).
	lim := int64(0)
	if limit > 0 {
		lim = int64(limit)
	}

	off := int64(0)
	if offset > 0 {
		off = int64(offset)
	}

	return r.findSorted(ctx, "GetByTags", filter, orderBy, lim, off)
}

func (r *DeviceRepo) Delete(ctx context.Context, guid, tenantID string) (bool, error) {
	if !identifierRegex.MatchString(guid) {
		return false, nil
	}

	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return false, nil
	}

	res, err := r.col.DeleteOne(ctx, bson.M{fieldGUID: guid, fieldTenantID: tenantID})
	if err != nil {
		return false, errDeviceDatabase.Wrap("Delete", "DeleteOne", err)
	}

	return res.DeletedCount > 0, nil
}

func (r *DeviceRepo) Update(ctx context.Context, d *entity.Device) (bool, error) {
	return r.UpdateFields(ctx, d, nil)
}

func (r *DeviceRepo) UpdateFields(ctx context.Context, d *entity.Device, fields map[string]bool) (bool, error) {
	if !identifierRegex.MatchString(d.GUID) {
		return false, errDeviceDatabase.Wrap("Update", "validate", nil)
	}

	if d.TenantID != "" && !identifierRegex.MatchString(d.TenantID) {
		return false, errDeviceDatabase.Wrap("Update", "validate", nil)
	}

	var update any = recordUpdateFields(d)
	if fields != nil {
		update = recordPartialUpdateFields(d, fields)
	}

	// Only a live device is written, so an edit cannot revive one deleted
	// since the caller read it.
	res, err := r.col.UpdateOne(
		ctx,
		liveFilter(bson.M{fieldGUID: d.GUID, fieldTenantID: d.TenantID}),
		deviceUpdateDocument{Set: update},
	)
	if err != nil {
		return false, errDeviceDatabase.Wrap("Update", "UpdateOne", err)
	}

	return res.MatchedCount > 0, nil
}

// recordUpdateFields lists every client-editable field of d. The explicit list
// mirrors sqldb/device.go:recordUpdate so a new field must be wired in
// intentionally. id, createddate, and the soft-delete pair are left out.
func recordPartialUpdateFields(d *entity.Device, fields map[string]bool) bson.M {
	set := bson.M{"lastupdated": d.LastUpdated}

	values := map[string]any{
		"mpsinstance":      d.MPSInstance,
		"connectionstatus": d.ConnectionStatus,
		"hostname":         d.Hostname,
		"mpsusername":      d.MPSUsername,
		"tags":             d.Tags,
		"friendlyname":     d.FriendlyName,
		"dnssuffix":        d.DNSSuffix,
		"username":         d.Username,
		fieldPassword:      d.Password,
		"mpspassword":      d.MPSPassword,
		fieldMEBXPassword:  d.MEBXPassword,
		"usetls":           d.UseTLS,
		"allowselfsigned":  d.AllowSelfSigned,
		"certhash":         d.CertHash,
		"producttype":      d.ProductType,
		"connectiontype":   d.ConnectionType,
		fieldDeviceInfo:    d.DeviceInfo,
	}
	for field, value := range values {
		if fields[field] && field != fieldDeviceInfo && field != "connectiontype" {
			set[field] = value
		}
	}

	if fields["mpsusername"] || fields["connectiontype"] {
		set["connectiontype"] = d.ConnectionType
	}

	if updatesDeviceInfo(fields) {
		set[fieldDeviceInfo] = d.DeviceInfo
		set["currentmode"] = d.CurrentMode
		set["discovered"] = d.Discovered
	}

	return set
}

func updatesDeviceInfo(fields map[string]bool) bool {
	for field := range fields {
		if field == fieldDeviceInfo || strings.HasPrefix(field, fieldDeviceInfo+".") || field == fieldPassword {
			return true
		}
	}

	return false
}

func recordUpdateFields(d *entity.Device) deviceUpdateFields {
	return deviceUpdateFields{
		GUID:             d.GUID,
		Hostname:         d.Hostname,
		Tags:             d.Tags,
		MPSInstance:      &d.MPSInstance,
		ConnectionStatus: &d.ConnectionStatus,
		MPSUsername:      d.MPSUsername,
		TenantID:         d.TenantID,
		FriendlyName:     d.FriendlyName,
		DNSSuffix:        d.DNSSuffix,
		DeviceInfo:       d.DeviceInfo,
		Username:         d.Username,
		Password:         d.Password,
		MPSPassword:      d.MPSPassword,
		MEBXPassword:     d.MEBXPassword,
		UseTLS:           d.UseTLS,
		AllowSelfSigned:  d.AllowSelfSigned,
		CertHash:         d.CertHash,
		CurrentMode:      d.CurrentMode,
		Discovered:       d.Discovered,
		// Refreshed on record edits; id and createddate stay immutable.
		LastUpdated:    d.LastUpdated,
		ProductType:    d.ProductType,
		ConnectionType: d.ConnectionType,
	}
}

// Restore revives the soft-deleted device with d's GUID and tenant, writing
// d over it. It is one update, so a concurrent delete or restore cannot be
// undone and a failure leaves nothing half done. The record keeps its id and
// createddate; d's values are used only when it has none. Returns false when
// no deleted device matches.
func (r *DeviceRepo) Restore(ctx context.Context, d *entity.Device) (bool, error) {
	if !identifierRegex.MatchString(d.GUID) {
		return false, nil
	}

	if d.TenantID != "" && !identifierRegex.MatchString(d.TenantID) {
		return false, nil
	}

	set, err := literalFields(deviceRestoreFields{Record: recordUpdateFields(d)})
	if err != nil {
		return false, errDeviceDatabase.Wrap("Restore", "literalFields", err)
	}

	set[fieldID] = keepUnlessEmpty(fieldID, d.ID)
	set[fieldCreatedDate] = keepUnlessEmpty(fieldCreatedDate, d.CreatedDate)

	// A pipeline update, so id and createddate can depend on the stored values.
	res, err := r.col.UpdateOne(
		ctx,
		bson.M{fieldGUID: d.GUID, fieldTenantID: d.TenantID, fieldIsDeleted: true},
		bson.A{bson.M{opSet: set}},
	)
	if err != nil {
		return false, errDeviceDatabase.Wrap("Restore", "UpdateOne", err)
	}

	return res.MatchedCount > 0, nil
}

// literalFields turns fields into a $set stage for a pipeline update. Every
// value is wrapped in $literal: a pipeline would otherwise read a string that
// starts with "$" as a field path.
func literalFields(fields any) (bson.M, error) {
	raw, err := bson.Marshal(fields)
	if err != nil {
		return nil, err
	}

	var doc bson.M
	if err := bson.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}

	for key, value := range doc {
		doc[key] = bson.M{opLiteral: value}
	}

	return doc, nil
}

// keepUnlessEmpty is a pipeline expression that keeps the stored value of
// field and falls back to value only when the document has none.
func keepUnlessEmpty(field, value string) bson.M {
	stored := "$" + field

	return bson.M{opCond: bson.A{
		bson.M{opEq: bson.A{bson.M{opIfNull: bson.A{stored, ""}}, ""}},
		bson.M{opLiteral: value},
		stored,
	}}
}

// UpdateConnectionStatus must not touch lastupdated (that tracks record edits,
// not connection churn).
func (r *DeviceRepo) UpdateConnectionStatus(ctx context.Context, guid string, status bool) error {
	if !identifierRegex.MatchString(guid) {
		return errDeviceDatabase.Wrap("UpdateConnectionStatus", "validate", nil)
	}

	now := time.Now()

	set := bson.M{deviceConnectionStatus: status}
	if status {
		set["lastconnected"] = now
	} else {
		set["lastdisconnected"] = now
	}

	_, err := r.col.UpdateOne(ctx, bson.M{fieldGUID: guid}, bson.M{opSet: set})
	if err != nil {
		return errDeviceDatabase.Wrap("UpdateConnectionStatus", "UpdateOne", err)
	}

	return nil
}

// UpdateLastSeen fires on every CIRA heartbeat, so it touches only lastseen —
// never lastupdated (would amplify writes at scale).

func (r *DeviceRepo) SetConnectionInstance(ctx context.Context, guid, instanceName string) error {
	if !identifierRegex.MatchString(guid) {
		return errDeviceDatabase.Wrap("SetConnectionInstance", "validate", nil)
	}

	now := time.Now()

	result, err := r.col.UpdateOne(
		ctx,
		bson.M{fieldGUID: guid},
		bson.M{opSet: bson.M{fieldMPSInstance: instanceName, deviceConnectionStatus: true, "lastconnected": now}},
	)
	if err != nil {
		return errDeviceDatabase.Wrap("SetConnectionInstance", "UpdateOne", err)
	}

	if result.MatchedCount == 0 {
		return errDeviceDatabase.Wrap("SetConnectionInstance", "device not found", mongo.ErrNoDocuments)
	}

	return nil
}

func (r *DeviceRepo) ClearConnectionInstance(ctx context.Context, guid, instanceName string) error {
	if !identifierRegex.MatchString(guid) {
		return errDeviceDatabase.Wrap("ClearConnectionInstance", "validate", nil)
	}

	now := time.Now()

	_, err := r.col.UpdateOne(
		ctx,
		bson.M{fieldGUID: guid, fieldMPSInstance: instanceName},
		bson.M{opSet: bson.M{fieldMPSInstance: nil, deviceConnectionStatus: false, "lastdisconnected": now}},
	)
	if err != nil {
		return errDeviceDatabase.Wrap("ClearConnectionInstance", "UpdateOne", err)
	}

	return nil
}

func (r *DeviceRepo) ClearInstanceStatus(ctx context.Context, instanceName string) error {
	now := time.Now()

	_, err := r.col.UpdateMany(
		ctx,
		bson.M{fieldMPSInstance: instanceName},
		bson.M{opSet: bson.M{fieldMPSInstance: nil, deviceConnectionStatus: false, "lastdisconnected": now}},
	)
	if err != nil {
		return errDeviceDatabase.Wrap("ClearInstanceStatus", "UpdateMany", err)
	}

	return nil
}

func (r *DeviceRepo) UpdateLastSeen(ctx context.Context, guid string) error {
	if !identifierRegex.MatchString(guid) {
		return errDeviceDatabase.Wrap("UpdateLastSeen", "validate", nil)
	}

	_, err := r.col.UpdateOne(
		ctx,
		bson.M{fieldGUID: guid},
		bson.M{opSet: bson.M{"lastseen": time.Now()}},
	)
	if err != nil {
		return errDeviceDatabase.Wrap("UpdateLastSeen", "UpdateOne", err)
	}

	return nil
}

func (r *DeviceRepo) Insert(ctx context.Context, d *entity.Device) (string, error) {
	if !identifierRegex.MatchString(d.GUID) {
		return "", errDeviceDatabase.Wrap("Insert", "validate", nil)
	}

	if d.TenantID != "" && !identifierRegex.MatchString(d.TenantID) {
		return "", errDeviceDatabase.Wrap("Insert", "validate", nil)
	}

	_, err := r.col.InsertOne(ctx, d)
	if err != nil {
		if isDuplicateKey(err) {
			return "", errDeviceNotUnique.Wrap(err.Error())
		}

		return "", errDeviceDatabase.Wrap("Insert", "InsertOne", err)
	}

	return "", nil // matches embedded SQL ("" return)
}

func (r *DeviceRepo) GetByColumn(ctx context.Context, columnName, queryValue, tenantID string) ([]entity.Device, error) {
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return []entity.Device{}, nil
	}

	// Lowercase to match BSON codec keys (Mongo is case-sensitive; Postgres folds).
	field := strings.ToLower(columnName)

	// Allowlist — columnName becomes a bson.M key; unbounded would let callers query any field.
	switch field {
	case "hostname", "friendlyname", "tags":
	default:
		return []entity.Device{}, nil
	}

	cur, err := r.col.Find(ctx, liveFilter(bson.M{field: queryValue, fieldTenantID: tenantID}))
	if err != nil {
		return nil, errDeviceDatabase.Wrap("GetByColumn", "Find", err)
	}
	defer cur.Close(ctx)

	devs := make([]entity.Device, 0)
	if err := cur.All(ctx, &devs); err != nil {
		return nil, errDeviceDatabase.Wrap("GetByColumn", "Cursor.All", err)
	}

	return devs, nil
}

// activatedFilter is retained as the internal/API predicate name for managed
// devices: everything the user has not left in Discovered, including legacy
// rows with no discovery information.
func activatedFilter(tenantID string) bson.M {
	return liveFilter(bson.M{
		fieldTenantID: tenantID,
		opNor:         bson.A{discoveredStateFilter()},
	})
}

// discoveredStateFilter identifies a device found by discovery and not yet
// moved to Managed, whatever its AMT activation state.
func discoveredStateFilter() bson.M {
	return bson.M{fieldDiscovered: true}
}

// discoveredFilter applies discoveredStateFilter within a tenant.
func discoveredFilter(tenantID string) bson.M {
	filter := discoveredStateFilter()
	filter[fieldTenantID] = tenantID

	return liveFilter(filter)
}

// GetActivated returns managed devices: anything not left in Discovered.
func (r *DeviceRepo) GetActivated(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error) {
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return []entity.Device{}, nil
	}

	return r.findFiltered(ctx, "GetActivated", activatedFilter(tenantID), top, skip, orderBy)
}

// GetDiscovered returns devices found by discovery that have not been moved to Managed.
func (r *DeviceRepo) GetDiscovered(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error) {
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return []entity.Device{}, nil
	}

	return r.findFiltered(ctx, "GetDiscovered", discoveredFilter(tenantID), top, skip, orderBy)
}

// GetDeviceStateCounts returns the number of activated and discovered devices for a tenant.
func (r *DeviceRepo) GetDeviceStateCounts(ctx context.Context, tenantID string) (activated, discovered int, err error) {
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return 0, 0, nil
	}

	activatedCount, err := r.col.CountDocuments(ctx, activatedFilter(tenantID))
	if err != nil {
		return 0, 0, errDeviceDatabase.Wrap("GetDeviceStateCounts", "CountDocuments", err)
	}

	discoveredCount, err := r.col.CountDocuments(ctx, discoveredFilter(tenantID))
	if err != nil {
		return 0, 0, errDeviceDatabase.Wrap("GetDeviceStateCounts", "CountDocuments", err)
	}

	return int(activatedCount), int(discoveredCount), nil
}

// findFiltered runs a paginated, ordered device query for an arbitrary filter.
func (r *DeviceRepo) findFiltered(ctx context.Context, op string, filter bson.M, top, skip int, orderBy entity.DeviceOrderBy) ([]entity.Device, error) {
	limit := int64(DefaultTop)
	if top > 0 {
		limit = int64(top)
	}

	offset := int64(0)
	if skip > 0 {
		offset = int64(skip)
	}

	return r.findSorted(ctx, op, filter, orderBy, limit, offset)
}

// findSorted runs one page of a device list in the requested order. A limit of
// zero means no limit. Host name order goes through an aggregation on a
// lowercased copy of the field: a collation would also make the tenant filter
// case-insensitive, so it is never used here.
func (r *DeviceRepo) findSorted(ctx context.Context, op string, filter bson.M, orderBy entity.DeviceOrderBy, limit, offset int64) ([]entity.Device, error) {
	var (
		cur *mongo.Cursor
		err error
	)

	if orderBy.Column() == string(entity.DeviceSortHostname) {
		cur, err = r.col.Aggregate(ctx, hostnameSortPipeline(filter, orderBy.Descending, limit, offset))
	} else {
		cur, err = r.col.Find(ctx, filter,
			options.Find().SetSort(deviceSort(orderBy)).SetLimit(limit).SetSkip(offset))
	}

	if err != nil {
		return nil, errDeviceDatabase.Wrap(op, "Find", err)
	}

	defer cur.Close(ctx)

	devs := make([]entity.Device, 0)
	if err := cur.All(ctx, &devs); err != nil {
		return nil, errDeviceDatabase.Wrap(op, "Cursor.All", err)
	}

	return devs, nil
}

// deviceSort turns a device sort order into a Mongo sort document. The key
// comes from entity.DeviceOrderBy.Column, an allowlist, and guid breaks ties
// so paging stays stable.
func deviceSort(orderBy entity.DeviceOrderBy) bson.D {
	dir := 1
	if orderBy.Descending {
		dir = -1
	}

	sort := bson.D{{Key: orderBy.Column(), Value: dir}}
	if orderBy.TieBreak() {
		sort = append(sort, bson.E{Key: fieldGUID, Value: 1})
	}

	return sort
}

// hostnameSortKey is the temporary field holding the lowercased host name.
const hostnameSortKey = "hostnamesortkey"

// hostnameSortPipeline orders matching devices by host name ignoring case,
// matching LOWER(hostname) in the SQL repo, with guid breaking ties. The
// filter is matched with the default binary comparison. A limit of zero
// means no limit.
func hostnameSortPipeline(filter bson.M, descending bool, limit, offset int64) mongo.Pipeline {
	dir := 1
	if descending {
		dir = -1
	}

	pipeline := mongo.Pipeline{
		{{Key: "$match", Value: filter}},
		{{Key: "$addFields", Value: bson.D{{Key: hostnameSortKey, Value: bson.D{{Key: "$toLower", Value: "$" + string(entity.DeviceSortHostname)}}}}}},
		{{Key: "$sort", Value: bson.D{{Key: hostnameSortKey, Value: dir}, {Key: fieldGUID, Value: 1}}}},
		{{Key: "$skip", Value: offset}},
	}

	if limit > 0 {
		pipeline = append(pipeline, bson.D{{Key: "$limit", Value: limit}})
	}

	return append(pipeline, bson.D{{Key: "$project", Value: bson.D{{Key: hostnameSortKey, Value: 0}}}})
}

// liveFilter hides soft-deleted documents. Documents that predate the field
// have no isdeleted key, so the predicate is "not true" rather than "false".
func liveFilter(filter bson.M) bson.M {
	filter[fieldIsDeleted] = bson.M{opNe: true}

	return filter
}

// SoftDelete flags a live device as deleted, stamps deleteddate and clears its
// passwords. The document stays in place so Restore can revive it; every read
// hides it. Returns false when no live device matches.
func (r *DeviceRepo) SoftDelete(ctx context.Context, guid, tenantID string) (bool, error) {
	if !identifierRegex.MatchString(guid) {
		return false, nil
	}

	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return false, nil
	}

	res, err := r.col.UpdateOne(
		ctx,
		liveFilter(bson.M{fieldGUID: guid, fieldTenantID: tenantID}),
		bson.M{opSet: bson.M{
			fieldIsDeleted:   true,
			fieldDeletedDate: entity.Timestamp(time.Now()),
			// A deleted record needs no credentials; Restore writes new ones.
			fieldPassword:     "",
			"mpspassword":     nil,
			fieldMEBXPassword: nil,
		}},
	)
	if err != nil {
		return false, errDeviceDatabase.Wrap("SoftDelete", "UpdateOne", err)
	}

	return res.MatchedCount > 0, nil
}

// ChangeGUID moves a live device document from oldGUID to newGUID in one
// update, with deviceInfo and lastUpdated and no other field. It returns
// false when no live document matches oldGUID and readDeviceInfo, so one
// edited or deleted since the caller read it, and errDeviceNotUnique when
// another document already uses newGUID.
func (r *DeviceRepo) ChangeGUID(ctx context.Context, oldGUID, newGUID, tenantID, readDeviceInfo, deviceInfo, lastUpdated string) (bool, error) {
	if !identifierRegex.MatchString(oldGUID) || !identifierRegex.MatchString(newGUID) {
		return false, nil
	}

	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return false, nil
	}

	res, err := r.col.UpdateOne(
		ctx,
		liveFilter(bson.M{fieldGUID: oldGUID, fieldTenantID: tenantID, fieldDeviceInfo: readDeviceInfo}),
		bson.M{opSet: bson.M{fieldGUID: newGUID, fieldDeviceInfo: deviceInfo, "lastupdated": lastUpdated}},
	)
	if err != nil {
		if isDuplicateKey(err) {
			return false, errDeviceNotUnique.Wrap(err.Error())
		}

		return false, errDeviceDatabase.Wrap("ChangeGUID", "UpdateOne", err)
	}

	return res.MatchedCount > 0, nil
}
