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

	_, err = dbConn.ExecContext(context.Background(), `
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
			lastseen TEXT
		);
	`)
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

			devices, err := repo.Get(context.Background(), tc.top, tc.skip, tc.tenantID)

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

				_, err = dbConn.ExecContext(context.Background(), `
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
						lastseen TEXT
					);
				`)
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

			_, err = dbConn.ExecContext(context.Background(), `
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
                    deviceinfo TEXT NOT NULL DEFAULT ''
                );
            `)
			require.NoError(t, err)

			tc.setup(dbConn)

			sqlConfig := &db.SQL{
				Builder:    squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
				Pool:       dbConn,
				IsEmbedded: true,
			}

			repo := sqldb.NewDeviceRepo(sqlConfig, mocks.NewMockLogger(nil))

			devices, err := repo.GetByTags(context.Background(), tc.tags, tc.method, tc.limit, tc.offset, tc.tenantID)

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

			_, err = dbConn.ExecContext(context.Background(), `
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
					certhash TEXT NOT NULL DEFAULT ''
				);
			`)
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

			_, err = dbConn.ExecContext(context.Background(), `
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
					discovered BOOLEAN
				);
			`)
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
		"SELECT hostname, mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid1").
		Scan(&hostname, &instance, &connected))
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

			_, err = dbConn.ExecContext(context.Background(), `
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
					certhash TEXT NOT NULL DEFAULT ''
                );
            `)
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

	result, err := repo.GetActivated(context.Background(), 0, 0, "tenant1")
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

	result, err := repo.GetDiscovered(context.Background(), 0, 0, "tenant1")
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

func TestDeviceRepo_SetAndClearConnectionInstance(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	_, err := dbConn.ExecContext(context.Background(),
		`INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"guid-instance", "host", "", "", false, "mpsuser", "tenant1", "friendly", "dns", "info")
	require.NoError(t, err)

	mockLog := mocks.NewMockLogger(nil)
	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mockLog)

	require.NoError(t, repo.SetConnectionInstance(context.Background(), "guid-instance", "console-1"))

	var (
		instance  string
		connected bool
	)
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid-instance").Scan(&instance, &connected))
	assert.Equal(t, "console-1", instance)
	assert.True(t, connected)

	// A stale connection from another instance must not clear this instance.
	require.NoError(t, repo.ClearConnectionInstance(context.Background(), "guid-instance", "console-2"))
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid-instance").Scan(&instance, &connected))
	assert.Equal(t, "console-1", instance)
	assert.True(t, connected)

	require.NoError(t, repo.ClearConnectionInstance(context.Background(), "guid-instance", "console-1"))
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid-instance").Scan(&instance, &connected))
	assert.Equal(t, "", instance)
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

	_, err := dbConn.ExecContext(context.Background(),
		`INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"guid-one", "host", "", "console-1", true, "mpsuser", "tenant1", "friendly", "dns", "info")
	require.NoError(t, err)
	_, err = dbConn.ExecContext(context.Background(),
		`INSERT INTO devices (guid, hostname, tags, mpsinstance, connectionstatus, mpsusername, tenantid, friendlyname, dnssuffix, deviceinfo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"guid-two", "host", "", "console-2", true, "mpsuser", "tenant1", "friendly", "dns", "info")
	require.NoError(t, err)

	mockLog := mocks.NewMockLogger(nil)
	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mockLog)
	require.NoError(t, repo.ClearInstanceStatus(context.Background(), "console-1"))

	var (
		instance  string
		connected bool
	)
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid-one").Scan(&instance, &connected))
	assert.Equal(t, "", instance)
	assert.False(t, connected)
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT mpsinstance, connectionstatus FROM devices WHERE guid = ?", "guid-two").Scan(&instance, &connected))
	assert.Equal(t, "console-2", instance)
	assert.True(t, connected)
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

	stale := &entity.Device{
		GUID:             "guid1",
		TenantID:         "tenant1",
		Hostname:         "host",
		MPSInstance:      "console-old",
		ConnectionStatus: false,
		CertHash:         ptr("new-cert"),
	}
	updated, err := repo.UpdateFields(context.Background(), stale, map[string]bool{"certhash": true})
	require.NoError(t, err)
	require.True(t, updated)

	var (
		instance  string
		connected bool
		cert      string
	)
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		"SELECT mpsinstance, connectionstatus, certhash FROM devices WHERE guid = ?", "guid1").
		Scan(&instance, &connected, &cert))
	assert.Equal(t, "console-new", instance)
	assert.True(t, connected)
	assert.Equal(t, "new-cert", cert)
}

func ptr[T any](v T) *T { return &v }
