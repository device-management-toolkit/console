package entity_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity"
)

func TestDeviceListColumn(t *testing.T) {
	t.Parallel()

	for field, column := range map[string]string{
		entity.DeviceSKU: "skutype", entity.DeviceOS: "os", entity.DeviceAMTVersion: "fwversion",
		entity.DeviceMode: "activationtype", entity.DeviceLMS: "lmsinstalled",
		"hostname": "sorthostname", "friendlyName": "sortfriendlyname", "mpsInstance": "sortmpsinstance",
		"mpsusername": "sortmpsusername", "dnsSuffix": "sortdnssuffix", "connectionStatus": "connectionstatus",
		"guid": "guid", "unsupported": "",
	} {
		require.Equal(t, column, entity.DeviceListColumn(field), field)
	}
}

func TestDeviceListFields(t *testing.T) {
	t.Parallel()

	device := &entity.Device{
		Hostname: "HOST", FriendlyName: "My Device", MPSInstance: "INSTANCE",
		MPSUsername: "ACCOUNT", DNSSuffix: "LAB.EXAMPLE",
		DeviceInfo: `{"fwSku":"24","osDistro":"Ubuntu 24.04","osName":"LINUX","fwVersion":"16.10","currentMode":" Client Control Mode ","lmsInstalled":false}`,
	}
	fields := entity.DeviceListFields(device)
	require.Equal(t, map[string]any{
		"skutype": "ism", "os": "ubuntu 24.04", "fwversion": "16.10",
		"fwversionsort": "11016/11010/", "activationtype": "ccm", "lmsinstalled": false,
		"sorthostname": "host", "sortfriendlyname": "my device", "sortmpsinstance": "instance",
		"sortmpsusername": "account", "sortdnssuffix": "lab.example",
	}, fields)

	device.DeviceInfo = `{"fwSku":"8","osName":"LINUX","fwVersion":"16.2","currentMode":"Admin","lmsInstalled":true}`
	fallback := entity.DeviceListFields(device)
	require.Equal(t, "vpro", fallback["skutype"])
	require.Equal(t, "linux", fallback["os"])
	require.Equal(t, "acm", fallback["activationtype"])
	require.Equal(t, true, fallback["lmsinstalled"])
	require.Less(t, fallback[entity.DeviceVersionSortColumn], fields[entity.DeviceVersionSortColumn])

	empty := entity.DeviceListFields(&entity.Device{})
	require.Equal(t, "none", empty["skutype"])
	require.Equal(t, "notactivated", empty["activationtype"])
	require.Equal(t, "", empty[entity.DeviceVersionSortColumn])
	require.Nil(t, empty["lmsinstalled"])
}
