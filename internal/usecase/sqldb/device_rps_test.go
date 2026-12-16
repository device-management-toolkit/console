package sqldb_test

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migratesqlite "github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/usecase/sqldb"
)

// setupMigratedDB returns an in-memory sqlite DB with every migration in
// internal/app/migrations applied, the same files the app embeds and runs.
func setupMigratedDB(t *testing.T) *sql.DB {
	t.Helper()

	dbConn, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)

	// Each pooled connection to :memory: is its own database; keep one.
	dbConn.SetMaxOpenConns(1)

	t.Cleanup(func() { _ = dbConn.Close() })

	source, err := iofs.New(os.DirFS("../../app/migrations"), ".")
	require.NoError(t, err)

	driver, err := migratesqlite.WithInstance(dbConn, &migratesqlite.Config{})
	require.NoError(t, err)

	m, err := migrate.NewWithInstance("iofs", source, "console", driver)
	require.NoError(t, err)

	// m.Close is not called: it would close dbConn.
	require.NoError(t, m.Up())

	return dbConn
}

func TestMigrationsAddRPSColumns(t *testing.T) {
	t.Parallel()

	dbConn := setupMigratedDB(t)

	rows, err := dbConn.QueryContext(context.Background(), `SELECT name, type, "notnull", dflt_value FROM pragma_table_info('devices')`)
	require.NoError(t, err)

	defer rows.Close()

	type column struct {
		typ     string
		notNull bool
		dflt    sql.NullString
	}

	columns := map[string]column{}

	for rows.Next() {
		var (
			name string
			c    column
		)

		require.NoError(t, rows.Scan(&name, &c.typ, &c.notNull, &c.dflt))

		columns[name] = c
	}

	require.NoError(t, rows.Err())

	for _, name := range []string{"pendingpassword", "pendingmebxpassword", "tlsissuedcert"} {
		c, ok := columns[name]
		require.True(t, ok, "column %s missing", name)
		assert.Equal(t, "TEXT", c.typ, name)
		assert.False(t, c.notNull, name)
		assert.False(t, c.dflt.Valid, name)
	}
}

func TestDeviceWritesLeaveRPSColumnsUntouched(t *testing.T) {
	t.Parallel()

	dbConn := setupMigratedDB(t)
	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))
	ctx := context.Background()

	device := &entity.Device{
		GUID:     "guid1",
		Hostname: "hostname1",
		TenantID: "tenant1",
		Password: "password1",
		CertHash: Certhash,
	}

	_, err := repo.Insert(ctx, device)
	require.NoError(t, err)

	var insertedPending, insertedPendingMEBX, insertedCert sql.NullString

	err = dbConn.QueryRowContext(ctx,
		`SELECT pendingpassword, pendingmebxpassword, tlsissuedcert FROM devices WHERE guid = 'guid1'`).
		Scan(&insertedPending, &insertedPendingMEBX, &insertedCert)
	require.NoError(t, err)

	assert.False(t, insertedPending.Valid, "pendingpassword")
	assert.False(t, insertedPendingMEBX.Valid, "pendingmebxpassword")
	assert.False(t, insertedCert.Valid, "tlsissuedcert")

	_, err = dbConn.ExecContext(ctx,
		`UPDATE devices SET pendingpassword = 'p1', pendingmebxpassword = 'p2', tlsissuedcert = 'cert' WHERE guid = 'guid1'`)
	require.NoError(t, err)

	device.Hostname = "hostname2"

	updated, err := repo.Update(ctx, device)
	require.NoError(t, err)
	require.True(t, updated)

	var hostname string

	var pending, pendingMEBX, cert sql.NullString

	err = dbConn.QueryRowContext(ctx,
		`SELECT hostname, pendingpassword, pendingmebxpassword, tlsissuedcert FROM devices WHERE guid = 'guid1'`).
		Scan(&hostname, &pending, &pendingMEBX, &cert)
	require.NoError(t, err)

	assert.Equal(t, "hostname2", hostname)
	assert.Equal(t, sql.NullString{String: "p1", Valid: true}, pending)
	assert.Equal(t, sql.NullString{String: "p2", Valid: true}, pendingMEBX)
	assert.Equal(t, sql.NullString{String: "cert", Valid: true}, cert)
}

// The proxy config tables exist for RPS, whose profile query joins them when it
// shares this database. Console does not read or write them.
func TestMigrationsAddProxyConfigTables(t *testing.T) {
	t.Parallel()

	dbConn := setupMigratedDB(t)

	tableColumns := func(table string) []string {
		rows, err := dbConn.QueryContext(context.Background(), `SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
		require.NoError(t, err)

		defer rows.Close()

		var names []string

		for rows.Next() {
			var name string

			require.NoError(t, rows.Scan(&name))

			names = append(names, name)
		}

		require.NoError(t, rows.Err())

		return names
	}

	assert.Equal(t,
		[]string{"proxy_config_name", "address", "info_format", "port", "network_dns_suffix", "creation_date", "tenant_id"},
		tableColumns("proxyconfigs"))
	assert.Equal(t,
		[]string{"proxy_config_name", "profile_name", "priority", "creation_date", "created_by", "tenant_id"},
		tableColumns("profiles_proxyconfigs"))

	// The join RPS's profile read makes runs and finds no proxy for a profile.
	_, err := dbConn.ExecContext(context.Background(), `INSERT INTO profiles (profile_name, activation, generate_random_password, generate_random_mebx_password, dhcp_enabled, tenant_id, ider_enabled, kvm_enabled, sol_enabled, ip_sync_enabled, local_wifi_sync_enabled) VALUES ('p1', 'ccmactivate', 0, 0, 1, 't1', 1, 1, 1, 1, 0)`)
	require.NoError(t, err)

	var links int

	err = dbConn.QueryRowContext(context.Background(), `SELECT COUNT(pc.proxy_config_name) FROM profiles p LEFT JOIN profiles_proxyconfigs pc ON pc.profile_name = p.profile_name AND pc.tenant_id = p.tenant_id WHERE p.profile_name = 'p1' AND p.tenant_id = 't1'`).Scan(&links)
	require.NoError(t, err)
	assert.Equal(t, 0, links)
}

// A deleted device keeps none of the state RPS stored for it, and a restored
// one starts without it: the pending passwords and the issued TLS certificate
// belong to the activation that the delete ended.
func TestSoftDeleteAndRestoreClearRPSColumns(t *testing.T) {
	t.Parallel()

	dbConn := setupMigratedDB(t)
	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))
	ctx := context.Background()

	device := &entity.Device{GUID: "guid1", Hostname: "hostname1", TenantID: "tenant1", Password: "password1", CertHash: Certhash, ID: "id1", CreatedDate: "2026-01-01T00:00:00Z"}

	_, err := repo.Insert(ctx, device)
	require.NoError(t, err)

	setRPSColumns := func() {
		_, err := dbConn.ExecContext(ctx,
			`UPDATE devices SET pendingpassword = 'p1', pendingmebxpassword = 'p2', tlsissuedcert = 'cert' WHERE guid = 'guid1'`)
		require.NoError(t, err)
	}

	requireRPSColumnsCleared := func(when string) {
		var pending, pendingMEBX, cert sql.NullString

		err := dbConn.QueryRowContext(ctx,
			`SELECT pendingpassword, pendingmebxpassword, tlsissuedcert FROM devices WHERE guid = 'guid1'`).
			Scan(&pending, &pendingMEBX, &cert)
		require.NoError(t, err)

		assert.False(t, pending.Valid, "pendingpassword %s", when)
		assert.False(t, pendingMEBX.Valid, "pendingmebxpassword %s", when)
		assert.False(t, cert.Valid, "tlsissuedcert %s", when)
	}

	setRPSColumns()

	deleted, err := repo.SoftDelete(ctx, "guid1", "tenant1")
	require.NoError(t, err)
	require.True(t, deleted)
	requireRPSColumnsCleared("after soft delete")

	// A writer that put them back on the deleted row does not survive a restore.
	setRPSColumns()

	restored, err := repo.Restore(ctx, device)
	require.NoError(t, err)
	require.True(t, restored)
	requireRPSColumnsCleared("after restore")
}
