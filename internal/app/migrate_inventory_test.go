package app

import (
	"database/sql"
	"path/filepath"
	"testing"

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
