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

	rows, err := repo.Get(context.Background(), 10, 0, "t1")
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

	rows, err := repo.GetActivated(context.Background(), 10, 0, "t1")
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

	rows, err := repo.GetDiscovered(context.Background(), 10, 0, "t1")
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

	rows, err := repo.GetActivated(context.Background(), 10, 0, "bad tenant!")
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

	rows, err := repo.GetByTags(context.Background(), []string{"lab"}, "OR", 10, 0, "t1")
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

	rows, err := repo.GetByTags(context.Background(), []string{"lab", "gpu"}, "AND", 10, 0, "t1")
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

func TestDeviceRepo_UpdateFieldsConnectionFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		fields        map[string]bool
		includeOwner  bool
		includeStatus bool
	}{
		{name: "omitted", fields: map[string]bool{"hostname": true}},
		{name: "explicit owner", fields: map[string]bool{"mpsinstance": true}, includeOwner: true},
		{name: "explicit status", fields: map[string]bool{"connectionstatus": true}, includeStatus: true},
		{name: "full update", includeOwner: true, includeStatus: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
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
			updated, err := repo.UpdateFields(context.Background(), &entity.Device{GUID: "g1", TenantID: "t1"}, test.fields)
			require.NoError(t, err)
			require.True(t, updated)

			updates, err := (<-commands).Lookup("updates").Array().Values()
			require.NoError(t, err)
			require.Len(t, updates, 1)
			set := updates[0].Document().Lookup("u").Document().Lookup("$set").Document()
			owner, ownerErr := set.LookupErr("mpsinstance")
			status, statusErr := set.LookupErr("connectionstatus")

			if test.includeOwner {
				require.NoError(t, ownerErr)
				require.Equal(t, "", owner.StringValue())
			} else {
				require.Error(t, ownerErr)
			}

			if test.includeStatus {
				require.NoError(t, statusErr)
				require.False(t, status.Boolean())
			} else {
				require.Error(t, statusErr)
			}
		})
	}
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

func TestDeviceRepo_CertificateUpdatePreservesLifecycleCommand(t *testing.T) {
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
	certHash := "new-cert"
	device := &entity.Device{
		GUID:             "guid1",
		TenantID:         "tenant1",
		MPSInstance:      "console-old",
		ConnectionStatus: false,
		CertHash:         &certHash,
	}

	updated, err := repo.UpdateFields(context.Background(), device, map[string]bool{"certhash": true})
	require.NoError(t, err)
	require.True(t, updated)

	updates, err := (<-commands).Lookup("updates").Array().Values()
	require.NoError(t, err)
	require.Len(t, updates, 1)
	set := updates[0].Document().Lookup("u").Document().Lookup("$set").Document()
	require.Equal(t, "new-cert", set.Lookup("certhash").StringValue())
	_, ownerErr := set.LookupErr("mpsinstance")
	_, statusErr := set.LookupErr("connectionstatus")

	require.Error(t, ownerErr)
	require.Error(t, statusErr)
}
