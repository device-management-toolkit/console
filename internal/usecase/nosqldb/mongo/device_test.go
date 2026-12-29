package mongo_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/event"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	mongo "github.com/device-management-toolkit/console/internal/usecase/nosqldb/mongo"
)

func TestDeviceRepo_GetCount(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{{Key: "n", Value: int64(2)}},
	))

	repo := mongo.NewDeviceRepo(db)

	got, err := repo.GetCount(context.Background(), "t1")
	require.NoError(t, err)
	require.Equal(t, 2, got)
}

func TestDeviceRepo_GetByID_Found(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{
			{Key: "guid", Value: "g1"},
			{Key: "friendlyname", Value: "lab-host-1"},
			{Key: "tenantid", Value: "t1"},
		},
	))

	repo := mongo.NewDeviceRepo(db)

	got, err := repo.GetByID(context.Background(), "g1", "t1")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "g1", got.GUID)
	require.Equal(t, "lab-host-1", got.FriendlyName)
}

func TestDeviceRepo_GetByID_IdentityColumns(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{
			{Key: "guid", Value: "g1"},
			{Key: "tenantid", Value: "t1"},
			{Key: "id", Value: "11111111-2222-3333-4444-555555555555"},
			{Key: "createddate", Value: "2026-05-26T12:00:00Z"},
			{Key: "lastupdated", Value: "2026-06-19T09:30:00Z"},
			{Key: "producttype", Value: "vpro"},
			{Key: "connectiontype", Value: "CIRA"},
		},
	))

	repo := mongo.NewDeviceRepo(db)

	got, err := repo.GetByID(context.Background(), "g1", "t1")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "11111111-2222-3333-4444-555555555555", got.ID)
	require.Equal(t, "2026-05-26T12:00:00Z", got.CreatedDate)
	require.Equal(t, "2026-06-19T09:30:00Z", got.LastUpdated)
	require.Equal(t, "vpro", got.ProductType)
	require.Equal(t, "CIRA", got.ConnectionType)
}

// updateSetKeys extracts the key set of the $set document from a captured
// `update` command (shape: {update, updates:[{q, u:{$set:{...}}}]}).
func updateSetKeys(t *testing.T, cmd bson.Raw) map[string]struct{} {
	t.Helper()

	updates, err := cmd.LookupErr("updates")
	require.NoError(t, err)

	vals, err := updates.Array().Values()
	require.NoError(t, err)
	require.NotEmpty(t, vals)

	setVal, err := vals[0].Document().LookupErr("u", "$set")
	require.NoError(t, err)

	elems, err := setVal.Document().Elements()
	require.NoError(t, err)

	keys := make(map[string]struct{}, len(elems))
	for _, e := range elems {
		keys[e.Key()] = struct{}{}
	}

	return keys
}

// TestDeviceRepo_Update_OmitsImmutableIdentityColumns mirrors the sqldb
// regression test: even when an Update carries changed id/createddate
// values, the Mongo $set must omit them so the immutable columns can never be mutated,
// while the mutable identity columns are still written.
func TestDeviceRepo_Update_OmitsImmutableIdentityColumns(t *testing.T) {
	t.Parallel()

	db, md, cc := newMonitoredDB(t)
	md.AddResponses(updateResponse(1))

	repo := mongo.NewDeviceRepo(db)

	ok, err := repo.Update(context.Background(), &entity.Device{
		GUID:           "g1",
		TenantID:       "t1",
		ID:             "tampered-id",
		CreatedDate:    "2099-01-01T00:00:00Z",
		ProductType:    "vpro",
		ConnectionType: "CIRA",
	})
	require.NoError(t, err)
	require.True(t, ok)

	cmd, found := cc.byName("update")
	require.True(t, found, "expected an update command to be sent")

	set := updateSetKeys(t, cmd)

	// Immutable: must never appear in $set.
	require.NotContains(t, set, "id", "id must not be writable via Update")
	require.NotContains(t, set, "createddate", "createddate must not be writable via Update")

	// Mutable identity columns: present so they round-trip on Update.
	require.Contains(t, set, "producttype")
	require.Contains(t, set, "connectiontype")
	// lastupdated is server-refreshed on every record edit, so it must be written.
	require.Contains(t, set, "lastupdated", "lastupdated must be refreshed via Update")
}

func TestDeviceRepo_UpdateFields_PreservesConnectionLifecycle(t *testing.T) {
	t.Parallel()

	db, md, cc := newMonitoredDB(t)
	md.AddResponses(updateResponse(1))

	repo := mongo.NewDeviceRepo(db)
	updated, err := repo.UpdateFields(context.Background(), &entity.Device{
		GUID:             "g1",
		TenantID:         "t1",
		MPSInstance:      "stale-instance",
		ConnectionStatus: false,
		Hostname:         "new-host",
	}, map[string]bool{"hostname": true})
	require.NoError(t, err)
	require.True(t, updated)

	cmd, found := cc.byName("update")
	require.True(t, found, "expected an update command to be sent")

	set := updateSetKeys(t, cmd)
	require.Contains(t, set, "hostname")
	require.NotContains(t, set, "mpsinstance")
	require.NotContains(t, set, "connectionstatus")
}

// TestDeviceRepo_UpdateLastSeen_OmitsLastUpdate: the heartbeat path writes only
// lastseen, never lastupdated.
func TestDeviceRepo_UpdateLastSeen_OmitsLastUpdate(t *testing.T) {
	t.Parallel()

	db, md, cc := newMonitoredDB(t)
	md.AddResponses(updateResponse(1))

	repo := mongo.NewDeviceRepo(db)

	require.NoError(t, repo.UpdateLastSeen(context.Background(), "g1"))

	cmd, found := cc.byName("update")
	require.True(t, found, "expected an update command to be sent")

	set := updateSetKeys(t, cmd)
	require.Contains(t, set, "lastseen")
	require.NotContains(t, set, "lastupdated", "UpdateLastSeen must not touch lastupdated")
}

func TestDeviceRepo_GetByID_NotFound(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse("testdb." + mongo.CollectionDevices))

	repo := mongo.NewDeviceRepo(db)

	got, err := repo.GetByID(context.Background(), "ghost", "t1")
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestDeviceRepo_GetByGUID_FoundInNonDefaultTenant(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{
			{Key: "guid", Value: "g1"},
			{Key: "friendlyname", Value: "lab-host-1"},
			{Key: "tenantid", Value: "acme-corp"},
		},
	))

	repo := mongo.NewDeviceRepo(db)

	got, err := repo.GetByGUID(context.Background(), "g1")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "g1", got.GUID)
	require.Equal(t, "acme-corp", got.TenantID)
}

func TestDeviceRepo_GetByGUID_NotFound(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse("testdb." + mongo.CollectionDevices))

	repo := mongo.NewDeviceRepo(db)

	got, err := repo.GetByGUID(context.Background(), "ghost")
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestDeviceRepo_GetByGUID_AmbiguousAcrossTenantsReturnsNotUniqueError(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)
	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{{Key: "guid", Value: "g1"}, {Key: "tenantid", Value: "tenant-a"}},
		bson.D{{Key: "guid", Value: "g1"}, {Key: "tenantid", Value: "tenant-b"}},
	))

	repo := mongo.NewDeviceRepo(db)

	got, err := repo.GetByGUID(context.Background(), "g1")
	require.Nil(t, got)

	var notUnique repoerrors.NotUniqueError
	require.ErrorAs(t, err, &notUnique)
}

func TestDeviceRepo_GetByGUID_RejectsMalformedGUID(t *testing.T) {
	t.Parallel()

	db, _ := newMockedDB(t)

	repo := mongo.NewDeviceRepo(db)

	got, err := repo.GetByGUID(context.Background(), "bad guid")
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestDeviceRepo_Get(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{{Key: "guid", Value: "g1"}, {Key: "tenantid", Value: "t1"}},
		bson.D{{Key: "guid", Value: "g2"}, {Key: "tenantid", Value: "t1"}},
	))

	repo := mongo.NewDeviceRepo(db)

	rows, err := repo.Get(context.Background(), 10, 0, entity.DeviceOrderBy{}, "t1")
	require.NoError(t, err)
	require.Len(t, rows, 2)
}

func TestDeviceRepo_GetActivated(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{{Key: "guid", Value: "g1"}, {Key: "currentmode", Value: "admin control mode"}, {Key: "tenantid", Value: "t1"}},
	))

	repo := mongo.NewDeviceRepo(db)

	rows, err := repo.GetActivated(context.Background(), 10, 0, entity.DeviceOrderBy{}, "t1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "g1", rows[0].GUID)
}

func TestDeviceRepo_GetDiscovered(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{{Key: "guid", Value: "g2"}, {Key: "currentmode", Value: "not activated"}, {Key: "discovered", Value: true}, {Key: "tenantid", Value: "t1"}},
	))

	repo := mongo.NewDeviceRepo(db)

	rows, err := repo.GetDiscovered(context.Background(), 10, 0, entity.DeviceOrderBy{}, "t1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "g2", rows[0].GUID)
}

func TestDeviceRepo_GetDeviceStateCounts(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	// Two CountDocuments calls: activated first, then discovered.
	md.AddResponses(
		findResponse("testdb."+mongo.CollectionDevices, bson.D{{Key: "n", Value: int64(3)}}),
		findResponse("testdb."+mongo.CollectionDevices, bson.D{{Key: "n", Value: int64(1)}}),
	)

	repo := mongo.NewDeviceRepo(db)

	activated, discovered, err := repo.GetDeviceStateCounts(context.Background(), "t1")
	require.NoError(t, err)
	require.Equal(t, 3, activated)
	require.Equal(t, 1, discovered)
}

func TestDeviceRepo_GetActivated_InvalidTenant(t *testing.T) {
	t.Parallel()

	db, _ := newMockedDB(t)

	repo := mongo.NewDeviceRepo(db)

	rows, err := repo.GetActivated(context.Background(), 10, 0, entity.DeviceOrderBy{}, "bad tenant!")
	require.NoError(t, err)
	require.Empty(t, rows)
}

// GetDistinctTags issues the `distinct` command, then de-duplicates and
// trims tags in Go. The test asserts the post-driver in-process logic.
func TestDeviceRepo_GetDistinctTags_DeduplicatesAcrossRows(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(distinctResponse("lab,gpu", "lab,cpu", "  gpu , cpu  ", ""))

	repo := mongo.NewDeviceRepo(db)

	tags, err := repo.GetDistinctTags(context.Background(), "t1")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"lab", "gpu", "cpu"}, tags)
}

// HTTP layer passes column names like "HostName", "FriendlyName" matching the
// entity field name. Mongo's default codec lowercases those into BSON keys
// ("hostname", "friendlyname"), and BSON keys are case-sensitive — so the
// repo must lowercase the column before building the filter. SQL gets away
// without this because Postgres folds unquoted identifiers to lowercase.
func TestDeviceRepo_GetByColumn_LowercasesColumnName(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{
			{Key: "guid", Value: "g1"},
			{Key: "friendlyname", Value: "lab-host-1"},
			{Key: "tenantid", Value: "t1"},
		},
	))

	repo := mongo.NewDeviceRepo(db)

	rows, err := repo.GetByColumn(context.Background(), "FriendlyName", "lab-host-1", "t1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "g1", rows[0].GUID)
}

func TestDeviceRepo_GetByTags_OR(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{{Key: "guid", Value: "g1"}, {Key: "tags", Value: "lab,gpu"}, {Key: "tenantid", Value: "t1"}},
	))

	repo := mongo.NewDeviceRepo(db)

	rows, err := repo.GetByTags(context.Background(), []string{"lab"}, "OR", 10, 0, entity.DeviceOrderBy{}, "t1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "g1", rows[0].GUID)
}

func TestDeviceRepo_GetByTags_AND(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	// Mock returns whatever — the repo just decodes; we only assert the
	// caller wiring produces a working call.
	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{{Key: "guid", Value: "g1"}, {Key: "tenantid", Value: "t1"}},
	))

	repo := mongo.NewDeviceRepo(db)

	rows, err := repo.GetByTags(context.Background(), []string{"lab", "gpu"}, "AND", 10, 0, entity.DeviceOrderBy{}, "t1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
}

func TestDeviceRepo_Insert(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(insertResponse())

	repo := mongo.NewDeviceRepo(db)

	_, err := repo.Insert(context.Background(), &entity.Device{
		GUID:     "g1",
		TenantID: "t1",
	})
	require.NoError(t, err)
}

func TestDeviceRepo_Insert_DuplicateReturnsNotUniqueError(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(duplicateKeyResponse())

	repo := mongo.NewDeviceRepo(db)

	_, err := repo.Insert(context.Background(), &entity.Device{
		GUID:     "g1",
		TenantID: "t1",
	})
	require.Error(t, err)

	var nu repoerrors.NotUniqueError
	require.True(t, errors.As(err, &nu))
}

func TestDeviceRepo_Update_Matched(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(updateResponse(1))

	repo := mongo.NewDeviceRepo(db)

	ok, err := repo.Update(context.Background(), &entity.Device{
		GUID:     "g1",
		TenantID: "t1",
	})
	require.NoError(t, err)
	require.True(t, ok)
}

func TestDeviceRepo_Update_NoMatch(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(updateResponse(0))

	repo := mongo.NewDeviceRepo(db)

	ok, err := repo.Update(context.Background(), &entity.Device{
		GUID:     "ghost",
		TenantID: "t1",
	})
	require.NoError(t, err)
	require.False(t, ok)
}

func TestDeviceRepo_Delete_Matched(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(deleteResponse(1))

	repo := mongo.NewDeviceRepo(db)

	ok, err := repo.Delete(context.Background(), "g1", "t1")
	require.NoError(t, err)
	require.True(t, ok)
}

func TestDeviceRepo_Delete_NoMatch(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(deleteResponse(0))

	repo := mongo.NewDeviceRepo(db)

	ok, err := repo.Delete(context.Background(), "ghost", "t1")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestDeviceRepo_Get_OrderByHostname(t *testing.T) {
	t.Parallel()

	db, md, commands := newMonitoredDB(t)

	// An aggregate reply has the same cursor shape as a find reply.
	md.AddResponses(findResponse(
		"testdb."+mongo.CollectionDevices,
		bson.D{{Key: "guid", Value: "g2"}, {Key: "hostname", Value: "alpha"}, {Key: "tenantid", Value: "t1"}},
		bson.D{{Key: "guid", Value: "g1"}, {Key: "hostname", Value: "Bravo"}, {Key: "tenantid", Value: "t1"}},
	))

	repo := mongo.NewDeviceRepo(db)

	rows, err := repo.Get(context.Background(), 10, 0, entity.DeviceOrderBy{Field: entity.DeviceSortHostname}, "t1")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "alpha", rows[0].Hostname)

	command, found := commands.byName("aggregate")
	require.True(t, found)

	pipeline, err := command.Lookup("pipeline").Array().Values()
	require.NoError(t, err)
	require.NotEmpty(t, pipeline)
	filter := pipeline[0].Document().Lookup("$match").Document()
	require.Equal(t, "t1", filter.Lookup("tenantid").StringValue())
	require.Equal(t, `{"$ne": true}`, filter.Lookup("isdeleted").Document().String())
}

// updateFilterKeys extracts the key set of the query document from a captured
// `update` command (shape: {update, updates:[{q:{...}, u:{...}}]}).
func updateFilterKeys(t *testing.T, cmd bson.Raw) map[string]struct{} {
	t.Helper()

	updates, err := cmd.LookupErr("updates")
	require.NoError(t, err)

	vals, err := updates.Array().Values()
	require.NoError(t, err)
	require.NotEmpty(t, vals)

	q, err := vals[0].Document().LookupErr("q")
	require.NoError(t, err)

	elems, err := q.Document().Elements()
	require.NoError(t, err)

	keys := make(map[string]struct{}, len(elems))
	for _, e := range elems {
		keys[e.Key()] = struct{}{}
	}

	return keys
}

// TestDeviceRepo_SoftDelete_FlagsOnlyLiveDocuments: the update must set the
// soft-delete pair and match only documents that are not already flagged.
func TestDeviceRepo_SoftDelete_FlagsOnlyLiveDocuments(t *testing.T) {
	t.Parallel()

	db, md, cc := newMonitoredDB(t)
	md.AddResponses(updateResponse(1))

	repo := mongo.NewDeviceRepo(db)

	ok, err := repo.SoftDelete(context.Background(), "g1", "t1")
	require.NoError(t, err)
	require.True(t, ok)

	cmd, found := cc.byName("update")
	require.True(t, found, "expected an update command to be sent")

	set := updateSetKeys(t, cmd)
	require.Contains(t, set, "isdeleted")
	require.Contains(t, set, "deleteddate")
	require.Contains(t, set, "password")
	require.Contains(t, set, "mpspassword")
	require.Contains(t, set, "mebxpassword")
	require.Len(t, set, 5, "SoftDelete must touch only the soft-delete pair and the passwords")

	filter := updateFilterKeys(t, cmd)
	require.Contains(t, filter, "guid")
	require.Contains(t, filter, "tenantid")
	require.Contains(t, filter, "isdeleted", "an already-deleted document must not match")
}

// TestDeviceRepo_SoftDelete_NoLiveMatch: a second delete (or a missing device)
// reports false without error.
func TestDeviceRepo_SoftDelete_NoLiveMatch(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)
	md.AddResponses(updateResponse(0))

	repo := mongo.NewDeviceRepo(db)

	ok, err := repo.SoftDelete(context.Background(), "g1", "t1")
	require.NoError(t, err)
	require.False(t, ok)
}

// TestDeviceRepo_Reads_HideSoftDeleted: every read, the key lookups included,
// filters on isdeleted.
func TestDeviceRepo_Reads_HideSoftDeleted(t *testing.T) {
	t.Parallel()

	filtered := map[string]func(repo *mongo.DeviceRepo) error{
		"Get": func(repo *mongo.DeviceRepo) error {
			_, err := repo.Get(context.Background(), 10, 0, entity.DeviceOrderBy{}, "t1")

			return err
		},
		"GetActivated": func(repo *mongo.DeviceRepo) error {
			_, err := repo.GetActivated(context.Background(), 10, 0, entity.DeviceOrderBy{}, "t1")

			return err
		},
		"GetByTags": func(repo *mongo.DeviceRepo) error {
			_, err := repo.GetByTags(context.Background(), []string{"lab"}, "any", 10, 0, entity.DeviceOrderBy{}, "t1")

			return err
		},
		"GetByID": func(repo *mongo.DeviceRepo) error {
			_, err := repo.GetByID(context.Background(), "g1", "t1")

			return err
		},
		"GetByGUID": func(repo *mongo.DeviceRepo) error {
			_, err := repo.GetByGUID(context.Background(), "g1")

			return err
		},
		"GetByColumn": func(repo *mongo.DeviceRepo) error {
			_, err := repo.GetByColumn(context.Background(), "hostname", "h1", "t1")

			return err
		},
	}

	for name, call := range filtered {
		call := call

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			db, md, cc := newMonitoredDB(t)
			md.AddResponses(findResponse("testdb." + mongo.CollectionDevices))

			require.NoError(t, call(mongo.NewDeviceRepo(db)))

			cmd, found := cc.byName("find")
			require.True(t, found, "expected a find command to be sent")

			filter, err := cmd.LookupErr("filter")
			require.NoError(t, err)

			isDeleted, err := filter.Document().LookupErr("isdeleted")
			require.NoError(t, err, "read must filter on isdeleted")
			require.Equal(t, `{"$ne": true}`, isDeleted.Document().String())
		})
	}
}

// TestDeviceRepo_Update_MatchesOnlyLiveDocuments: an edit must not reach, or
// revive, a document deleted since the caller read it.
func TestDeviceRepo_Update_MatchesOnlyLiveDocuments(t *testing.T) {
	t.Parallel()

	db, md, cc := newMonitoredDB(t)
	md.AddResponses(updateResponse(1))

	ok, err := mongo.NewDeviceRepo(db).Update(context.Background(), &entity.Device{GUID: "g1", TenantID: "t1"})
	require.NoError(t, err)
	require.True(t, ok)

	cmd, found := cc.byName("update")
	require.True(t, found, "expected an update command to be sent")

	require.Contains(t, updateFilterKeys(t, cmd), "isdeleted")

	set := updateSetKeys(t, cmd)
	require.NotContains(t, set, "isdeleted", "Update must not write the soft-delete pair")
	require.NotContains(t, set, "deleteddate", "Update must not write the soft-delete pair")
}

// TestDeviceRepo_Restore_RevivesOnlyDeletedDocuments: the restore is one
// pipeline update that matches on the flag it clears. Values are written as
// literals, and id and createddate keep the stored value unless it is empty.
func TestDeviceRepo_Restore_RevivesOnlyDeletedDocuments(t *testing.T) {
	t.Parallel()

	db, md, cc := newMonitoredDB(t)
	md.AddResponses(updateResponse(1))

	ok, err := mongo.NewDeviceRepo(db).Restore(context.Background(), &entity.Device{
		GUID:        "g1",
		TenantID:    "t1",
		ID:          "new-id",
		CreatedDate: "2099-01-01T00:00:00Z",
		Hostname:    "$new-host",
	})
	require.NoError(t, err)
	require.True(t, ok)

	cmd, found := cc.byName("update")
	require.True(t, found, "expected an update command to be sent")

	filter := updateFilterKeys(t, cmd)
	require.Contains(t, filter, "guid")
	require.Contains(t, filter, "tenantid")
	require.Contains(t, filter, "isdeleted", "a live document must not match")

	updates, err := cmd.LookupErr("updates")
	require.NoError(t, err)

	vals, err := updates.Array().Values()
	require.NoError(t, err)
	require.Len(t, vals, 1, "restore must be a single write")

	stages, err := vals[0].Document().LookupErr("u")
	require.NoError(t, err)

	stage, err := stages.Array().IndexErr(0)
	require.NoError(t, err)

	set := stage.Document().Lookup("$set").Document()

	require.Equal(t, "$new-host", set.Lookup("hostname", "$literal").StringValue(), "values must not be read as field paths")
	require.False(t, set.Lookup("isdeleted", "$literal").Boolean())
	require.Empty(t, set.Lookup("deleteddate", "$literal").StringValue())

	for field, value := range map[string]string{"id": "new-id", "createddate": "2099-01-01T00:00:00Z"} {
		cond, condErr := set.Lookup(field, "$cond").Array().Values()
		require.NoError(t, condErr)
		require.Len(t, cond, 3)
		require.Equal(t, value, cond[1].Document().Lookup("$literal").StringValue(), "used only when the stored value is empty")
		require.Equal(t, "$"+field, cond[2].StringValue(), "the stored value is kept")
	}
}

// TestDeviceRepo_Restore_NoDeletedMatch: a live or missing device reports
// false, and nothing else is written.
func TestDeviceRepo_Restore_NoDeletedMatch(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)
	md.AddResponses(updateResponse(0))

	ok, err := mongo.NewDeviceRepo(db).Restore(context.Background(), &entity.Device{GUID: "g1", TenantID: "t1"})
	require.NoError(t, err)
	require.False(t, ok)
}

// TestDeviceRepo_ChangeGUID_SetsOnlyThreeFields: the update is keyed by the old
// guid, tenant and the deviceinfo that was read, and writes the new guid,
// deviceinfo and lastupdated only.
func TestDeviceRepo_ChangeGUID_SetsOnlyThreeFields(t *testing.T) {
	t.Parallel()

	db, md, cc := newMonitoredDB(t)
	md.AddResponses(updateResponse(1))

	repo := mongo.NewDeviceRepo(db)

	ok, err := repo.ChangeGUID(context.Background(), "g1", "g2", "t1", `{"guidUnresolved":true}`, `{}`, "2026-12-01T00:00:00.000000000Z")
	require.NoError(t, err)
	require.True(t, ok)

	cmd, found := cc.byName("update")
	require.True(t, found, "expected an update command to be sent")

	set := updateSetKeys(t, cmd)
	require.Contains(t, set, "guid")
	require.Contains(t, set, "deviceinfo")
	require.Contains(t, set, "lastupdated")
	require.Len(t, set, 3, "ChangeGUID must touch nothing else")

	filter := updateFilterKeys(t, cmd)
	require.Contains(t, filter, "guid")
	require.Contains(t, filter, "tenantid")
	require.Contains(t, filter, "deviceinfo", "an edited document must not be overwritten")
	require.Contains(t, filter, "isdeleted", "a soft-deleted document must not be moved")
}

// TestDeviceRepo_ChangeGUID_NoMatch: a missing device, or an identifier that
// is not well-formed, reports false without error.
func TestDeviceRepo_ChangeGUID_NoMatch(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)
	md.AddResponses(updateResponse(0))

	repo := mongo.NewDeviceRepo(db)

	ok, err := repo.ChangeGUID(context.Background(), "g1", "g2", "t1", `{"guidUnresolved":true}`, `{}`, "2026-12-01T00:00:00.000000000Z")
	require.NoError(t, err)
	require.False(t, ok)

	ok, err = repo.ChangeGUID(context.Background(), "g1", "bad guid$", "t1", "", "", "")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestDeviceRepo_SetConnectionInstance(t *testing.T) {
	t.Parallel()

	commands := make(chan bson.Raw, 1)
	monitor := &event.CommandMonitor{Started: func(_ context.Context, started *event.CommandStartedEvent) {
		if started.CommandName == "update" {
			commands <- append(bson.Raw(nil), started.Command...)
		}
	}}
	db, md := newMockedDB(t, monitor)
	md.AddResponses(updateResponse(1))

	repo := mongo.NewDeviceRepo(db)
	require.NoError(t, repo.SetConnectionInstance(context.Background(), "guid1", "console-1"))

	updates, err := (<-commands).Lookup("updates").Array().Values()
	require.NoError(t, err)
	require.Len(t, updates, 1)
	update := updates[0].Document()
	require.Equal(t, "guid1", update.Lookup("q").Document().Lookup("guid").StringValue())
	fields := update.Lookup("u").Document().Lookup("$set").Document()
	require.Equal(t, "console-1", fields.Lookup("mpsinstance").StringValue())
	require.True(t, fields.Lookup("connectionstatus").Boolean())
}

func TestDeviceRepo_SetConnectionInstanceMissingDevice(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)
	md.AddResponses(updateResponse(0))

	repo := mongo.NewDeviceRepo(db)

	require.Error(t, repo.SetConnectionInstance(context.Background(), "missing-device", "console-1"))
}

func TestDeviceRepo_ClearConnectionInstance(t *testing.T) {
	t.Parallel()

	commands := make(chan bson.Raw, 1)
	monitor := &event.CommandMonitor{Started: func(_ context.Context, started *event.CommandStartedEvent) {
		if started.CommandName == "update" {
			commands <- append(bson.Raw(nil), started.Command...)
		}
	}}
	db, md := newMockedDB(t, monitor)
	md.AddResponses(updateResponse(1))

	repo := mongo.NewDeviceRepo(db)
	require.NoError(t, repo.ClearConnectionInstance(context.Background(), "guid1", "console-1"))

	updates, err := (<-commands).Lookup("updates").Array().Values()
	require.NoError(t, err)
	require.Len(t, updates, 1)
	update := updates[0].Document()
	filter := update.Lookup("q").Document()
	require.Equal(t, "guid1", filter.Lookup("guid").StringValue())
	require.Equal(t, "console-1", filter.Lookup("mpsinstance").StringValue())
	fields := update.Lookup("u").Document().Lookup("$set").Document()
	require.Equal(t, bson.TypeNull, fields.Lookup("mpsinstance").Type)
	require.False(t, fields.Lookup("connectionstatus").Boolean())
}

func TestDeviceRepo_ClearInstanceStatus(t *testing.T) {
	t.Parallel()

	commands := make(chan bson.Raw, 1)
	monitor := &event.CommandMonitor{Started: func(_ context.Context, started *event.CommandStartedEvent) {
		if started.CommandName == "update" {
			commands <- append(bson.Raw(nil), started.Command...)
		}
	}}
	db, md := newMockedDB(t, monitor)
	md.AddResponses(updateResponse(2))

	repo := mongo.NewDeviceRepo(db)
	require.NoError(t, repo.ClearInstanceStatus(context.Background(), "console-1"))

	updates, err := (<-commands).Lookup("updates").Array().Values()
	require.NoError(t, err)
	require.Len(t, updates, 1)
	update := updates[0].Document()
	require.Equal(t, "console-1", update.Lookup("q").Document().Lookup("mpsinstance").StringValue())
	require.True(t, update.Lookup("multi").Boolean())
	fields := update.Lookup("u").Document().Lookup("$set").Document()
	require.Equal(t, bson.TypeNull, fields.Lookup("mpsinstance").Type)
	require.False(t, fields.Lookup("connectionstatus").Boolean())
}

func TestDeviceRepo_ConnectionInstanceErrors(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)
	repo := mongo.NewDeviceRepo(db)
	require.Error(t, repo.SetConnectionInstance(context.Background(), "bad guid", "console-1"))
	require.Error(t, repo.ClearConnectionInstance(context.Background(), "bad guid", "console-1"))

	md.AddResponses(commandErrorResponse(), commandErrorResponse(), commandErrorResponse())
	require.Error(t, repo.SetConnectionInstance(context.Background(), "guid1", "console-1"))
	require.Error(t, repo.ClearConnectionInstance(context.Background(), "guid1", "console-1"))
	require.Error(t, repo.ClearInstanceStatus(context.Background(), "console-1"))
}
