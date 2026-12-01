package app

import (
	"database/sql"
	"io"
	"path/filepath"
	"testing"

	"github.com/golang-migrate/migrate/v4/source"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/config"
)

func TestInitSQLiteBackfillsDeviceInventory(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)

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
		sku, os, hostname string
		lms               bool
	)

	row := pool.QueryRowContext(t.Context(), "SELECT skutype, os, sorthostname, lmsinstalled FROM devices WHERE guid = 'legacy'")
	require.NoError(t, row.Scan(&sku, &os, &hostname, &lms))
	require.Equal(t, "vpro", sku)
	require.Equal(t, "linux", os)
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
