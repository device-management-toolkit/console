package mongo_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"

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

	db, md := newMockedDB(t)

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
}

// List counts the matching devices, then reads the page.
func TestDeviceRepo_List(t *testing.T) {
	t.Parallel()

	db, md := newMockedDB(t)

	md.AddResponses(
		findResponse("testdb."+mongo.CollectionDevices, bson.D{{Key: "n", Value: int64(7)}}),
		findResponse("testdb."+mongo.CollectionDevices, bson.D{{Key: "guid", Value: "g1"}, {Key: "tenantid", Value: "t1"}}),
	)

	repo := mongo.NewDeviceRepo(db)

	rows, count, err := repo.List(context.Background(), "t1", entity.DeviceListQuery{
		Top: 1, State: entity.DeviceStateActivated, Tags: []string{"lab"},
	})
	require.NoError(t, err)
	require.Equal(t, 7, count)
	require.Len(t, rows, 1)
	require.Equal(t, "g1", rows[0].GUID)
}

func TestDeviceRepo_List_InvalidTenant(t *testing.T) {
	t.Parallel()

	db, _ := newMockedDB(t)

	repo := mongo.NewDeviceRepo(db)

	rows, count, err := repo.List(context.Background(), "bad tenant!", entity.DeviceListQuery{})
	require.NoError(t, err)
	require.Empty(t, rows)
	require.Zero(t, count)
}
