package sqldb_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/Masterminds/squirrel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	"github.com/device-management-toolkit/console/internal/usecase/sqldb"
	"github.com/device-management-toolkit/console/pkg/db"
)

var (
	crthash  = "certhash"
	Certhash = &crthash
)

// setupDeviceTable creates an in-memory sqlite DB with the devices schema used in tests.
func setupDeviceTable(t *testing.T) *sql.DB {
	t.Helper()

	dbConn, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)

	_, err = dbConn.ExecContext(
		context.Background(), `
		CREATE TABLE devices (
			guid TEXT PRIMARY KEY,
			hostname TEXT NOT NULL DEFAULT '',
			tags TEXT NOT NULL DEFAULT '',
			mpsinstance TEXT NOT NULL DEFAULT '',
			connectionstatus BOOLEAN NOT NULL DEFAULT FALSE,
			mpsusername TEXT NOT NULL DEFAULT '',
			tenantid TEXT NOT NULL,
			friendlyname TEXT NOT NULL DEFAULT '',
			dnssuffix TEXT NOT NULL DEFAULT '',
			deviceinfo TEXT NOT NULL DEFAULT '',
			username TEXT NOT NULL DEFAULT '',
			password TEXT NOT NULL DEFAULT '',
			mpspassword TEXT,
			mebxpassword TEXT,
			usetls BOOLEAN NOT NULL DEFAULT FALSE,
			allowselfsigned BOOLEAN NOT NULL DEFAULT FALSE,
			certhash TEXT NOT NULL DEFAULT '',
			currentmode TEXT,
			discovered BOOLEAN,
			lastconnected TEXT,
			lastdisconnected TEXT,
			lastseen TEXT,
			id TEXT NOT NULL DEFAULT '',
			createddate TEXT NOT NULL DEFAULT '',
			lastupdated TEXT NOT NULL DEFAULT '',
			producttype TEXT NOT NULL DEFAULT '',
			connectiontype TEXT NOT NULL DEFAULT '',
			isdeleted BOOLEAN NOT NULL DEFAULT FALSE,
			deleteddate TEXT NOT NULL DEFAULT '',
			pendingpassword TEXT,
			pendingmebxpassword TEXT,
			tlsissuedcert TEXT
		);
	`,
	)
	require.NoError(t, err)

	return dbConn
}

// assertDeviceResults does a shallow check on device slice equality (len + type).
func assertDeviceResults(t *testing.T, expected, actual []entity.Device) {
	t.Helper()

	if len(actual) != len(expected) {
		t.Fatalf("Expected %d devices, got %d", len(expected), len(actual))
	}

	for i := range expected {
		assert.IsType(t, expected[i], actual[i], "Device at index %d type mismatch", i)
	}
}

func TestDeviceRepo_GetCount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		setup    func(dbConn *sql.DB)
		tenantID string
		expected int
		err      error
	}{
		{
			name: "Successful count",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", true, false)
				require.NoError(t, err)
			},
			tenantID: "tenant1",
			expected: 1,
			err:      nil,
		},
		{
			name:     "No devices found",
			setup:    func(_ *sql.DB) {},
			tenantID: "tenant2",
			expected: 0,
			err:      nil,
		},
		{
			name:     QueryExecutionErrorTestName,
			setup:    func(_ *sql.DB) {},
			tenantID: "tenant1",
			expected: 0,
			err:      &repoerrors.DatabaseError{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn := setupDeviceTable(t)
			defer dbConn.Close()

			tc.setup(dbConn)

			sqlConfig := CreateSQLConfig(dbConn, tc.name == QueryExecutionErrorTestName)

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			count, err := repo.GetCount(context.Background(), tc.tenantID)

			if err == nil && tc.err != nil {
				t.Errorf("Expected error of type %T, got nil", tc.err)
			} else if err != nil {
				var dbErr repoerrors.DatabaseError
				if !errors.As(err, &dbErr) {
					t.Errorf("Expected error of type %T, got %T", tc.err, err)
				}
			}

			if count != tc.expected {
				t.Errorf("Expected count %d, got %d", tc.expected, count)
			}
		})
	}
}

func checkDeviceError(t *testing.T, err, expectedErr error) {
	t.Helper()

	if err == nil && expectedErr != nil {
		t.Errorf("Expected error of type %T, got nil", expectedErr)
	} else if err != nil {
		if expectedErr == nil {
			t.Errorf("Expected no error, got %T", err)

			return
		}

		expectedErrorType := reflect.TypeOf(expectedErr)
		actualErrorType := reflect.TypeOf(err)

		if expectedErrorType != actualErrorType {
			t.Errorf("Expected error of type %T, got %T", expectedErr, err)
		}
	}
}

func TestDeviceRepo_Get(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		setup    func(dbConn *sql.DB)
		top      int
		skip     int
		tenantID string
		expected []entity.Device
		err      error
	}{
		{
			name: "Successful query",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", true, false, Certhash)
				require.NoError(t, err)
			},
			top:      10,
			skip:     0,
			tenantID: "tenant1",
			expected: []entity.Device{
				{
					GUID:             "guid1",
					Hostname:         "hostname1",
					Tags:             "tag1",
					MPSInstance:      "mpsinstance1",
					ConnectionStatus: true,
					MPSUsername:      "mpsusername1",
					TenantID:         "tenant1",
					FriendlyName:     "friendlyname1",
					DNSSuffix:        "dnssuffix1",
					DeviceInfo:       "deviceinfo1",
					Username:         "username1",
					Password:         "password1",
					UseTLS:           true,
					AllowSelfSigned:  false,
					CertHash:         Certhash,
				},
			},
			err: nil,
		},
		{
			name:     "No devices found",
			setup:    func(_ *sql.DB) {},
			top:      10,
			skip:     0,
			tenantID: "tenant2",
			expected: []entity.Device{},
			err:      nil,
		},
		{
			name:     QueryExecutionErrorTestName,
			setup:    func(_ *sql.DB) {},
			top:      10,
			skip:     0,
			tenantID: "tenant1",
			expected: nil,
			err:      repoerrors.DatabaseError{},
		},
		{
			name: "Rows scan error",
			setup: func(dbConn *sql.DB) {
				_, _ = dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", "not-a-bool", false, Certhash)
			},
			top:      10,
			skip:     0,
			tenantID: "tenant1",
			expected: nil,
			err:      repoerrors.DatabaseError{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn := setupDeviceTable(t)
			defer dbConn.Close()

			tc.setup(dbConn)

			sqlConfig := CreateSQLConfig(dbConn, tc.name == QueryExecutionErrorTestName)

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			devices, err := repo.Get(context.Background(), tc.top, tc.skip, entity.DeviceOrderBy{}, tc.tenantID)

			checkDeviceError(t, err, tc.err)

			assertDeviceResults(t, tc.expected, devices)
		})
	}
}

func TestDeviceRepo_GetByID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		setup    func(dbConn *sql.DB)
		guid     string
		tenantID string
		expected *entity.Device
		err      error
	}{
		{
			name: "Successful query",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, mpspassword, mebxpassword, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", "mpspassword1", "mebxpassword1", true, false, Certhash)
				require.NoError(t, err)
			},
			guid:     "guid1",
			tenantID: "tenant1",
			expected: &entity.Device{
				GUID:             "guid1",
				Hostname:         "hostname1",
				Tags:             "tag1",
				MPSInstance:      "mpsinstance1",
				ConnectionStatus: true,
				MPSUsername:      "mpsusername1",
				TenantID:         "tenant1",
				FriendlyName:     "friendlyname1",
				DNSSuffix:        "dnssuffix1",
				DeviceInfo:       "deviceinfo1",
				Username:         "username1",
				Password:         "password1",
				MPSPassword:      StringPtr("mpspassword1"),
				MEBXPassword:     StringPtr("mebxpassword1"),
				UseTLS:           true,
				AllowSelfSigned:  false,
				CertHash:         Certhash,
			},
			err: nil,
		},
		{
			name: "Duplicate rows for same guid and tenant",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `DROP TABLE devices`)
				require.NoError(t, err)

				_, err = dbConn.ExecContext(
					context.Background(), `
					CREATE TABLE devices (
						guid TEXT NOT NULL,
						hostname TEXT NOT NULL DEFAULT '',
						tags TEXT NOT NULL DEFAULT '',
						mpsinstance TEXT NOT NULL DEFAULT '',
						connectionstatus BOOLEAN NOT NULL DEFAULT FALSE,
						mpsusername TEXT NOT NULL DEFAULT '',
						tenantid TEXT NOT NULL,
						friendlyname TEXT NOT NULL DEFAULT '',
						dnssuffix TEXT NOT NULL DEFAULT '',
						deviceinfo TEXT NOT NULL DEFAULT '',
						username TEXT NOT NULL DEFAULT '',
						password TEXT NOT NULL DEFAULT '',
						mpspassword TEXT,
						mebxpassword TEXT,
						usetls BOOLEAN NOT NULL DEFAULT FALSE,
						allowselfsigned BOOLEAN NOT NULL DEFAULT FALSE,
						certhash TEXT NOT NULL DEFAULT '',
						lastconnected TEXT,
						lastdisconnected TEXT,
						lastseen TEXT,
						id TEXT NOT NULL DEFAULT '',
						createddate TEXT NOT NULL DEFAULT '',
						lastupdated TEXT NOT NULL DEFAULT '',
						producttype TEXT NOT NULL DEFAULT '',
						connectiontype TEXT NOT NULL DEFAULT '',
						isdeleted BOOLEAN NOT NULL DEFAULT FALSE,
						deleteddate TEXT NOT NULL DEFAULT ''
					);
				`,
				)
				require.NoError(t, err)

				_, err = dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, mpspassword, mebxpassword, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", "mpspassword1", "mebxpassword1", true, false, Certhash)
				require.NoError(t, err)
				_, err = dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, mpspassword, mebxpassword, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname2", "tag2", "mpsinstance2", false, "mpsusername2", "tenant1", "friendlyname2", "dnssuffix2", "deviceinfo2", "username2", "password2", "mpspassword2", "mebxpassword2", false, true, Certhash)
				require.NoError(t, err)
			},
			guid:     "guid1",
			tenantID: "tenant1",
			expected: nil,
			err:      repoerrors.NotUniqueError{},
		},
		{
			name:     "No device found",
			setup:    func(_ *sql.DB) {},
			guid:     "guid2",
			tenantID: "tenant2",
			expected: nil,
			err:      nil,
		},
		{
			name:     QueryExecutionErrorTestName,
			setup:    func(_ *sql.DB) {},
			guid:     "guid1",
			tenantID: "tenant1",
			expected: nil,
			err:      repoerrors.DatabaseError{},
		},
		{
			name: "Rows scan error",
			setup: func(dbConn *sql.DB) {
				_, _ = dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", "not-a-bool", false, Certhash)
			},
			guid:     "guid1",
			tenantID: "tenant1",
			expected: nil,
			err:      repoerrors.DatabaseError{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn := setupDeviceTable(t)
			defer dbConn.Close()

			tc.setup(dbConn)

			sqlConfig := &db.SQL{
				Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
				Pool:       dbConn,
				IsEmbedded: true,
			}

			if tc.name == QueryExecutionErrorTestName {
				sqlConfig.Builder = squirrel.StatementBuilder.PlaceholderFormat(squirrel.AtP)
			}

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			device, err := repo.GetByID(context.Background(), tc.guid, tc.tenantID)

			checkDeviceError(t, err, tc.err)

			if device == nil && tc.expected == nil {
				return
			}

			assert.IsType(t, tc.expected, device)
		})
	}
}

func TestDeviceRepo_GetByGUID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		setup    func(dbConn *sql.DB)
		guid     string
		expected *entity.Device
		err      error
	}{
		{
			name: "Found regardless of tenant",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "acme-corp", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", true, false, Certhash)
				require.NoError(t, err)
			},
			guid:     "guid1",
			expected: &entity.Device{GUID: "guid1", TenantID: "acme-corp"},
			err:      nil,
		},
		{
			name:     "No device found",
			setup:    func(_ *sql.DB) {},
			guid:     "guid2",
			expected: nil,
			err:      nil,
		},
		{
			name:     QueryExecutionErrorTestName,
			setup:    func(_ *sql.DB) {},
			guid:     "guid1",
			expected: nil,
			err:      repoerrors.DatabaseError{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn := setupDeviceTable(t)
			defer dbConn.Close()

			tc.setup(dbConn)

			sqlConfig := &db.SQL{
				Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
				Pool:       dbConn,
				IsEmbedded: true,
			}

			if tc.name == QueryExecutionErrorTestName {
				sqlConfig.Builder = squirrel.StatementBuilder.PlaceholderFormat(squirrel.AtP)
			}

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			device, err := repo.GetByGUID(context.Background(), tc.guid)

			checkDeviceError(t, err, tc.err)

			if tc.expected == nil {
				assert.Nil(t, device)

				return
			}

			require.NotNil(t, device)
			assert.Equal(t, tc.expected.GUID, device.GUID)
			assert.Equal(t, tc.expected.TenantID, device.TenantID)
		})
	}
}

func TestDeviceRepo_GetByGUIDUsesCallerContext(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	t.Cleanup(func() { _ = dbConn.Close() })

	repo := sqldb.NewDeviceRepo(&db.SQL{
		Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
		Pool:       dbConn,
		IsEmbedded: true,
	}, mocks.NewMockLogger(nil))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	device, err := repo.GetByGUID(ctx, "guid1")
	require.Nil(t, device)
	require.Error(t, err)
	require.Contains(t, err.Error(), context.Canceled.Error())
}

// TestDeviceRepo_IdentityColumnsRoundTrip verifies the issue #843 identity
// columns (id, createddate, lastupdated, producttype, connectiontype)
// persist on Insert and read back through GetByID.
func TestDeviceRepo_IdentityColumnsRoundTrip(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	sqlConfig := &db.SQL{
		Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
		Pool:       dbConn,
		IsEmbedded: true,
	}

	repo := sqldb.NewDeviceRepo(sqlConfig, mocks.NewMockLogger(nil))

	certHash := "certhash"
	want := &entity.Device{
		GUID:           "guid-identity",
		TenantID:       "tenant1",
		CertHash:       &certHash,
		ID:             "11111111-2222-3333-4444-555555555555",
		CreatedDate:    "2026-05-26T12:00:00Z",
		ProductType:    "vpro",
		ConnectionType: "CIRA",
		LastUpdated:    "2026-05-26T13:00:00Z",
		Tags:           "identity",
	}

	_, err := repo.Insert(context.Background(), want)
	require.NoError(t, err)

	got, err := repo.GetByID(context.Background(), "guid-identity", "tenant1")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, want.ID, got.ID)
	require.Equal(t, want.CreatedDate, got.CreatedDate)
	require.Equal(t, want.ProductType, got.ProductType)
	require.Equal(t, want.ConnectionType, got.ConnectionType)
	require.Equal(t, want.LastUpdated, got.LastUpdated)

	ctx := context.Background()
	byGUID, err := repo.GetByGUID(ctx, want.GUID)
	require.NoError(t, err)
	require.Equal(t, got, byGUID)

	queries := []func() ([]entity.Device, error){
		func() ([]entity.Device, error) { return repo.Get(ctx, 10, 0, entity.DeviceOrderBy{}, want.TenantID) },
		func() ([]entity.Device, error) {
			return repo.GetActivated(ctx, 10, 0, entity.DeviceOrderBy{}, want.TenantID)
		},
		func() ([]entity.Device, error) { return repo.GetByColumn(ctx, "guid", want.GUID, want.TenantID) },
		func() ([]entity.Device, error) {
			return repo.GetByTags(ctx, []string{"identity"}, "any", 10, 0, entity.DeviceOrderBy{}, want.TenantID)
		},
	}
	for _, query := range queries {
		rows, queryErr := query()
		require.NoError(t, queryErr)
		require.Len(t, rows, 1)
		require.Equal(t, got.ID, rows[0].ID)
		require.Equal(t, got.CreatedDate, rows[0].CreatedDate)
		require.Equal(t, got.LastUpdated, rows[0].LastUpdated)
		require.Equal(t, got.ProductType, rows[0].ProductType)
		require.Equal(t, got.ConnectionType, rows[0].ConnectionType)
	}

	discovered := true
	want.Discovered = &discovered
	want.CurrentMode = "not activated"
	updated, err := repo.Update(ctx, want)
	require.NoError(t, err)
	require.True(t, updated)

	rows, err := repo.GetDiscovered(ctx, 10, 0, entity.DeviceOrderBy{}, want.TenantID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, *got, rows[0])
}

// TestDeviceRepo_IdentityColumnsImmutableOnUpdate guards the design invariant
// that id and createddate cannot be mutated via Update — the SQL
// SET list deliberately omits them, so an Update carrying changed values is a
// no-op for those columns.
func TestDeviceRepo_IdentityColumnsImmutableOnUpdate(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	sqlConfig := &db.SQL{
		Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
		Pool:       dbConn,
		IsEmbedded: true,
	}

	repo := sqldb.NewDeviceRepo(sqlConfig, mocks.NewMockLogger(nil))

	certHash := "certhash"
	original := &entity.Device{
		GUID:        "guid-immut",
		TenantID:    "tenant1",
		CertHash:    &certHash,
		ID:          "original-id",
		CreatedDate: "2026-05-26T12:00:00Z",
	}

	_, err := repo.Insert(context.Background(), original)
	require.NoError(t, err)

	// Attempt to mutate the immutable fields via Update.
	tampered := *original
	tampered.ID = "tampered-id"
	tampered.CreatedDate = "2099-01-01T00:00:00Z"
	tampered.FriendlyName = "renamed"

	updated, err := repo.Update(context.Background(), &tampered)
	require.NoError(t, err)
	require.True(t, updated)

	got, err := repo.GetByID(context.Background(), "guid-immut", "tenant1")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "original-id", got.ID, "id must not change on Update")
	require.Equal(t, "2026-05-26T12:00:00Z", got.CreatedDate, "createddate must not change on Update")
	require.Equal(t, "renamed", got.FriendlyName, "mutable fields should still update")
}

// TestDeviceRepo_LastUpdateRefreshedOnUpdateNotHeartbeat: the main Update path
// writes lastupdated, but the UpdateLastSeen heartbeat must leave it untouched.
func TestDeviceRepo_LastUpdateRefreshedOnUpdateNotHeartbeat(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	sqlConfig := &db.SQL{
		Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
		Pool:       dbConn,
		IsEmbedded: true,
	}

	repo := sqldb.NewDeviceRepo(sqlConfig, mocks.NewMockLogger(nil))

	certHash := "certhash"
	original := &entity.Device{
		GUID:        "guid-lastupdated",
		TenantID:    "tenant1",
		CertHash:    &certHash,
		LastUpdated: "2026-06-19T00:00:00Z",
	}

	_, err := repo.Insert(context.Background(), original)
	require.NoError(t, err)

	// A heartbeat must not disturb lastupdated.
	require.NoError(t, repo.UpdateLastSeen(context.Background(), "guid-lastupdated"))

	got, err := repo.GetByID(context.Background(), "guid-lastupdated", "tenant1")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "2026-06-19T00:00:00Z", got.LastUpdated, "UpdateLastSeen must not change lastupdated")

	// The main Update path persists a refreshed lastupdated.
	edit := *original
	edit.LastUpdated = "2026-06-19T09:30:00Z"
	edit.FriendlyName = "renamed"

	updated, err := repo.Update(context.Background(), &edit)
	require.NoError(t, err)
	require.True(t, updated)

	got, err = repo.GetByID(context.Background(), "guid-lastupdated", "tenant1")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "2026-06-19T09:30:00Z", got.LastUpdated, "Update must persist the refreshed lastupdated")
}

func TestDeviceRepo_GetDistinctTags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		setup    func(dbConn *sql.DB)
		tenantID string
		expected []string
		err      error
	}{
		{
			name: "Successful query",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, tags, tenantid) VALUES (?, ?, ?)`, "guid1", "tag1", "tenant1")
				require.NoError(t, err)
				_, err = dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, tags, tenantid) VALUES (?, ?, ?)`, "guid2", "tag2", "tenant1")
				require.NoError(t, err)
				_, err = dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, tags, tenantid) VALUES (?, ?, ?)`, "guid3", "tag1", "tenant1")
				require.NoError(t, err)
			},
			tenantID: "tenant1",
			expected: []string{"tag1", "tag2"},
			err:      nil,
		},
		{
			name: "No tags found",
			setup: func(dbConn *sql.DB) {
				_, _ = dbConn.ExecContext(context.Background(), "DELETE FROM devices WHERE tenantid = ?", "tenant1")
			},
			tenantID: "tenant1",
			expected: []string{},
			err:      nil,
		},
		{
			name:     QueryExecutionErrorTestName,
			setup:    func(_ *sql.DB) {},
			tenantID: "tenant1",
			expected: []string{},
			err:      repoerrors.DatabaseError{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn := setupDeviceTable(t)
			tc.setup(dbConn)

			sqlConfig := &db.SQL{
				Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
				Pool:       dbConn,
				IsEmbedded: true,
			}

			if tc.name == QueryExecutionErrorTestName {
				sqlConfig.Builder = squirrel.StatementBuilder.PlaceholderFormat(squirrel.AtP)
			}

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			tags, err := repo.GetDistinctTags(context.Background(), tc.tenantID)

			checkDeviceError(t, err, tc.err)
			assert.ElementsMatch(t, tc.expected, tags)
		})
	}
}

func TestDeviceRepo_GetByTags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		setup       func(dbConn *sql.DB)
		tags        []string
		method      string
		limit       int
		offset      int
		tenantID    string
		expected    []entity.Device
		expectError bool
	}{
		{
			name: "Successful retrieval with AND operation",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", ",tag1,tag2,", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1")
				require.NoError(t, err)
			},
			tags:     []string{"tag1", "tag2"},
			method:   "AND",
			limit:    10,
			offset:   0,
			tenantID: "tenant1",
			expected: []entity.Device{
				{
					GUID:             "guid1",
					Hostname:         "hostname1",
					Tags:             ",tag1,tag2,",
					MPSInstance:      "mpsinstance1",
					ConnectionStatus: true,
					MPSUsername:      "mpsusername1",
					TenantID:         "tenant1",
					FriendlyName:     "friendlyname1",
					DNSSuffix:        "dnssuffix1",
					DeviceInfo:       "deviceinfo1",
				},
			},
			expectError: false,
		},
		{
			name: "Successful retrieval with OR operation",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", ",tag1,", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1")
				require.NoError(t, err)
			},
			tags:     []string{"tag1", "tag2"},
			method:   "OR",
			limit:    10,
			offset:   0,
			tenantID: "tenant1",
			expected: []entity.Device{
				{
					GUID:             "guid1",
					Hostname:         "hostname1",
					Tags:             ",tag1,",
					MPSInstance:      "mpsinstance1",
					ConnectionStatus: true,
					MPSUsername:      "mpsusername1",
					TenantID:         "tenant1",
					FriendlyName:     "friendlyname1",
					DNSSuffix:        "dnssuffix1",
					DeviceInfo:       "deviceinfo1",
				},
			},
			expectError: false,
		},
		{
			name:        "No matching tags",
			setup:       func(_ *sql.DB) {},
			tags:        []string{"nonexistent-tag"},
			method:      "OR",
			limit:       10,
			offset:      0,
			tenantID:    "tenant1",
			expected:    []entity.Device{},
			expectError: false,
		},
		{
			name:     QueryExecutionErrorTestName,
			setup:    func(_ *sql.DB) {},
			tags:     []string{"tag1"},
			method:   "AND",
			limit:    10,
			offset:   0,
			tenantID: "tenant1",
			expected: nil,
		},
		{
			name: "Row scan error",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", ",tag1,", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1")
				require.NoError(t, err)
			},
			tags:     []string{"tag1"},
			method:   "AND",
			limit:    10,
			offset:   0,
			tenantID: "tenant1",
			expected: nil,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn, err := sql.Open("sqlite", ":memory:")
			require.NoError(t, err)

			defer dbConn.Close()

			_, err = dbConn.ExecContext(
				context.Background(), `
                CREATE TABLE devices (
                    guid TEXT PRIMARY KEY,
                    hostname TEXT NOT NULL DEFAULT '',
                    tags TEXT NOT NULL DEFAULT '',
                    mpsinstance TEXT NOT NULL DEFAULT '',
                    connectionstatus BOOLEAN NOT NULL DEFAULT FALSE,
                    mpsusername TEXT NOT NULL DEFAULT '',
                    tenantid TEXT NOT NULL,
                    friendlyname TEXT NOT NULL DEFAULT '',
                    dnssuffix TEXT NOT NULL DEFAULT '',
                    deviceinfo TEXT NOT NULL DEFAULT '',
                    id TEXT NOT NULL DEFAULT '',
                    createddate TEXT NOT NULL DEFAULT '',
                    lastupdated TEXT NOT NULL DEFAULT '',
                    producttype TEXT NOT NULL DEFAULT '',
                    connectiontype TEXT NOT NULL DEFAULT '',
                    isdeleted BOOLEAN NOT NULL DEFAULT FALSE,
                    deleteddate TEXT NOT NULL DEFAULT ''
                );
            `,
			)
			require.NoError(t, err)

			tc.setup(dbConn)

			sqlConfig := &db.SQL{
				Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
				Pool:       dbConn,
				IsEmbedded: true,
			}

			repo := sqldb.NewDeviceRepo(sqlConfig, mocks.NewMockLogger(nil))

			devices, err := repo.GetByTags(context.Background(), tc.tags, tc.method, tc.limit, tc.offset, entity.DeviceOrderBy{}, tc.tenantID)

			if (err != nil) != tc.expectError {
				t.Errorf("Expected error status %v, got %v", tc.expectError, err != nil)
			}

			if devices == nil && tc.expected == nil {
				return
			}

			assert.IsType(t, tc.expected, devices)
		})
	}
}

func TestDeviceRepo_Delete(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		setup    func(dbConn *sql.DB)
		guid     string
		tenantID string
		expected bool
		err      error
	}{
		{
			name: "Successful delete",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", true, false)
				require.NoError(t, err)
			},
			guid:     "guid1",
			tenantID: "tenant1",
			expected: true,
			err:      nil,
		},
		{
			name:     "No matching device",
			setup:    func(_ *sql.DB) {},
			guid:     "guid2",
			tenantID: "tenant2",
			expected: false,
			err:      nil,
		},
		{
			name:     QueryExecutionErrorTestName,
			setup:    func(_ *sql.DB) {},
			guid:     "guid1",
			tenantID: "tenant1",
			expected: false,
			err:      &repoerrors.DatabaseError{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn, err := sql.Open("sqlite", ":memory:")
			require.NoError(t, err)

			defer dbConn.Close()

			_, err = dbConn.ExecContext(
				context.Background(), `
				CREATE TABLE devices (
					guid TEXT PRIMARY KEY,
					hostname TEXT NOT NULL DEFAULT '',
					tags TEXT NOT NULL DEFAULT '',
					mpsinstance TEXT NOT NULL DEFAULT '',
					connectionstatus BOOLEAN NOT NULL DEFAULT FALSE,
					mpsusername TEXT NOT NULL DEFAULT '',
					tenantid TEXT NOT NULL,
					friendlyname TEXT NOT NULL DEFAULT '',
					dnssuffix TEXT NOT NULL DEFAULT '',
					deviceinfo TEXT NOT NULL DEFAULT '',
					username TEXT NOT NULL DEFAULT '',
					password TEXT NOT NULL DEFAULT '',
					mpspassword TEXT,
					mebxpassword TEXT,
					usetls BOOLEAN NOT NULL DEFAULT FALSE,
					allowselfsigned BOOLEAN NOT NULL DEFAULT FALSE,
					certhash TEXT NOT NULL DEFAULT '',
					id TEXT NOT NULL DEFAULT '',
					createddate TEXT NOT NULL DEFAULT '',
					lastupdated TEXT NOT NULL DEFAULT '',
					producttype TEXT NOT NULL DEFAULT '',
					connectiontype TEXT NOT NULL DEFAULT '',
					isdeleted BOOLEAN NOT NULL DEFAULT FALSE,
					deleteddate TEXT NOT NULL DEFAULT ''
				);
			`,
			)
			require.NoError(t, err)

			tc.setup(dbConn)

			sqlConfig := &db.SQL{
				Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
				Pool:       dbConn,
				IsEmbedded: true,
			}

			if tc.name == QueryExecutionErrorTestName {
				sqlConfig.Builder = squirrel.StatementBuilder.PlaceholderFormat(squirrel.AtP)
			}

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			deleted, err := repo.Delete(context.Background(), tc.guid, tc.tenantID)

			if err == nil && tc.err != nil {
				t.Errorf("Expected error of type %T, got nil", tc.err)
			} else if err != nil {
				var dbErr repoerrors.DatabaseError
				if !errors.As(err, &dbErr) {
					t.Errorf("Expected error of type %T, got %T", tc.err, err)
				}
			}

			if deleted != tc.expected {
				t.Errorf("Expected deleted status %v, got %v", tc.expected, deleted)
			}
		})
	}
}

func TestDeviceRepo_Update(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		setup    func(dbConn *sql.DB)
		device   *entity.Device
		expected bool
		err      error
	}{
		{
			name: "Successful update",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", true, false, Certhash)
				require.NoError(t, err)
			},
			device: &entity.Device{
				GUID:             "guid1",
				Hostname:         "updated_hostname",
				Tags:             "updated_tags",
				MPSInstance:      "updated_mpsinstance",
				ConnectionStatus: false,
				MPSUsername:      "updated_mpsusername",
				TenantID:         "tenant1",
				FriendlyName:     "updated_friendlyname",
				DNSSuffix:        "updated_dnssuffix",
				DeviceInfo:       "updated_deviceinfo",
				Username:         "updated_username",
				Password:         "updated_password",
				UseTLS:           false,
				AllowSelfSigned:  true,
				CertHash:         Certhash,
			},
			expected: true,
			err:      nil,
		},
		{
			name:  "Update non-existent device",
			setup: func(_ *sql.DB) {},
			device: &entity.Device{
				GUID:             "nonexistent_guid",
				Hostname:         "hostname",
				Tags:             "tags",
				MPSInstance:      "mpsinstance",
				ConnectionStatus: true,
				MPSUsername:      "mpsusername",
				TenantID:         "tenant",
				FriendlyName:     "friendlyname",
				DNSSuffix:        "dnssuffix",
				DeviceInfo:       "deviceinfo",
				Username:         "username",
				Password:         "password",
				UseTLS:           true,
				AllowSelfSigned:  false,
				CertHash:         Certhash,
			},
			expected: false,
			err:      nil,
		},
		{
			name:  QueryExecutionErrorTestName,
			setup: func(_ *sql.DB) {},
			device: &entity.Device{
				GUID:             "guid1",
				Hostname:         "hostname",
				Tags:             "tags",
				MPSInstance:      "mpsinstance",
				ConnectionStatus: true,
				MPSUsername:      "mpsusername",
				TenantID:         "tenant1",
				FriendlyName:     "friendlyname",
				DNSSuffix:        "dnssuffix",
				DeviceInfo:       "deviceinfo",
				Username:         "username",
				Password:         "password",
				UseTLS:           true,
				AllowSelfSigned:  false,
				CertHash:         Certhash,
			},
			expected: false,
			err:      &repoerrors.DatabaseError{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn, err := sql.Open("sqlite", ":memory:")
			require.NoError(t, err)

			defer dbConn.Close()

			_, err = dbConn.ExecContext(
				context.Background(), `
				CREATE TABLE devices (
					guid TEXT PRIMARY KEY,
					hostname TEXT NOT NULL DEFAULT '',
					tags TEXT NOT NULL DEFAULT '',
					mpsinstance TEXT NOT NULL DEFAULT '',
					connectionstatus BOOLEAN NOT NULL DEFAULT FALSE,
					mpsusername TEXT NOT NULL DEFAULT '',
					tenantid TEXT NOT NULL,
					friendlyname TEXT NOT NULL DEFAULT '',
					dnssuffix TEXT NOT NULL DEFAULT '',
					deviceinfo TEXT NOT NULL DEFAULT '',
					username TEXT NOT NULL DEFAULT '',
					password TEXT NOT NULL DEFAULT '',
					mpspassword TEXT,
					mebxpassword TEXT,
					usetls BOOLEAN NOT NULL DEFAULT FALSE,
					allowselfsigned BOOLEAN NOT NULL DEFAULT FALSE,
					certhash TEXT NOT NULL DEFAULT '',
					currentmode TEXT,
					discovered BOOLEAN,
					id TEXT NOT NULL DEFAULT '',
					createddate TEXT NOT NULL DEFAULT '',
					lastupdated TEXT NOT NULL DEFAULT '',
					producttype TEXT NOT NULL DEFAULT '',
					connectiontype TEXT NOT NULL DEFAULT '',
					isdeleted BOOLEAN NOT NULL DEFAULT FALSE,
					deleteddate TEXT NOT NULL DEFAULT ''
				);
			`,
			)
			require.NoError(t, err)

			tc.setup(dbConn)

			sqlConfig := &db.SQL{
				Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
				Pool:       dbConn,
				IsEmbedded: true,
			}

			if tc.name == QueryExecutionErrorTestName {
				sqlConfig.Builder = squirrel.StatementBuilder.PlaceholderFormat(squirrel.AtP)
			}

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			updated, err := repo.Update(context.Background(), tc.device)

			if err == nil && tc.err != nil {
				t.Errorf("Expected error of type %T, got nil", tc.err)
			} else if err != nil {
				var dbErr repoerrors.DatabaseError
				if !errors.As(err, &dbErr) {
					t.Errorf("Expected error of type %T, got %T", tc.err, err)
				}
			}

			if updated != tc.expected {
				t.Errorf("Expected update status %v, got %v", tc.expected, updated)
			}
		})
	}
}

func TestDeviceRepo_Insert(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		setup    func(dbConn *sql.DB)
		device   *entity.Device
		expected string
		err      error
	}{
		{
			name:  "Successful insert",
			setup: func(_ *sql.DB) {},
			device: &entity.Device{
				GUID:             "guid1",
				Hostname:         "hostname",
				Tags:             "tags",
				MPSInstance:      "mpsinstance",
				ConnectionStatus: true,
				MPSUsername:      "mpsusername",
				TenantID:         "tenant1",
				FriendlyName:     "friendlyname",
				DNSSuffix:        "dnssuffix",
				DeviceInfo:       "deviceinfo",
				Username:         "username",
				Password:         "password",
				UseTLS:           true,
				AllowSelfSigned:  false,
				CertHash:         Certhash,
			},
			expected: "",
			err:      nil,
		},
		{
			name: "Insert with not unique error",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", true, false, "certhash")
				require.NoError(t, err)
			},
			device: &entity.Device{
				GUID:             "guid1",
				Hostname:         "hostname",
				Tags:             "tags",
				MPSInstance:      "mpsinstance",
				ConnectionStatus: true,
				MPSUsername:      "mpsusername",
				TenantID:         "tenant1",
				FriendlyName:     "friendlyname",
				DNSSuffix:        "dnssuffix",
				DeviceInfo:       "deviceinfo",
				Username:         "username",
				Password:         "password",
				UseTLS:           true,
				AllowSelfSigned:  false,
				CertHash:         Certhash,
			},
			expected: "",
			err:      repoerrors.NotUniqueError{},
		},
		{
			name:  QueryExecutionErrorTestName,
			setup: func(_ *sql.DB) {},
			device: &entity.Device{
				GUID:             "guid1",
				Hostname:         "hostname",
				Tags:             "tags",
				MPSInstance:      "mpsinstance",
				ConnectionStatus: true,
				MPSUsername:      "mpsusername",
				TenantID:         "tenant1",
				FriendlyName:     "friendlyname",
				DNSSuffix:        "dnssuffix",
				DeviceInfo:       "deviceinfo",
				Username:         "username",
				Password:         "password",
				UseTLS:           true,
				AllowSelfSigned:  false,
				CertHash:         Certhash,
			},
			expected: "",
			err:      repoerrors.DatabaseError{},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn := setupDeviceTable(t)
			tc.setup(dbConn)

			sqlConfig := &db.SQL{
				Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
				Pool:       dbConn,
				IsEmbedded: true,
			}

			if tc.name == QueryExecutionErrorTestName {
				sqlConfig.Builder = squirrel.StatementBuilder.PlaceholderFormat(squirrel.AtP)
			}

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			version, err := repo.Insert(context.Background(), tc.device)

			checkDeviceError(t, err, tc.err)

			if version != tc.expected {
				t.Errorf("Expected version %v, got %v", tc.expected, version)
			}
		})
	}
}

func TestDeviceRepo_GetByColumn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		setup       func(dbConn *sql.DB)
		columnName  string
		queryValue  string
		tenantID    string
		expected    []entity.Device
		expectError bool
	}{
		{
			name: "Successful retrieval",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", true, false, Certhash)
				require.NoError(t, err)
			},
			columnName: "guid",
			queryValue: "guid1",
			tenantID:   "tenant1",
			expected: []entity.Device{
				{
					GUID:             "guid1",
					Hostname:         "hostname1",
					Tags:             "tag1",
					MPSInstance:      "mpsinstance1",
					ConnectionStatus: true,
					MPSUsername:      "mpsusername1",
					TenantID:         "tenant1",
					FriendlyName:     "friendlyname1",
					DNSSuffix:        "dnssuffix1",
					DeviceInfo:       "deviceinfo1",
					Username:         "username1",
					Password:         "password1",
					UseTLS:           true,
					AllowSelfSigned:  false,
					CertHash:         Certhash,
				},
			},
			expectError: false,
		},
		{
			name:        "No devices found",
			setup:       func(_ *sql.DB) {},
			columnName:  "guid",
			queryValue:  "nonexistent-guid",
			tenantID:    "tenant1",
			expected:    []entity.Device{},
			expectError: false,
		},
		{
			name:       QueryExecutionErrorTestName,
			setup:      func(_ *sql.DB) {},
			columnName: "guid",
			queryValue: "guid1",
			tenantID:   "tenant1",
			expected:   nil,
		},
		{
			name: "Row scan error",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(), `INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned, certhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mpsinstance1", true, "mpsusername1", "tenant1", "friendlyname1", "dnssuffix1", "deviceinfo1", "username1", "password1", true, false, Certhash)
				require.NoError(t, err)
			},
			columnName: "guid",
			queryValue: "guid1",
			tenantID:   "tenant1",
			expected:   nil,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn, err := sql.Open("sqlite", ":memory:")
			require.NoError(t, err)

			defer dbConn.Close()

			_, err = dbConn.ExecContext(
				context.Background(), `
                CREATE TABLE devices (
                    guid TEXT PRIMARY KEY,
                    hostname TEXT NOT NULL DEFAULT '',
                    tags TEXT NOT NULL DEFAULT '',
                    mpsinstance TEXT NOT NULL DEFAULT '',
                    connectionstatus BOOLEAN NOT NULL DEFAULT FALSE,
                    mpsusername TEXT NOT NULL DEFAULT '',
                    tenantid TEXT NOT NULL,
                    friendlyname TEXT NOT NULL DEFAULT '',
                    dnssuffix TEXT NOT NULL DEFAULT '',
                    deviceinfo TEXT NOT NULL DEFAULT '',
                    username TEXT NOT NULL DEFAULT '',
                    password TEXT NOT NULL DEFAULT '',
                    usetls BOOLEAN NOT NULL DEFAULT FALSE,
                    allowselfsigned BOOLEAN NOT NULL DEFAULT FALSE,
					certhash TEXT NOT NULL DEFAULT '',
                    id TEXT NOT NULL DEFAULT '',
                    createddate TEXT NOT NULL DEFAULT '',
                    lastupdated TEXT NOT NULL DEFAULT '',
                    producttype TEXT NOT NULL DEFAULT '',
                    connectiontype TEXT NOT NULL DEFAULT '',
                    isdeleted BOOLEAN NOT NULL DEFAULT FALSE,
                    deleteddate TEXT NOT NULL DEFAULT ''
                );
            `,
			)
			require.NoError(t, err)

			tc.setup(dbConn)

			sqlConfig := &db.SQL{
				Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
				Pool:       dbConn,
				IsEmbedded: true,
			}

			repo := sqldb.NewDeviceRepo(sqlConfig, mocks.NewMockLogger(nil))

			devices, err := repo.GetByColumn(context.Background(), tc.columnName, tc.queryValue, tc.tenantID)

			if (err != nil) != tc.expectError {
				t.Errorf("Expected error status %v, got %v", tc.expectError, err != nil)
			}

			if devices == nil && tc.expected == nil {
				return
			}

			assert.IsType(t, tc.expected, devices)
		})
	}
}

func TestDeviceRepo_UpdateConnectionStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		setup  func(dbConn *sql.DB)
		guid   string
		status bool
		err    error
		verify func(t *testing.T, dbConn *sql.DB)
	}{
		{
			name: "Set connected status to true",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(),
					`INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mps1", false, "mpsuser1", "tenant1", "friendly1", "dns1", "info1", "user1", "pass1", true, false)
				require.NoError(t, err)
			},
			guid:   "guid1",
			status: true,
			err:    nil,
			verify: func(t *testing.T, dbConn *sql.DB) {
				t.Helper()

				var (
					connStatus    bool
					lastConnected sql.NullString
				)

				err := dbConn.QueryRowContext(context.Background(),
					"SELECT connectionstatus, lastconnected FROM devices WHERE guid = ?", "guid1").
					Scan(&connStatus, &lastConnected)
				require.NoError(t, err)
				assert.True(t, connStatus)
				assert.True(t, lastConnected.Valid, "lastconnected should be set")
			},
		},
		{
			name: "Set connected status to false",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(),
					`INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid2", "hostname2", "tag2", "mps2", true, "mpsuser2", "tenant1", "friendly2", "dns2", "info2", "user2", "pass2", true, false)
				require.NoError(t, err)
			},
			guid:   "guid2",
			status: false,
			err:    nil,
			verify: func(t *testing.T, dbConn *sql.DB) {
				t.Helper()

				var (
					connStatus       bool
					lastDisconnected sql.NullString
				)

				err := dbConn.QueryRowContext(context.Background(),
					"SELECT connectionstatus, lastdisconnected FROM devices WHERE guid = ?", "guid2").
					Scan(&connStatus, &lastDisconnected)
				require.NoError(t, err)
				assert.False(t, connStatus)
				assert.True(t, lastDisconnected.Valid, "lastdisconnected should be set")
			},
		},
		{
			name:   "Update non-existent device - no error",
			setup:  func(_ *sql.DB) {},
			guid:   "nonexistent",
			status: true,
			err:    nil,
			verify: func(_ *testing.T, _ *sql.DB) {},
		},
		{
			name:   QueryExecutionErrorTestName,
			setup:  func(_ *sql.DB) {},
			guid:   "guid1",
			status: true,
			err:    &repoerrors.DatabaseError{},
			verify: func(_ *testing.T, _ *sql.DB) {},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn := setupDeviceTable(t)
			defer dbConn.Close()

			tc.setup(dbConn)

			sqlConfig := CreateSQLConfig(dbConn, tc.name == QueryExecutionErrorTestName)

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			err := repo.UpdateConnectionStatus(context.Background(), tc.guid, tc.status)

			if tc.err == nil {
				require.NoError(t, err)
			} else {
				require.Error(t, err)

				var dbErr repoerrors.DatabaseError
				assert.True(t, errors.As(err, &dbErr))
			}

			tc.verify(t, dbConn)
		})
	}
}

func TestDeviceRepo_UpdateLastSeen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		setup  func(dbConn *sql.DB)
		guid   string
		err    error
		verify func(t *testing.T, dbConn *sql.DB)
	}{
		{
			name: "Successfully updates lastseen",
			setup: func(dbConn *sql.DB) {
				_, err := dbConn.ExecContext(context.Background(),
					`INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo, username, password, usetls, allowselfsigned) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					"guid1", "hostname1", "tag1", "mps1", false, "mpsuser1", "tenant1", "friendly1", "dns1", "info1", "user1", "pass1", true, false)
				require.NoError(t, err)
			},
			guid: "guid1",
			err:  nil,
			verify: func(t *testing.T, dbConn *sql.DB) {
				t.Helper()

				var lastSeen sql.NullString

				err := dbConn.QueryRowContext(context.Background(),
					"SELECT lastseen FROM devices WHERE guid = ?", "guid1").
					Scan(&lastSeen)
				require.NoError(t, err)
				assert.True(t, lastSeen.Valid, "lastseen should be set")
			},
		},
		{
			name:   "Update non-existent device - no error",
			setup:  func(_ *sql.DB) {},
			guid:   "nonexistent",
			err:    nil,
			verify: func(_ *testing.T, _ *sql.DB) {},
		},
		{
			name:   QueryExecutionErrorTestName,
			setup:  func(_ *sql.DB) {},
			guid:   "guid1",
			err:    &repoerrors.DatabaseError{},
			verify: func(_ *testing.T, _ *sql.DB) {},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dbConn := setupDeviceTable(t)
			defer dbConn.Close()

			tc.setup(dbConn)

			sqlConfig := CreateSQLConfig(dbConn, tc.name == QueryExecutionErrorTestName)

			mockLog := mocks.NewMockLogger(nil)
			repo := sqldb.NewDeviceRepo(sqlConfig, mockLog)

			err := repo.UpdateLastSeen(context.Background(), tc.guid)

			if tc.err == nil {
				require.NoError(t, err)
			} else {
				require.Error(t, err)

				var dbErr repoerrors.DatabaseError
				assert.True(t, errors.As(err, &dbErr))
			}

			tc.verify(t, dbConn)
		})
	}
}

// seedMode inserts a device row with the currentmode column set (nil -> SQL NULL).
func seedMode(t *testing.T, dbConn *sql.DB, guid, tenantID string, currentMode *string) {
	t.Helper()

	_, err := dbConn.ExecContext(context.Background(),
		`INSERT INTO devices (guid, tenantid, deviceinfo, currentmode) VALUES (?, ?, ?, ?)`,
		guid, tenantID, "{}", currentMode)
	require.NoError(t, err)
}

func TestDeviceRepo_GetActivated(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	// rpc-go reports interpreted control-mode strings (see utils.InterpretControlMode).
	adminMode := "admin control mode"
	clientMode := "client control mode"
	notActivated := "not activated"
	notActivatedCaps := "NOT ACTIVATED"
	empty := ""

	seedMode(t, dbConn, "guid-admin", "tenant1", &adminMode)
	seedMode(t, dbConn, "guid-client", "tenant1", &clientMode)
	seedMode(t, dbConn, "guid-notactivated", "tenant1", &notActivated)          // pre-provisioning -> not activated
	seedMode(t, dbConn, "guid-notactivated-caps", "tenant1", &notActivatedCaps) // case-insensitive exclude
	seedMode(t, dbConn, "guid-empty", "tenant1", &empty)                        // empty -> not activated
	seedMode(t, dbConn, "guid-nullmode", "tenant1", nil)                        // NULL -> not activated
	seedMode(t, dbConn, "guid-othertenant", "tenant2", &adminMode)
	seedMode(t, dbConn, "guid-discovered-activated", "tenant1", &adminMode) // activated, but found by discovery and not moved to Managed
	_, err := dbConn.ExecContext(context.Background(), `UPDATE devices SET discovered = true WHERE guid = ?`, "guid-discovered-activated")
	require.NoError(t, err)
	// Managed regardless of mode: not discovered, whether pre-provisioning or activated.
	_, err = dbConn.ExecContext(context.Background(), `UPDATE devices SET discovered = false WHERE guid IN (?, ?, ?, ?)`, "guid-notactivated", "guid-notactivated-caps", "guid-empty", "guid-nullmode")
	require.NoError(t, err)

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))

	result, err := repo.GetActivated(context.Background(), 0, 0, entity.DeviceOrderBy{}, "tenant1")
	require.NoError(t, err)

	guids := make([]string, len(result))
	for i, d := range result {
		guids[i] = d.GUID
	}

	assert.ElementsMatch(t, []string{
		"guid-admin", "guid-client", "guid-notactivated", "guid-notactivated-caps", "guid-empty", "guid-nullmode",
	}, guids)
}

func TestDeviceRepo_GetDiscovered(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	adminMode := "admin control mode"
	notActivated := "not activated"
	notActivatedCaps := "NOT ACTIVATED"
	empty := ""
	seedMode(t, dbConn, "guid-empty", "tenant1", &empty)                        // empty -> discovered
	seedMode(t, dbConn, "guid-null", "tenant1", nil)                            // NULL -> discovered
	seedMode(t, dbConn, "guid-notactivated", "tenant1", &notActivated)          // pre-provisioning -> discovered
	seedMode(t, dbConn, "guid-notactivated-caps", "tenant1", &notActivatedCaps) // case-insensitive
	seedMode(t, dbConn, "guid-discovered-activated", "tenant1", &adminMode)     // activated devices stay Discovered until managed
	seedMode(t, dbConn, "guid-managed", "tenant1", &adminMode)
	seedMode(t, dbConn, "guid-othertenant", "tenant2", &notActivated)

	_, err := dbConn.ExecContext(context.Background(),
		`UPDATE devices SET discovered = true WHERE guid IN (?, ?, ?, ?, ?)`,
		"guid-empty", "guid-null", "guid-notactivated", "guid-notactivated-caps", "guid-discovered-activated")
	require.NoError(t, err)

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))

	result, err := repo.GetDiscovered(context.Background(), 0, 0, entity.DeviceOrderBy{}, "tenant1")
	require.NoError(t, err)
	require.Len(t, result, 5)

	guids := make([]string, len(result))
	for i, d := range result {
		guids[i] = d.GUID
	}

	assert.ElementsMatch(t, []string{
		"guid-empty", "guid-null", "guid-notactivated", "guid-notactivated-caps", "guid-discovered-activated",
	}, guids)
}

func TestDeviceRepo_GetDeviceStateCounts(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	adminMode := "admin control mode"
	clientMode := "client control mode"
	notActivated := "not activated"
	empty := ""

	seedMode(t, dbConn, "guid-admin", "tenant1", &adminMode)
	seedMode(t, dbConn, "guid-client", "tenant1", &clientMode)
	seedMode(t, dbConn, "guid-notactivated", "tenant1", &notActivated)
	seedMode(t, dbConn, "guid-empty", "tenant1", &empty)
	seedMode(t, dbConn, "guid-legacy", "tenant1", nil)
	seedMode(t, dbConn, "guid-othertenant", "tenant2", &adminMode)

	_, err := dbConn.ExecContext(context.Background(), `UPDATE devices SET discovered = true WHERE guid IN (?, ?, ?)`, "guid-notactivated", "guid-empty", "guid-legacy")
	require.NoError(t, err)
	_, err = dbConn.ExecContext(context.Background(), `UPDATE devices SET discovered = false WHERE guid = ?`, "guid-client")
	require.NoError(t, err)

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))

	activated, discovered, err := repo.GetDeviceStateCounts(context.Background(), "tenant1")
	require.NoError(t, err)
	assert.Equal(t, 2, activated)
	assert.Equal(t, 3, discovered)
}

func TestDeviceRepo_GetDeviceStateCounts_Error(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, true), mocks.NewMockLogger(nil))

	_, _, err := repo.GetDeviceStateCounts(context.Background(), "tenant1")
	require.Error(t, err)

	var dbErr repoerrors.DatabaseError

	assert.True(t, errors.As(err, &dbErr))
}

// seedSortable inserts a managed device row with the fields the device list sorts on.
func seedSortable(t *testing.T, dbConn *sql.DB, guid, hostname string, connected bool, tags string) {
	t.Helper()

	_, err := dbConn.ExecContext(context.Background(),
		`INSERT INTO devices (guid, tenantid, hostname, connectionstatus, tags, deviceinfo, discovered) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		guid, "tenant1", hostname, connected, tags, "{}", false)
	require.NoError(t, err)
}

func deviceGUIDs(devices []entity.Device) []string {
	guids := make([]string, len(devices))
	for i := range devices {
		guids[i] = devices[i].GUID
	}

	return guids
}

func TestDeviceRepo_OrderBy(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	// Subtests run in parallel against this one database: keep a single
	// connection (each new :memory: connection is an empty database) and
	// close it only after they finish.
	dbConn.SetMaxOpenConns(1)
	t.Cleanup(func() { dbConn.Close() })

	// Seeded out of guid order so a missing guid tie-break shows, and with
	// "Delta" capitalized so a case-sensitive sort would put it first.
	seedSortable(t, dbConn, "g1", "bravo", true, "lab")
	seedSortable(t, dbConn, "g4", "alpha", true, "lab")
	seedSortable(t, dbConn, "g3", "charlie", true, "lab")
	seedSortable(t, dbConn, "g2", "Alpha", false, "lab")
	seedSortable(t, dbConn, "g5", "Delta", false, "lab")
	seedSortable(t, dbConn, "g-deleted", "aardvark", false, "lab")
	_, err := dbConn.ExecContext(context.Background(), `UPDATE devices SET isdeleted = true WHERE guid = ?`, "g-deleted")
	require.NoError(t, err)

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))
	ctx := context.Background()

	hostnameAsc := entity.DeviceOrderBy{Field: entity.DeviceSortHostname}
	hostnameDesc := entity.DeviceOrderBy{Field: entity.DeviceSortHostname, Descending: true}
	statusDesc := entity.DeviceOrderBy{Field: entity.DeviceSortConnectionStatus, Descending: true}

	tests := []struct {
		name string
		get  func() ([]entity.Device, error)
		want []string
	}{
		{"default is guid ascending", func() ([]entity.Device, error) {
			return repo.Get(ctx, 0, 0, entity.DeviceOrderBy{}, "tenant1")
		}, []string{"g1", "g2", "g3", "g4", "g5"}},
		{"guid descending", func() ([]entity.Device, error) {
			return repo.Get(ctx, 0, 0, entity.DeviceOrderBy{Field: entity.DeviceSortGUID, Descending: true}, "tenant1")
		}, []string{"g5", "g4", "g3", "g2", "g1"}},
		// Alpha and alpha tie case-insensitively; guid breaks the tie, and Delta sorts after charlie.
		{"hostname ascending ignores case", func() ([]entity.Device, error) {
			return repo.Get(ctx, 0, 0, hostnameAsc, "tenant1")
		}, []string{"g2", "g4", "g1", "g3", "g5"}},
		{"hostname descending keeps guid tie-break ascending", func() ([]entity.Device, error) {
			return repo.Get(ctx, 0, 0, hostnameDesc, "tenant1")
		}, []string{"g5", "g3", "g1", "g2", "g4"}},
		{"connection status descending", func() ([]entity.Device, error) {
			return repo.Get(ctx, 0, 0, statusDesc, "tenant1")
		}, []string{"g1", "g3", "g4", "g2", "g5"}},
		{"order applies before paging", func() ([]entity.Device, error) {
			return repo.Get(ctx, 2, 1, hostnameAsc, "tenant1")
		}, []string{"g4", "g1"}},
		{"activated list is ordered", func() ([]entity.Device, error) {
			return repo.GetActivated(ctx, 0, 0, hostnameDesc, "tenant1")
		}, []string{"g5", "g3", "g1", "g2", "g4"}},
		{"tag list is ordered", func() ([]entity.Device, error) {
			return repo.GetByTags(ctx, []string{"lab"}, "OR", 10, 0, hostnameAsc, "tenant1")
		}, []string{"g2", "g4", "g1", "g3", "g5"}},
		{"tag AND list is ordered", func() ([]entity.Device, error) {
			return repo.GetByTags(ctx, []string{"lab"}, "AND", 10, 0, statusDesc, "tenant1")
		}, []string{"g1", "g3", "g4", "g2", "g5"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.get()
			require.NoError(t, err)
			assert.Equal(t, tc.want, deviceGUIDs(got))
		})
	}
}

func TestDeviceRepo_GetDiscovered_OrderBy(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	seedSortable(t, dbConn, "g1", "bravo", false, "")
	seedSortable(t, dbConn, "g2", "alpha", false, "")
	_, err := dbConn.ExecContext(context.Background(), `UPDATE devices SET discovered = true`)
	require.NoError(t, err)

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))

	got, err := repo.GetDiscovered(context.Background(), 0, 0, entity.DeviceOrderBy{Field: entity.DeviceSortHostname}, "tenant1")
	require.NoError(t, err)
	assert.Equal(t, []string{"g2", "g1"}, deviceGUIDs(got))
}

// TestDeviceRepo_SoftDelete: a flagged row disappears from every read, cannot
// be flagged twice or edited, and comes back only through Restore, which
// applies the new details and keeps the original id and createddate.
func TestDeviceRepo_SoftDelete(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	sqlConfig := &db.SQL{
		Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
		Pool:       dbConn,
		IsEmbedded: true,
	}

	repo := sqldb.NewDeviceRepo(sqlConfig, mocks.NewMockLogger(nil))
	ctx := context.Background()
	certHash := "certhash"

	live := &entity.Device{GUID: "guid-live", TenantID: "tenant1", CertHash: &certHash, Hostname: "live-host", Tags: "shared", ID: "id-live", CreatedDate: "2026-01-01T00:00:00Z"}
	secret := "encrypted-secret"
	doomed := &entity.Device{GUID: "guid-doomed", TenantID: "tenant1", CertHash: &certHash, Hostname: "doomed-host", Tags: "shared,doomed", ID: "id-doomed", CreatedDate: "2026-02-02T00:00:00Z", Password: secret, MPSPassword: &secret, MEBXPassword: &secret, MPSInstance: "old-instance"}

	for _, d := range []*entity.Device{live, doomed} {
		_, err := repo.Insert(ctx, d)
		require.NoError(t, err)
	}

	deleted, err := repo.SoftDelete(ctx, "guid-doomed", "tenant1")
	require.NoError(t, err)
	require.True(t, deleted)

	// The deleted row keeps no credentials.
	var (
		password                  string
		mpsPassword, mebxPassword *string
	)

	row := dbConn.QueryRowContext(ctx, "SELECT password, mpspassword, mebxpassword FROM devices WHERE guid = ?", "guid-doomed")
	require.NoError(t, row.Scan(&password, &mpsPassword, &mebxPassword))
	require.Empty(t, password)
	require.Nil(t, mpsPassword)
	require.Nil(t, mebxPassword)

	// Not twice, and not for rows that do not exist.
	deleted, err = repo.SoftDelete(ctx, "guid-doomed", "tenant1")
	require.NoError(t, err)
	require.False(t, deleted, "a second SoftDelete must report no live match")

	deleted, err = repo.SoftDelete(ctx, "guid-missing", "tenant1")
	require.NoError(t, err)
	require.False(t, deleted)

	count, err := repo.GetCount(ctx, "tenant1")
	require.NoError(t, err)
	require.Equal(t, 1, count)

	activated, discovered, err := repo.GetDeviceStateCounts(ctx, "tenant1")
	require.NoError(t, err)
	require.Equal(t, 1, activated)
	require.Equal(t, 0, discovered)

	onlyLive := []func() ([]entity.Device, error){
		func() ([]entity.Device, error) { return repo.Get(ctx, 10, 0, entity.DeviceOrderBy{}, "tenant1") },
		func() ([]entity.Device, error) {
			return repo.GetActivated(ctx, 10, 0, entity.DeviceOrderBy{}, "tenant1")
		},
		func() ([]entity.Device, error) {
			return repo.GetByTags(ctx, []string{"shared"}, "any", 10, 0, entity.DeviceOrderBy{}, "tenant1")
		},
	}
	for _, query := range onlyLive {
		rows, queryErr := query()
		require.NoError(t, queryErr)
		require.Len(t, rows, 1)
		require.Equal(t, "guid-live", rows[0].GUID)
	}

	rows, err := repo.GetByColumn(ctx, "hostname", "doomed-host", "tenant1")
	require.NoError(t, err)
	require.Empty(t, rows, "GetByColumn must hide soft-deleted rows")

	tags, err := repo.GetDistinctTags(ctx, "tenant1")
	require.NoError(t, err)
	require.Equal(t, []string{"shared"}, tags, "tags of soft-deleted rows must not leak")

	// Key lookups hide the row too, so nothing can act on a deleted device.
	got, err := repo.GetByID(ctx, "guid-doomed", "tenant1")
	require.NoError(t, err)
	require.Nil(t, got)

	byGUID, err := repo.GetByGUID(ctx, "guid-doomed")
	require.NoError(t, err)
	require.Nil(t, byGUID)

	// An edit that raced with the delete must not reach or revive the row.
	updated, err := repo.Update(ctx, doomed)
	require.NoError(t, err)
	require.False(t, updated, "Update must not match a soft-deleted row")

	// Restore leaves live rows alone.
	restoredLive, err := repo.Restore(ctx, live)
	require.NoError(t, err)
	require.False(t, restoredLive, "Restore must not match a live row")

	readded := &entity.Device{GUID: "guid-doomed", TenantID: "tenant1", CertHash: &certHash, Hostname: "new-host", ID: "id-new", CreatedDate: "2026-03-03T00:00:00Z", MPSInstance: "new-instance", ConnectionStatus: true}

	ok, err := repo.Restore(ctx, readded)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = repo.Restore(ctx, readded)
	require.NoError(t, err)
	require.False(t, ok, "a second Restore must report no deleted match")

	count, err = repo.GetCount(ctx, "tenant1")
	require.NoError(t, err)
	require.Equal(t, 2, count)

	restored, err := repo.GetByID(ctx, "guid-doomed", "tenant1")
	require.NoError(t, err)
	require.NotNil(t, restored)
	require.False(t, restored.IsDeleted)
	require.Empty(t, restored.DeletedDate)
	require.Equal(t, "new-host", restored.Hostname)
	require.Equal(t, "new-instance", restored.MPSInstance)
	require.True(t, restored.ConnectionStatus)
	require.Equal(t, "id-doomed", restored.ID, "restore keeps the original id")
	require.Equal(t, "2026-02-02T00:00:00Z", restored.CreatedDate, "restore keeps the original createddate")
}

func TestDeviceRepo_ChangeGUID(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	sqlConfig := &db.SQL{
		Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
		Pool:       dbConn,
		IsEmbedded: true,
	}

	repo := sqldb.NewDeviceRepo(sqlConfig, mocks.NewMockLogger(nil))
	ctx := context.Background()
	certHash := "certhash"

	placeholder := &entity.Device{GUID: "guid-placeholder", TenantID: "tenant1", CertHash: &certHash, Hostname: "pending-host", ID: "record-id", DeviceInfo: `{"guidUnresolved":true}`}
	other := &entity.Device{GUID: "guid-taken", TenantID: "tenant1", CertHash: &certHash, Hostname: "other-host", ID: "other-id"}

	for _, d := range []*entity.Device{placeholder, other} {
		_, err := repo.Insert(ctx, d)
		require.NoError(t, err)
	}

	// A stale read matches nothing: the record was edited after it was read.
	changed, err := repo.ChangeGUID(ctx, "guid-placeholder", "guid-real", "tenant1", `{"stale":true}`, `{}`, "")
	require.NoError(t, err)
	require.False(t, changed)

	changed, err = repo.ChangeGUID(ctx, "guid-placeholder", "guid-real", "tenant1", `{"guidUnresolved":true}`, `{"osName":"kept"}`, "2026-12-01T00:00:00.000000000Z")
	require.NoError(t, err)
	require.True(t, changed)

	moved, err := repo.GetByID(ctx, "guid-real", "tenant1")
	require.NoError(t, err)
	require.NotNil(t, moved)
	require.Equal(t, "pending-host", moved.Hostname, "other columns are not written")
	require.Equal(t, "record-id", moved.ID, "the record keeps its id")
	require.JSONEq(t, `{"osName":"kept"}`, moved.DeviceInfo)
	require.Equal(t, "2026-12-01T00:00:00.000000000Z", moved.LastUpdated)

	// The old guid is gone, a missing guid and another tenant match nothing.
	for _, missing := range [][2]string{{"guid-placeholder", "tenant1"}, {"guid-missing", "tenant1"}, {"guid-real", "tenant2"}} {
		changed, err = repo.ChangeGUID(ctx, missing[0], "guid-unused", missing[1], `{"osName":"kept"}`, "", "")
		require.NoError(t, err)
		require.False(t, changed)
	}

	// A guid another record already uses is a uniqueness conflict.
	_, err = repo.ChangeGUID(ctx, "guid-real", "guid-taken", "tenant1", `{"osName":"kept"}`, "", "")
	require.ErrorIs(t, err, sqldb.ErrDeviceNotUnique)

	// A soft-deleted record is not moved, so it can still be restored under
	// its own guid.
	deleted, err := repo.SoftDelete(ctx, "guid-real", "tenant1")
	require.NoError(t, err)
	require.True(t, deleted)

	changed, err = repo.ChangeGUID(ctx, "guid-real", "guid-unused", "tenant1", `{"osName":"kept"}`, "", "")
	require.NoError(t, err)
	require.False(t, changed, "ChangeGUID must not match a soft-deleted row")
}

func TestDeviceRepo_UpdateFieldsPreservesConcurrentConnection(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	_, err := dbConn.ExecContext(context.Background(),
		`INSERT INTO devices (guid, tenantid, hostname, mpsinstance, connectionstatus) VALUES (?, ?, ?, ?, ?)`,
		"guid1", "tenant1", "old-host", "old-instance", false)
	require.NoError(t, err)

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))
	stale := &entity.Device{GUID: "guid1", TenantID: "tenant1", Hostname: "new-host", MPSInstance: "old-instance", CertHash: Certhash}

	require.NoError(t, repo.SetConnectionInstance(context.Background(), "guid1", "new-instance"))

	updated, err := repo.UpdateFields(context.Background(), stale, map[string]bool{"hostname": true})
	require.NoError(t, err)
	require.True(t, updated)

	var (
		hostname, instance string
		connected          bool
	)
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT hostname, mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid1").Scan(&hostname, &instance, &connected))
	assert.Equal(t, "new-host", hostname)
	assert.Equal(t, "new-instance", instance)
	assert.True(t, connected)
}

func TestDeviceRepo_UpdateFieldsConnectionLifecycle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		fields        map[string]bool
		disconnect    bool
		wantInstance  string
		wantConnected bool
	}{
		{name: "preserve disconnect", fields: map[string]bool{"hostname": true}, disconnect: true},
		{name: "explicit instance", fields: map[string]bool{"mpsinstance": true}, wantInstance: "patch-instance", wantConnected: true},
		{name: "explicit status", fields: map[string]bool{"connectionstatus": true}, wantInstance: "new-instance"},
		{name: "full update", wantInstance: "patch-instance"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dbConn := setupDeviceTable(t)
			defer dbConn.Close()

			_, err := dbConn.ExecContext(context.Background(),
				`INSERT INTO devices (guid, tenantid, hostname, mpsinstance, connectionstatus) VALUES (?, ?, ?, ?, ?)`,
				"guid1", "tenant1", "old-host", "old-instance", false)
			require.NoError(t, err)

			repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))
			require.NoError(t, repo.SetConnectionInstance(context.Background(), "guid1", "new-instance"))

			if test.disconnect {
				require.NoError(t, repo.ClearConnectionInstance(context.Background(), "guid1", "new-instance"))
			}

			stale := &entity.Device{GUID: "guid1", TenantID: "tenant1", Hostname: "new-host", MPSInstance: "patch-instance", CertHash: Certhash}
			updated, err := repo.UpdateFields(context.Background(), stale, test.fields)
			require.NoError(t, err)
			require.True(t, updated)

			var (
				instance  string
				connected bool
			)
			require.NoError(t, dbConn.QueryRowContext(context.Background(),
				"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid1").Scan(&instance, &connected))
			assert.Equal(t, test.wantInstance, instance)
			assert.Equal(t, test.wantConnected, connected)
		})
	}
}

func TestDeviceRepo_SetAndClearConnectionInstance(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)

	defer dbConn.Close()

	_, err := dbConn.ExecContext(context.Background(),
		`INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"guid-instance", "host", "", "", false, "mpsuser", "tenant1", "friendly", "dns", "info")
	require.NoError(t, err)

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))

	require.NoError(t, repo.SetConnectionInstance(context.Background(), "guid-instance", "console-1"))

	var (
		instance  string
		connected bool
	)
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid-instance").Scan(&instance, &connected))
	assert.Equal(t, "console-1", instance)
	assert.True(t, connected)

	// A stale connection must not clear ownership held by a newer instance.
	require.NoError(t, repo.ClearConnectionInstance(context.Background(), "guid-instance", "console-2"))
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid-instance").Scan(&instance, &connected))
	assert.Equal(t, "console-1", instance)
	assert.True(t, connected)

	require.NoError(t, repo.ClearConnectionInstance(context.Background(), "guid-instance", "console-1"))
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid-instance").Scan(&instance, &connected))
	assert.Empty(t, instance)
	assert.False(t, connected)
}

func TestDeviceRepo_SetConnectionInstanceMissingDevice(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)

	defer dbConn.Close()

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))
	require.Error(t, repo.SetConnectionInstance(context.Background(), "missing-device", "console-1"))
}

func TestDeviceRepo_ClearInstanceStatus(t *testing.T) {
	t.Parallel()
	dbConn := setupDeviceTable(t)

	defer dbConn.Close()

	for _, row := range []struct{ guid, instance string }{{"guid-one", "console-1"}, {"guid-two", "console-2"}} {
		_, err := dbConn.ExecContext(context.Background(),
			`INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.guid, "host", "", row.instance, true, "mpsuser", "tenant1", "friendly", "dns", "info")
		require.NoError(t, err)
	}

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))

	require.NoError(t, repo.ClearInstanceStatus(context.Background(), "console-1"))

	for _, want := range []struct {
		guid, instance string
		connected      bool
	}{{"guid-one", "", false}, {"guid-two", "console-2", true}} {
		var (
			instance  string
			connected bool
		)
		require.NoError(t, dbConn.QueryRowContext(context.Background(),
			"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", want.guid).Scan(&instance, &connected))
		assert.Equal(t, want.instance, instance)
		assert.Equal(t, want.connected, connected)
	}
}

func TestDeviceRepo_ConnectionInstanceDatabaseErrors(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)

	require.NoError(t, dbConn.Close())

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))
	require.Error(t, repo.SetConnectionInstance(context.Background(), "guid", "console-1"))
	require.Error(t, repo.ClearConnectionInstance(context.Background(), "guid", "console-1"))
	require.Error(t, repo.ClearInstanceStatus(context.Background(), "console-1"))
}

func TestDeviceRepo_CertificateUpdatePreservesLifecycle(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)

	defer dbConn.Close()

	_, err := dbConn.ExecContext(context.Background(),
		`INSERT INTO devices (guid, tenantid, hostname, mpsinstance, connectionstatus, certhash) VALUES (?, ?, ?, ?, ?, ?)`,
		"guid1", "tenant1", "host", "console-new", true, "old-cert")
	require.NoError(t, err)

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))

	stale := &entity.Device{GUID: "guid1", TenantID: "tenant1", Hostname: "stale-host", MPSInstance: "console-old", ConnectionStatus: false, CertHash: ptr("new-cert")}
	updated, err := repo.UpdateFields(context.Background(), stale, map[string]bool{"certhash": true})
	require.NoError(t, err)
	require.True(t, updated)

	var (
		hostname, instance, cert string
		connected                bool
	)
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT hostname, mpsinstance, connectionstatus, certhash FROM devices WHERE guid = ?", "guid1").Scan(&hostname, &instance, &connected, &cert))
	assert.Equal(t, "host", hostname)
	assert.Equal(t, "console-new", instance)
	assert.True(t, connected)
	assert.Equal(t, "new-cert", cert)
}

func ptr[T any](v T) *T { return &v }
