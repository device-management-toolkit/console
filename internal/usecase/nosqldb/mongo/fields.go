package mongo

// BSON field-name constants for keys used as filter, sort, or index keys —
// a typo would silently produce a query that never matches.
// Write-only $set keys live next to their entity Update method as raw strings.
const (
	fieldTenantID             = "tenantid"
	fieldGUID                 = "guid"
	fieldID                   = "id"
	fieldDeviceInfo           = "deviceinfo"
	fieldPassword             = "password"
	fieldMEBXPassword         = "mebxpassword"
	fieldMPSInstance          = "mpsinstance"
	fieldProfileName          = "profilename"
	fieldConfigName           = "configname"
	fieldDomainSuffix         = "domainsuffix"
	fieldTags                 = "tags"
	fieldIEEE8021xProfileName = "ieee8021xprofilename"
	fieldWirelessProfileName  = "wirelessprofilename"
	fieldPriority             = "priority"
	fieldWiredInterface       = "wiredinterface"
	fieldCurrentMode          = "currentmode"
	fieldDiscovered           = "discovered"
	fieldIsDeleted            = "isdeleted"
	fieldDeletedDate          = "deleteddate"
	fieldCreatedDate          = "createddate"
)

const (
	opSet     = "$set"
	opLiteral = "$literal"
	opEq      = "$eq"
	opIfNull  = "$ifNull"
	opRegex   = "$regex"
	opExists  = "$exists"
	opIn      = "$in"
	opNor     = "$nor"
	opOr      = "$or"
	opNe      = "$ne"
)
