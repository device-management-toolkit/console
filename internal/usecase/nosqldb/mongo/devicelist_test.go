package mongo

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/device-management-toolkit/console/internal/entity"
)

func TestDeviceListFilter_TenantOnly(t *testing.T) {
	t.Parallel()

	require.Equal(t, bson.M{fieldTenantID: "t1"}, deviceListFilter("t1", entity.DeviceListQuery{}))
}

func TestDeviceListFilter_CombinesEveryFilterWithAnd(t *testing.T) {
	t.Parallel()

	got := deviceListFilter("t1", entity.DeviceListQuery{
		State:        entity.DeviceStateDiscovered,
		Tags:         []string{"lab", "a.b"},
		MatchAllTags: true,
		Filter:       &entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: entity.FilterAMTVersionPrefix, Text: "16.1"}},
	})

	require.Equal(t, "t1", got[fieldTenantID])
	require.Equal(t, bson.A{
		discoveredStateFilter(),
		// Tag text is quoted, so "a.b" can't match "aXb".
		bson.M{opAnd: bson.A{
			bson.M{fieldTags: bson.M{opRegex: "(^|,)lab(,|$)"}},
			bson.M{fieldTags: bson.M{opRegex: `(^|,)a\.b(,|$)`}},
		}},
		bson.M{fieldDeviceInfo: bson.M{opRegex: `"fwVersion":"16\.1`, opOptions: "i"}},
	}, got[opAnd])
}

func TestDeviceListFilter_ManagedTabExcludesDiscovered(t *testing.T) {
	t.Parallel()

	got := deviceListFilter("t1", entity.DeviceListQuery{State: entity.DeviceStateActivated})

	require.Equal(t, bson.A{bson.M{opNor: bson.A{discoveredStateFilter()}}}, got[opAnd])
}

func TestFilterDocument(t *testing.T) {
	t.Parallel()

	windows := entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: entity.FilterOSContains, Text: "win(11)"}}
	lms := entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: entity.FilterLMSInstalled, LMSInstalled: true}}
	acm := entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: entity.FilterControlMode, ControlMode: entity.ControlModeACM}}

	require.Equal(t, bson.M{opOr: bson.A{
		reportedMatch(`"osDistro":"[^"]*win\(11\)`),
		bson.M{opAnd: bson.A{
			bson.M{fieldDeviceInfo: bson.M{"$not": bson.Regex{Pattern: `"osDistro":"[^"]`}}},
			reportedMatch(`"osName":"[^"]*win\(11\)`),
		}},
	}}, filterDocument(windows))

	require.Equal(t, bson.M{opAnd: bson.A{reportedMatch(`"lmsInstalled":true\b`), controlModeFilter(entity.ControlModeACM)}},
		filterDocument(entity.DeviceFilter{Op: entity.DeviceFilterOpAnd, Operands: []entity.DeviceFilter{lms, acm}}))

	require.Equal(t, bson.M{"$expr": skuTypeExpr(entity.SKUTypeISM)},
		filterDocument(entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: entity.FilterSKUType, SKUType: entity.SKUTypeISM}}))
}
