package entity

import "time"

// TimestampLayout is RFC 3339 with fixed-width nanoseconds, so the strings
// sort as text. time.RFC3339Nano drops trailing zeros.
const TimestampLayout = "2006-01-02T15:04:05.000000000Z07:00"

// Timestamp formats t in UTC with TimestampLayout.
func Timestamp(t time.Time) string {
	return t.UTC().Format(TimestampLayout)
}

// Device.ConnectionType values. A device provisioned with MPS credentials
// reaches Console over CIRA; otherwise Console manages it directly.
const (
	ConnectionTypeCIRA   = "CIRA"
	ConnectionTypeDirect = "Direct"
)

// BSON tags are lowercase to match the mongo-driver codec default — do not
// change to camelCase or existing data won't decode.
type Device struct {
	ConnectionStatus bool       `bson:"connectionstatus"`
	MPSInstance      string     `bson:"mpsinstance"`
	Hostname         string     `bson:"hostname"`
	GUID             string     `bson:"guid"`
	ID               string     `bson:"id"`             // app-generated surrogate key; stable, immutable
	CreatedDate      string     `bson:"createddate"`    // server-set insert timestamp (TimestampLayout, UTC); immutable
	LastUpdated      string     `bson:"lastupdated"`    // server-set on insert + refreshed on record edits (TimestampLayout, UTC); NOT touched by heartbeats
	ProductType      string     `bson:"producttype"`    // manageability SKU (vPro/ISM)
	ConnectionType   string     `bson:"connectiontype"` // device connection type (CIRA/Direct)
	IsDeleted        bool       `bson:"isdeleted"`      // soft-delete flag; hidden from every read while set
	DeletedDate      string     `bson:"deleteddate"`    // server-set by SoftDelete (TimestampLayout, UTC); cleared on restore
	MPSUsername      string     `bson:"mpsusername"`
	Tags             string     `bson:"tags"`
	TenantID         string     `bson:"tenantid"`
	FriendlyName     string     `bson:"friendlyname"`
	DNSSuffix        string     `bson:"dnssuffix"`
	LastConnected    *time.Time `bson:"lastconnected"`
	LastSeen         *time.Time `bson:"lastseen"`
	LastDisconnected *time.Time `bson:"lastdisconnected"`
	DeviceInfo       string     `bson:"deviceinfo"`
	Username         string     `bson:"username"`
	Password         string     `bson:"password"`
	MPSPassword      *string    `bson:"mpspassword"`
	MEBXPassword     *string    `bson:"mebxpassword"`
	UseTLS           bool       `bson:"usetls"`
	AllowSelfSigned  bool       `bson:"allowselfsigned"`
	CertHash         *string    `bson:"certhash"`
	// Queryable mirrors of the matching deviceinfo JSON fields, synced on every insert/update.
	CurrentMode string `bson:"currentmode"`
	Discovered  *bool  `bson:"discovered"`
}

type Explorer struct {
	XMLInput  string
	XMLOutput string
}
