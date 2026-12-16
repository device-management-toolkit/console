package v1

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseDeviceFilter(t *testing.T) {
	t.Parallel()

	for _, value := range []string{
		"skuType eq 'vPro'", "currentMode eq 'CCM'", "lmsInstalled eq false",
		"contains(os,'O''Brien')", "startswith(amtVersion,'16.1')",
		"(skuType eq 'ISM' or skuType eq 'vPro') and lmsInstalled eq true",
	} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			filter, err := parseDeviceFilter(value)
			require.NoError(t, err)
			require.NotNil(t, filter)
		})
	}

	filter, err := parseDeviceFilter("skuType eq 'ISM' or skuType eq 'vPro' and lmsInstalled eq false")
	require.NoError(t, err)
	require.Equal(t, "or", filter.Operator)
	require.Equal(t, "and", filter.Children[1].Operator)
	filter, err = parseDeviceFilter("contains(os,'O''Brien')")
	require.NoError(t, err)
	require.Equal(t, "o'brien", filter.Value)
}

func TestParseDeviceFilterInvalid(t *testing.T) {
	t.Parallel()

	for _, value := range []string{
		"", "hostname eq 'host'", "skuType ne 'vPro'", "skuType eq 'other'",
		"currentMode eq 'Admin'", "lmsInstalled eq 'false'", "lmsInstalled eq falseXYZ",
		"contains(amtVersion,'16')", "startswith(os,'Ubuntu')", "not lmsInstalled eq true",
		"contains(os,'unterminated)", "(skuType eq 'vPro'", "skuType eq 'vPro')",
		"skuType eq 'vPro'and lmsInstalled eq true", "lmsInstalled eq true or",
		strings.Repeat("(", 65) + "lmsInstalled eq true" + strings.Repeat(")", 65),
		"contains(os,'" + strings.Repeat("x", 8192) + "')",
	} {
		t.Run(value[:min(len(value), 80)], func(t *testing.T) {
			t.Parallel()

			_, err := parseDeviceFilter(value)
			require.Error(t, err)
		})
	}
}
