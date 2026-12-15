package sqldb_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	"github.com/device-management-toolkit/console/internal/usecase/sqldb"
)

type listSeed struct {
	guid, tenant, tags, deviceInfo string
	currentMode                    *string
	discovered                     bool
}

func seedList(t *testing.T, dbConn *sql.DB, rows ...listSeed) {
	t.Helper()

	for _, r := range rows {
		tenant := r.tenant
		if tenant == "" {
			tenant = "tenant1"
		}

		_, err := dbConn.ExecContext(context.Background(),
			`INSERT INTO devices (guid, tenantid, tags, deviceinfo, currentmode, discovered) VALUES (?, ?, ?, ?, ?, ?)`,
			r.guid, tenant, r.tags, r.deviceInfo, r.currentMode, r.discovered)
		require.NoError(t, err)
	}
}

func filterTerm(t entity.DeviceFilterTerm) *entity.DeviceFilter {
	return &entity.DeviceFilter{Term: t}
}

func filterJoin(op entity.DeviceFilterOp, fs ...*entity.DeviceFilter) *entity.DeviceFilter {
	f := &entity.DeviceFilter{Op: op}
	for _, x := range fs {
		f.Operands = append(f.Operands, *x)
	}

	return f
}

func TestDeviceRepo_List_Filter(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	// Subtests share this :memory: database, which lives on one connection.
	dbConn.SetMaxOpenConns(1)
	t.Cleanup(func() { dbConn.Close() })

	acm, ccm, pre := "admin control mode", "client control mode", "pre-provisioning state"
	seedList(t, dbConn,
		// vPro (0x4008), Windows, AMT 16, LMS installed, ACM.
		listSeed{
			guid: "g1", tags: "lab,floor2", currentMode: &acm,
			deviceInfo: `{"fwSku":"16392","fwVersion":"16.1.30","osName":"windows","osDistro":"Windows 11 Enterprise","lmsInstalled":true}`,
		},
		// ISM (0x4010), Ubuntu, AMT 18, no LMS, CCM.
		listSeed{
			guid: "g2", tags: "kiosk", currentMode: &ccm,
			deviceInfo: `{"fwSku":"16400","fwVersion":"18.1.18","osName":"linux","osDistro":"Ubuntu 24.04 LTS","lmsInstalled":false}`,
		},
		// none (0x4000); osDistro is empty so osName counts; discovered; pre-provisioning.
		listSeed{
			guid: "g3", tags: "lab", discovered: true, currentMode: &pre,
			deviceInfo: `{"fwSku":"16384","fwVersion":"16.0.5","osName":"windows","osDistro":""}`,
		},
		// Nothing reported.
		listSeed{guid: "g4"},
		// Unreadable deviceinfo must not fail the query.
		listSeed{guid: "g5", deviceInfo: "not json"},
		listSeed{
			guid: "g6", tenant: "tenant2", currentMode: &acm,
			deviceInfo: `{"fwSku":"16392","osDistro":"Windows 11 Enterprise"}`,
		},
	)

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, false), mocks.NewMockLogger(nil))

	vpro := filterTerm(entity.DeviceFilterTerm{Field: entity.FilterSKUType, SKUType: entity.SKUTypeVPro})
	ism := filterTerm(entity.DeviceFilterTerm{Field: entity.FilterSKUType, SKUType: entity.SKUTypeISM})
	none := filterTerm(entity.DeviceFilterTerm{Field: entity.FilterSKUType, SKUType: entity.SKUTypeNone})
	windows := filterTerm(entity.DeviceFilterTerm{Field: entity.FilterOSContains, Text: "windows"})
	amt16 := filterTerm(entity.DeviceFilterTerm{Field: entity.FilterAMTVersionPrefix, Text: "16"})
	mode := func(m entity.ControlMode) *entity.DeviceFilter {
		return filterTerm(entity.DeviceFilterTerm{Field: entity.FilterControlMode, ControlMode: m})
	}

	tests := []struct {
		name      string
		q         entity.DeviceListQuery
		want      []string
		wantCount int
	}{
		{"no filter lists the tenant", entity.DeviceListQuery{}, []string{"g1", "g2", "g3", "g4", "g5"}, 5},
		{"skuType eq vPro", entity.DeviceListQuery{Filter: vpro}, []string{"g1"}, 1},
		{"skuType eq ISM", entity.DeviceListQuery{Filter: ism}, []string{"g2"}, 1},
		{"skuType eq none", entity.DeviceListQuery{Filter: none}, []string{"g3"}, 1},
		{"currentMode eq ACM", entity.DeviceListQuery{Filter: mode(entity.ControlModeACM)}, []string{"g1"}, 1},
		{"currentMode eq CCM", entity.DeviceListQuery{Filter: mode(entity.ControlModeCCM)}, []string{"g2"}, 1},
		{"currentMode eq notActivated includes pre-provisioning and unset", entity.DeviceListQuery{Filter: mode(entity.ControlModeNotActivated)}, []string{"g3", "g4", "g5"}, 3},
		{"lmsInstalled eq true", entity.DeviceListQuery{Filter: filterTerm(entity.DeviceFilterTerm{Field: entity.FilterLMSInstalled, LMSInstalled: true})}, []string{"g1"}, 1},
		{"lmsInstalled eq false leaves out devices that did not report it", entity.DeviceListQuery{Filter: filterTerm(entity.DeviceFilterTerm{Field: entity.FilterLMSInstalled})}, []string{"g2"}, 1},
		{"contains(os) uses osDistro, then osName when empty", entity.DeviceListQuery{Filter: windows}, []string{"g1", "g3"}, 2},
		{"contains(os) ignores case", entity.DeviceListQuery{Filter: filterTerm(entity.DeviceFilterTerm{Field: entity.FilterOSContains, Text: "ubuntu"})}, []string{"g2"}, 1},
		{"contains(os) treats % literally", entity.DeviceListQuery{Filter: filterTerm(entity.DeviceFilterTerm{Field: entity.FilterOSContains, Text: "%"})}, []string{}, 0},
		{"startswith(amtVersion)", entity.DeviceListQuery{Filter: amt16}, []string{"g1", "g3"}, 2},
		{"startswith(amtVersion) is a prefix", entity.DeviceListQuery{Filter: filterTerm(entity.DeviceFilterTerm{Field: entity.FilterAMTVersionPrefix, Text: "1.18"})}, []string{}, 0},
		{"and", entity.DeviceListQuery{Filter: filterJoin(entity.DeviceFilterOpAnd, windows, amt16, vpro)}, []string{"g1"}, 1},
		{"or", entity.DeviceListQuery{Filter: filterJoin(entity.DeviceFilterOpOr, ism, none)}, []string{"g2", "g3"}, 2},
		{"and inside or", entity.DeviceListQuery{Filter: filterJoin(entity.DeviceFilterOpOr, filterJoin(entity.DeviceFilterOpAnd, windows, none), ism)}, []string{"g2", "g3"}, 2},
		{"filter with the Discovered tab", entity.DeviceListQuery{Filter: windows, State: entity.DeviceStateDiscovered}, []string{"g3"}, 1},
		{"filter with the Managed tab", entity.DeviceListQuery{Filter: windows, State: entity.DeviceStateActivated}, []string{"g1"}, 1},
		{"filter with tags", entity.DeviceListQuery{Filter: amt16, Tags: []string{"floor2"}}, []string{"g1"}, 1},
		{"tags with the Managed tab", entity.DeviceListQuery{Tags: []string{"lab"}, State: entity.DeviceStateActivated}, []string{"g1"}, 1},
		{"any tag", entity.DeviceListQuery{Tags: []string{"kiosk", "floor2"}}, []string{"g1", "g2"}, 2},
		{"every tag", entity.DeviceListQuery{Tags: []string{"lab", "floor2"}, MatchAllTags: true}, []string{"g1"}, 1},
		{"tag _ is not a wildcard", entity.DeviceListQuery{Tags: []string{"l_b"}}, []string{}, 0},
		{"count covers every page", entity.DeviceListQuery{Filter: windows, Top: 1, Skip: 1}, []string{"g3"}, 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, count, err := repo.List(context.Background(), "tenant1", tc.q)
			require.NoError(t, err)
			assert.Equal(t, tc.want, deviceGUIDs(got))
			assert.Equal(t, tc.wantCount, count)
		})
	}
}

func TestDeviceRepo_List_Error(t *testing.T) {
	t.Parallel()

	dbConn := setupDeviceTable(t)
	defer dbConn.Close()

	repo := sqldb.NewDeviceRepo(CreateSQLConfig(dbConn, true), mocks.NewMockLogger(nil))

	_, _, err := repo.List(context.Background(), "tenant1", entity.DeviceListQuery{Tags: []string{"x"}})
	require.Error(t, err)

	var dbErr repoerrors.DatabaseError

	assert.True(t, errors.As(err, &dbErr))
}
