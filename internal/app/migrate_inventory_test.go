package app

import (
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/golang-migrate/migrate/v4/source"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/config"
)

func TestInitSQLiteBackfillsDeviceInventory(t *testing.T) {
	tempRoot := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tempRoot)
	t.Setenv("HOME", tempRoot)
	t.Setenv("APPDATA", tempRoot)

	configHome, err := os.UserConfigDir()
	require.NoError(t, err)

	relative, err := filepath.Rel(tempRoot, configHome)
	require.NoError(t, err)
	require.True(t, filepath.IsLocal(relative), "config directory must be inside the test directory: %s", configHome)
	require.NoError(t, os.MkdirAll(configHome, 0o700))

	cfg := &config.Config{}
	cfg.Provider = ProviderSQLite

	require.NoError(t, Init(cfg))

	pool, err := sql.Open("sqlite", filepath.Join(configHome, "device-management-toolkit", "console.db"))
	require.NoError(t, err)

	defer pool.Close()

	_, err = pool.ExecContext(t.Context(), `
		INSERT INTO devices (guid, tenantid, hostname, deviceinfo, connectionstatus, usetls, allowselfsigned)
		VALUES ('legacy', '', 'Lab PC', '{"fwSku":"8","osName":"Linux","lmsInstalled":false}', false, false, false)
	`)
	require.NoError(t, err)

	require.NoError(t, Init(cfg))

	var (
		sku, osName, hostname string
		lms                   bool
	)

	row := pool.QueryRowContext(t.Context(), "SELECT skutype, os, sorthostname, lmsinstalled FROM devices WHERE guid = 'legacy'")
	require.NoError(t, row.Scan(&sku, &osName, &hostname, &lms))
	require.Equal(t, "vpro", sku)
	require.Equal(t, "linux", osName)
	require.Equal(t, "lab pc", hostname)
	require.False(t, lms)
}

func TestDeviceInventoryMigrationUsesBackendSortCollations(t *testing.T) {
	t.Parallel()

	sqlite, err := sqlMigrations(false)
	require.NoError(t, err)

	postgres, err := sqlMigrations(true)
	require.NoError(t, err)

	for _, test := range []struct {
		name      string
		driver    source.Driver
		collation string
	}{
		{"sqlite", sqlite, "/* inventory sort collation */"},
		{"postgres", postgres, `COLLATE "C"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			reader, _, err := test.driver.ReadUp(deviceInventoryMigrationVersion)
			require.NoError(t, err)

			defer reader.Close()

			script, err := io.ReadAll(reader)
			require.NoError(t, err)

			for _, column := range []string{"skutype", "fwversionsort", "activationtype"} {
				require.Contains(t, string(script), "(tenantid, "+column+" "+test.collation+", guid "+test.collation+")")
			}
		})
	}
}

func TestDeviceInventoryBackfillUsesPendingIndex(t *testing.T) {
	t.Parallel()

	pool, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)

	defer pool.Close()

	_, err = pool.ExecContext(t.Context(), "CREATE TABLE devices (guid TEXT PRIMARY KEY, tenantid TEXT, deviceinfo TEXT)")
	require.NoError(t, err)

	up, err := content.ReadFile("migrations/20261127000000_device_inventory.up.sql")
	require.NoError(t, err)

	_, err = pool.ExecContext(t.Context(), string(up))
	require.NoError(t, err)

	var (
		id, parent, unused int
		plan               string
	)

	row := pool.QueryRowContext(t.Context(), `
		EXPLAIN QUERY PLAN SELECT guid, deviceinfo FROM devices WHERE skutype IS NULL LIMIT 500
	`)
	require.NoError(t, row.Scan(&id, &parent, &unused, &plan))
	require.Contains(t, plan, "USING INDEX devices_inventory_pending_idx")

	down, err := content.ReadFile("migrations/20261127000000_device_inventory.down.sql")
	require.NoError(t, err)

	_, err = pool.ExecContext(t.Context(), string(down))
	require.NoError(t, err)

	var remaining int

	row = pool.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE name = 'devices_inventory_pending_idx'")
	require.NoError(t, row.Scan(&remaining))
	require.Zero(t, remaining)
}
