package v1

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity"
)

func filterOf(t entity.DeviceFilterTerm) entity.DeviceFilter { return entity.DeviceFilter{Term: t} }

func TestParseDeviceFilter(t *testing.T) {
	t.Parallel()

	vpro := filterOf(entity.DeviceFilterTerm{Field: entity.FilterSKUType, SKUType: entity.SKUTypeVPro})
	ism := filterOf(entity.DeviceFilterTerm{Field: entity.FilterSKUType, SKUType: entity.SKUTypeISM})
	windows := filterOf(entity.DeviceFilterTerm{Field: entity.FilterOSContains, Text: "windows"})
	amt16 := filterOf(entity.DeviceFilterTerm{Field: entity.FilterAMTVersionPrefix, Text: "16"})

	tests := []struct {
		name  string
		input string
		want  *entity.DeviceFilter
	}{
		{"empty is no filter", "  ", nil},
		{"skuType", "skuType eq 'vPro'", &vpro},
		{"skuType none", "skuType eq 'none'", &entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: entity.FilterSKUType, SKUType: entity.SKUTypeNone}}},
		{"names and values ignore case", "SKUTYPE EQ 'ism'", &ism},
		{"currentMode", "currentMode eq 'notActivated'", &entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: entity.FilterControlMode, ControlMode: entity.ControlModeNotActivated}}},
		{"lmsInstalled", "lmsInstalled eq false", &entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: entity.FilterLMSInstalled}}},
		{"contains lowercases the text", "contains(os,'Windows')", &windows},
		{"'' is a quote", "contains(os,'O''Brien')", &entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: entity.FilterOSContains, Text: "o'brien"}}},
		{"startswith", "startswith( amtVersion , '16' )", &amt16},
		{"and binds tighter than or", "skuType eq 'ISM' or skuType eq 'vPro' and contains(os,'windows')", &entity.DeviceFilter{
			Op: entity.DeviceFilterOpOr, Operands: []entity.DeviceFilter{ism, {Op: entity.DeviceFilterOpAnd, Operands: []entity.DeviceFilter{vpro, windows}}},
		}},
		{"parentheses group", "(skuType eq 'ISM' or skuType eq 'vPro') and startswith(amtVersion,'16')", &entity.DeviceFilter{
			Op: entity.DeviceFilterOpAnd, Operands: []entity.DeviceFilter{{Op: entity.DeviceFilterOpOr, Operands: []entity.DeviceFilter{ism, vpro}}, amt16},
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := parseDeviceFilter(tc.input)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestParseDeviceFilter_Rejects(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		"password eq 'x'",
		"skuType eq 'gold'",
		"skuType ne 'vPro'",
		"lmsInstalled eq maybe",
		"contains(hostname,'a')",
		"startswith(amtVersion,16)",
		"contains(os,'unterminated)",
		"(skuType eq 'ISM'",
		"skuType eq 'ISM' and",
		"skuType eq 'ISM' skuType eq 'vPro'",
		"'vPro' eq skuType",
		strings.Repeat("(", maxFilterLength+1),
	} {
		_, err := parseDeviceFilter(input)
		require.Truef(t, errors.Is(err, ErrInvalidFilter), "%q: %v", input, err)
	}
}
