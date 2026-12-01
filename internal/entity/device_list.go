package entity

import (
	"encoding/json"
	"strconv"
	"strings"
)

const (
	DeviceSKUColumn         = "skutype"
	DeviceVersionSortColumn = "fwversionsort"
	DeviceSKU               = "skuType"
	DeviceOS                = "os"
	DeviceAMTVersion        = "amtVersion"
	DeviceMode              = "currentMode"
	DeviceLMS               = "lmsInstalled"
)

// DeviceFilter is a validated predicate or a group of predicates.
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

// DeviceListQuery contains a validated page size. A zero Top requests no rows.
type DeviceListQuery struct {
	Hostname, FriendlyName, Tags, TagMethod string
	Managed, Discovered                     bool
	Filter                                  *DeviceFilter
	Order                                   []DeviceSort
	Top, Skip                               int
	Count                                   bool
}

// DeviceListColumn maps public sort and filter names to fixed storage names.
func DeviceListColumn(field string) string {
	switch field {
	case DeviceSKU:
		return DeviceSKUColumn
	case DeviceOS:
		return "os"
	case DeviceAMTVersion:
		return "fwversion"
	case DeviceMode:
		return "activationtype"
	case DeviceLMS:
		return "lmsinstalled"
	case "hostname":
		return "sorthostname"
	case "friendlyName":
		return "sortfriendlyname"
	case "mpsInstance":
		return "sortmpsinstance"
	case "mpsusername":
		return "sortmpsusername"
	case "dnsSuffix":
		return "sortdnssuffix"
	case "connectionStatus":
		return "connectionstatus"
	case "guid":
		return "guid"
	default:
		return ""
	}
}

// DeviceListFields derives the indexed projection from the final device record.
// A null LMS value means unknown. Inventory SKU is always set, including for
// old or incomplete inventory, so it can also mark a completed backfill.
func DeviceListFields(d *Device) map[string]any {
	var info struct {
		FWSku        string
		OSDistro     string
		OSName       string
		FWVersion    string
		CurrentMode  string
		LMSInstalled *bool
	}

	_ = json.Unmarshal([]byte(d.DeviceInfo), &info)

	sku := "none"

	if bits, err := strconv.ParseUint(info.FWSku, 10, 64); err == nil {
		switch {
		case bits&0x10 != 0:
			sku = "ism"
		case bits&0x08 != 0:
			sku = "vpro"
		}
	}

	os := info.OSDistro
	if strings.TrimSpace(os) == "" {
		os = info.OSName
	}

	mode := strings.ToLower(strings.TrimSpace(info.CurrentMode))
	switch mode {
	case "admin", "admin control mode":
		mode = "acm"
	case "client", "client control mode":
		mode = "ccm"
	case "", "not activated", "pre-provisioning state":
		mode = "notactivated"
	}

	var lms any
	if info.LMSInstalled != nil {
		lms = *info.LMSInstalled
	}

	version := strings.ToLower(info.FWVersion)

	return map[string]any{
		DeviceSKUColumn: sku, "os": strings.ToLower(os),
		"fwversion": version, DeviceVersionSortColumn: deviceVersionSortKey(version),
		"activationtype": mode, "lmsinstalled": lms,
		"sorthostname": strings.ToLower(d.Hostname), "sortfriendlyname": strings.ToLower(d.FriendlyName),
		"sortmpsinstance": strings.ToLower(d.MPSInstance), "sortmpsusername": strings.ToLower(d.MPSUsername),
		"sortdnssuffix": strings.ToLower(d.DNSSuffix),
	}
}

// deviceVersionSortKey encodes each segment's digit count before its digits.
// The separator sorts before the length prefix, so shorter equal prefixes
// precede their extensions. No conversion to a fixed-width number is needed.
func deviceVersionSortKey(version string) string {
	if version == "" {
		return ""
	}

	var key strings.Builder

	for part := range strings.SplitSeq(version, ".") {
		part = strings.TrimLeft(part, "0")
		key.WriteString(strings.Repeat("1", len(part)))
		key.WriteByte('0')
		key.WriteString(part)
		key.WriteByte('/')
	}

	return key.String()
}
