package sqldb_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/usecase/sqldb"
	"github.com/device-management-toolkit/console/pkg/db"
	"github.com/device-management-toolkit/console/pkg/logger"
)

// setupBackfillTable has only the columns the backfill reads or writes, plus
// isdeleted so a soft-deleted row can be covered.
func setupBackfillTable(t *testing.T) *db.SQL {
	t.Helper()

	pool, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	_, err = pool.ExecContext(context.Background(), `
		CREATE TABLE devices (
			guid TEXT PRIMARY KEY,
			tenantid TEXT NOT NULL,
			id TEXT NOT NULL DEFAULT '',
			createddate TEXT NOT NULL DEFAULT '',
			isdeleted BOOLEAN NOT NULL DEFAULT FALSE
		);
		CREATE UNIQUE INDEX idx_devices_id ON devices (id) WHERE id <> '';
		INSERT INTO devices (guid, tenantid, id, isdeleted) VALUES
			('legacy-1', 'tenant1', '', FALSE),
			('legacy-2', 'tenant2', '', FALSE),
			('legacy-deleted', 'tenant1', '', TRUE),
			('current', 'tenant1', 'existing-id', FALSE);
	`)
	require.NoError(t, err)

	return &db.SQL{
		Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
		Pool:       pool,
		IsEmbedded: true,
	}
}

func deviceIDs(t *testing.T, database *db.SQL) map[string]string {
	t.Helper()

	rows, err := database.Pool.QueryContext(context.Background(), "SELECT guid, id, createddate FROM devices")
	require.NoError(t, err)

	defer rows.Close()

	ids := map[string]string{}

	for rows.Next() {
		var guid, id, created string

		require.NoError(t, rows.Scan(&guid, &id, &created))
		require.Empty(t, created, "createddate stays empty")

		ids[guid] = id
	}

	require.NoError(t, rows.Err())

	return ids
}

func TestBackfillDeviceIDs(t *testing.T) {
	t.Parallel()

	database := setupBackfillTable(t)

	// The first run logs how many devices it filled; the second logs nothing.
	log := mocks.NewMockLogger(gomock.NewController(t))
	log.EXPECT().Info("device id backfill: 3 device(s) given an id").Times(1)

	require.NoError(t, sqldb.BackfillDeviceIDs(context.Background(), database, log))

	first := deviceIDs(t, database)
	require.Equal(t, "existing-id", first["current"], "an existing id is kept")

	seen := map[string]bool{}

	for _, guid := range []string{"legacy-1", "legacy-2", "legacy-deleted"} {
		_, err := uuid.Parse(first[guid])
		require.NoError(t, err, "%s gets a UUID", guid)
		require.False(t, seen[first[guid]], "ids are unique")

		seen[first[guid]] = true
	}

	// A second run changes nothing.
	require.NoError(t, sqldb.BackfillDeviceIDs(context.Background(), database, log))
	require.Equal(t, first, deviceIDs(t, database))
}

// More devices than one batch holds are all filled.
func TestBackfillDeviceIDs_SeveralBatches(t *testing.T) {
	t.Parallel()

	database := setupBackfillTable(t)

	// 3 legacy rows are already there.
	for i := range 1200 {
		_, err := database.Pool.ExecContext(context.Background(),
			"INSERT INTO devices (guid, tenantid, id) VALUES (?, '', '')", fmt.Sprintf("bulk-%d", i))
		require.NoError(t, err)
	}

	log := mocks.NewMockLogger(gomock.NewController(t))
	log.EXPECT().Info("device id backfill: 1203 device(s) given an id").Times(1)

	require.NoError(t, sqldb.BackfillDeviceIDs(context.Background(), database, log))

	for guid, id := range deviceIDs(t, database) {
		require.NotEmpty(t, id, guid)
	}
}

// A failed update reports how many devices still have no id.
func TestBackfillDeviceIDs_ReportsRemaining(t *testing.T) {
	t.Parallel()

	database := setupBackfillTable(t)

	_, err := database.Pool.ExecContext(context.Background(),
		"CREATE TRIGGER no_update BEFORE UPDATE ON devices BEGIN SELECT RAISE(ABORT, 'update refused'); END")
	require.NoError(t, err)

	err = sqldb.BackfillDeviceIDs(context.Background(), database, logger.New("error"))
	require.ErrorContains(t, err, "3 device(s) still without an id")
	require.ErrorContains(t, err, "update refused")
}

func TestBackfillDeviceIDs_DatabaseError(t *testing.T) {
	t.Parallel()

	database := setupBackfillTable(t)
	require.NoError(t, database.Pool.Close())

	err := sqldb.BackfillDeviceIDs(context.Background(), database, logger.New("error"))
	require.ErrorContains(t, err, "sqldb.BackfillDeviceIDs")
}
