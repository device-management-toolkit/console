package wsman

import (
	"encoding/base64"
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/power"
)

func TestBuildRPETLVParams(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		tlvMask int
	}{
		{"TPM Clear only (0x40)", 0x40},
		{"BIOS Reload only (0x4000000)", 0x4000000},
		{"Clear BIOS NVM only (0x2000000)", 0x2000000},
		{"SSD secure erase only (0x04)", 0x04},
		{"TPM + SSD + BIOS NVM + BIOS Reload combined", 0x40 | 0x04 | 0x2000000 | 0x4000000},
	} {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			encoded, numParams, err := buildRPETLVParams(tc.tlvMask, RPECredentials{})
			require.NoError(t, err)
			assert.Equal(t, 1, numParams)

			raw, err := base64.StdEncoding.DecodeString(encoded)
			require.NoError(t, err)
			require.Len(t, raw, 12)
			assert.Equal(t, uint32(tc.tlvMask), binary.LittleEndian.Uint32(raw[8:12]))
		})
	}
}

func TestBuildRPETLVParamsCredentials(t *testing.T) {
	t.Parallel()

	encoded, count, err := buildRPETLVParams(4, RPECredentials{SSDPassword: "master-password"})
	require.NoError(t, err)
	require.Equal(t, 2, count)

	raw, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "master-password")
}

func TestSelectRPEPowerAction(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		state        int
		expectsPower power.PowerState
	}{
		{
			name:         "off hard selects power on (2)",
			state:        currentPowerStateOffHard,
			expectsPower: power.PowerOn,
		},
		{
			name:         "off soft selects power on (2)",
			state:        currentPowerStateOffSoft,
			expectsPower: power.PowerOn,
		},
		{
			name:         "off soft graceful selects power on (2)",
			state:        currentPowerStatePowerOffSoftGraceful,
			expectsPower: power.PowerOn,
		},
		{
			name:         "off hard graceful selects power on (2)",
			state:        currentPowerStatePowerOffHardGraceful,
			expectsPower: power.PowerOn,
		},
		{
			name:         "on selects hard cycle (5)",
			state:        2,
			expectsPower: power.PowerCycleOffHard,
		},
		{
			name:         "sleep selects hard cycle (5)",
			state:        3,
			expectsPower: power.PowerCycleOffHard,
		},
	}

	for _, tc := range tests {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.expectsPower, selectRPEPowerAction(tc.state))
		})
	}
}
