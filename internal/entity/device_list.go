package entity

const (
	DeviceSKU        = "skuType"
	DeviceOS         = "os"
	DeviceAMTVersion = "amtVersion"
	DeviceMode       = "currentMode"
	DeviceLMS        = "lmsInstalled"
)

type DeviceFilter struct {
	Operator string
	Field    string
	Value    string
	Children []*DeviceFilter
}

type DeviceSort struct {
	Field      string
	Descending bool
}

type DeviceListQuery struct {
	Hostname, FriendlyName, Tags, TagMethod string
	Managed, Discovered                     bool
	Filter                                  *DeviceFilter
	Order                                   []DeviceSort
	Top, Skip                               int
	Count                                   bool
}

func DeviceSortColumn(field string) string {
	switch field {
	case DeviceSKU, DeviceOS, DeviceAMTVersion, DeviceMode, DeviceLMS:
		return field
	case "hostname", "guid", "friendlyName", "mpsInstance", "mpsusername", "dnsSuffix", "connectionStatus":
		return field
	default:
		return ""
	}
}
