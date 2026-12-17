package entity

// DeviceSortField names a device field a device list can be ordered by. Each
// value is also the field's SQL column and BSON key.
type DeviceSortField string

const (
	DeviceSortGUID             DeviceSortField = "guid"
	DeviceSortHostname         DeviceSortField = "hostname"
	DeviceSortConnectionStatus DeviceSortField = "connectionstatus"
)

// DeviceOrderBy is the sort order of a device list. The zero value is the
// default order: guid ascending.
type DeviceOrderBy struct {
	Field      DeviceSortField
	Descending bool
}

// Column returns the storage column to sort on. Only the known fields are
// returned; an empty or unknown field falls back to guid, so no other text
// can reach a query.
func (o DeviceOrderBy) Column() string {
	switch o.Field {
	case DeviceSortHostname, DeviceSortConnectionStatus:
		return string(o.Field)
	case DeviceSortGUID:
		return string(DeviceSortGUID)
	default:
		return string(DeviceSortGUID)
	}
}

// TieBreak reports whether the list needs guid ascending as a second sort key:
// true whenever the primary column is not guid, so equal values keep a stable
// order across pages.
func (o DeviceOrderBy) TieBreak() bool {
	return o.Column() != string(DeviceSortGUID)
}
