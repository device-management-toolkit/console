package sqldb_test

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/Masterminds/squirrel"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/usecase/sqldb"
	"github.com/device-management-toolkit/console/pkg/db"
	"github.com/device-management-toolkit/console/pkg/logger"
)

func TestDeviceRepoListDevices(t *testing.T) {
	t.Parallel()

	for _, provider := range []string{"sqlite", "postgres"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			testDeviceRepoListDevices(t, provider)
		})
	}
}

func testDeviceRepoListDevices(t *testing.T, provider string) {
	t.Helper()

	var pool *sql.DB

	embedded := provider == "sqlite"
	if embedded {
		pool = setupDeviceTable(t)
	} else {
		url := os.Getenv("TEST_POSTGRES_URL")
		if url == "" {
			t.Skip("set TEST_POSTGRES_URL to run Postgres repository tests")
		}

		var err error

		pool, err = sql.Open("pgx", url)
		require.NoError(t, err)
		pool.SetMaxOpenConns(1)
	}

	t.Cleanup(func() { require.NoError(t, pool.Close()) })

	ctx := context.Background()
	if !embedded {
		_, err := pool.ExecContext(ctx, `CREATE TEMP TABLE devices (
			guid TEXT, tenantid TEXT, hostname TEXT, deviceinfo TEXT, tags TEXT,
			mpsinstance TEXT, connectionstatus BOOLEAN, mpsusername TEXT, friendlyname TEXT,
			dnssuffix TEXT, username TEXT, password TEXT, usetls BOOLEAN, allowselfsigned BOOLEAN,
			certhash TEXT, discovered BOOLEAN
		)`)
		require.NoError(t, err)
	}

	insert := `INSERT INTO devices (guid, tenantid, hostname, deviceinfo) VALUES (?, ?, ?, ?)`
	if !embedded {
		insert = `INSERT INTO devices (guid, tenantid, hostname, deviceinfo) VALUES ($1, $2, $3, $4)`
	}

	for _, fixture := range []struct{ guid, tenant, version string }{
		{"a", "tenant-1", "9.5"}, {"b", "tenant-1", "16.1"}, {"c", "tenant-01", "20.0"}, {"d", "tenant-1", "16.10"},
	} {
		_, err := pool.ExecContext(ctx, insert,
			fixture.guid, fixture.tenant, fixture.guid, `{"fwSku":"8","osDistro":"Äpfel Ubuntu","currentMode":"Admin Control Mode","lmsInstalled":false,"fwVersion":"`+fixture.version+`"}`)
		require.NoError(t, err)
	}

	for _, fixture := range []struct{ guid, info string }{
		{"malformed", "{"},
		{"unicode", `{"osDistro":"\u0000"}`},
		{"huge-number", `{"value":1e1000000}`},
		{"unknown-lms", `{"osDistro":"Ubuntu"}`},
	} {
		_, err := pool.ExecContext(ctx, insert, fixture.guid, "tenant-1", fixture.guid, fixture.info)
		require.NoError(t, err)
	}

	repo := sqldb.NewDeviceRepo(&db.SQL{Pool: pool, Builder: squirrel.StatementBuilder.PlaceholderFormat(squirrel.Dollar), IsEmbedded: embedded}, logger.New("error"))
	query := entity.DeviceListQuery{
		Top: 1, Skip: 1, Count: true,
		Filter: &entity.DeviceFilter{Field: entity.DeviceOS, Operator: "contains", Value: "äpfel"},
		Order:  []entity.DeviceSort{{Field: entity.DeviceAMTVersion}},
	}
	devices, count, err := repo.ListDevices(ctx, "tenant-1", query)
	require.NoError(t, err)
	require.Equal(t, 3, count)
	require.Len(t, devices, 1)
	require.Equal(t, "b", devices[0].GUID)

	query.Top = 0
	devices, count, err = repo.ListDevices(ctx, "tenant-1", query)
	require.NoError(t, err)
	require.Empty(t, devices)
	require.Equal(t, 3, count)

	query.Top, query.Skip = 10, 0
	query.Filter = &entity.DeviceFilter{Operator: "and", Children: []*entity.DeviceFilter{
		{Field: entity.DeviceSKU, Operator: "eq", Value: "vpro"},
		{Field: entity.DeviceMode, Operator: "eq", Value: "acm"},
		{Field: entity.DeviceLMS, Operator: "eq", Value: "false"},
	}}
	query.Order = []entity.DeviceSort{{Field: entity.DeviceAMTVersion, Descending: true}}
	devices, count, err = repo.ListDevices(ctx, "tenant-1", query)
	require.NoError(t, err)
	require.Equal(t, 3, count)
	require.Equal(t, []string{"d", "b", "a"}, []string{devices[0].GUID, devices[1].GUID, devices[2].GUID})

	query.Filter = nil
	query.Order = []entity.DeviceSort{{Field: "hostname"}}
	devices, count, err = repo.ListDevices(ctx, "tenant-1", query)
	require.NoError(t, err)
	require.Equal(t, 7, count)
	require.Len(t, devices, 7)
}
