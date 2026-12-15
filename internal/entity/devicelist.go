package entity

// DeviceState narrows a device list to the Managed or the Discovered tab.
type DeviceState int

const (
	DeviceStateAll DeviceState = iota
	// DeviceStateActivated is every managed device: anything not left in Discovered.
	DeviceStateActivated
	// DeviceStateDiscovered is a device found by discovery and not yet moved to Managed.
	DeviceStateDiscovered
)

// DeviceListQuery is one page of the device list. Every filter set here is
// combined with AND.
type DeviceListQuery struct {
	Top, Skip    int
	OrderBy      DeviceOrderBy
	State        DeviceState
	Tags         []string
	MatchAllTags bool
	// Filter is the parsed $filter, or nil for none.
	Filter *DeviceFilter
}

// DeviceFilterOp says whether a DeviceFilter is a single term or joins its operands.
type DeviceFilterOp int

const (
	DeviceFilterOpTerm DeviceFilterOp = iota
	DeviceFilterOpAnd
	DeviceFilterOpOr
)

// DeviceFilter is a $filter expression: one term, or operands joined with and/or.
type DeviceFilter struct {
	Op       DeviceFilterOp
	Operands []DeviceFilter // DeviceFilterOpAnd and DeviceFilterOpOr only
	Term     DeviceFilterTerm
}

// DeviceFilterField names what a $filter term tests. Each is read from the
// deviceinfo rpc-go reported, except control mode, which has its own column.
type DeviceFilterField int

const (
	// FilterSKUType is skuType eq vPro|ISM|none, from the fwSku bits.
	FilterSKUType DeviceFilterField = iota + 1
	// FilterControlMode is currentMode eq ACM|CCM|notActivated.
	FilterControlMode
	// FilterLMSInstalled is lmsInstalled eq true|false.
	FilterLMSInstalled
	// FilterOSContains is contains(os,'text') on osDistro, or osName when osDistro is empty.
	FilterOSContains
	// FilterAMTVersionPrefix is startswith(amtVersion,'text') on fwVersion.
	FilterAMTVersionPrefix
)

// DeviceFilterTerm is one $filter test. Only the value its Field uses is set.
type DeviceFilterTerm struct {
	Field        DeviceFilterField
	SKUType      SKUType
	ControlMode  ControlMode
	LMSInstalled bool
	// Text is the lowercase operand of FilterOSContains and FilterAMTVersionPrefix.
	Text string
}

// SKUType is the product family from the fwSku bits: ISM when 0x10 is set,
// vPro when 0x08 is, otherwise none (non-vPro).
type SKUType int

const (
	SKUTypeVPro SKUType = iota + 1
	SKUTypeISM
	SKUTypeNone
)

// ControlMode is the AMT control mode from currentmode: ACM for admin control
// mode, CCM for client, notActivated when empty, "not activated" or
// "pre-provisioning state".
type ControlMode int

const (
	ControlModeACM ControlMode = iota + 1
	ControlModeCCM
	ControlModeNotActivated
)
