package dto

import (
	"encoding/json"
	"time"
)

type DeviceCountResponse struct {
	Count int      `json:"totalCount"`
	Data  []Device `json:"data"`
}
type DeviceStatResponse struct {
	TotalCount        int `json:"totalCount"`
	ConnectedCount    int `json:"connectedCount"`
	DisconnectedCount int `json:"disconnectedCount"`
	ActivatedCount    int `json:"activatedCount"`
	DiscoveredCount   int `json:"discoveredCount"`
}

// RedirectStatus covers only the redirection sessions held by the Console instance that answers.
type RedirectStatus struct {
	IsKVMConnected  bool `json:"isKVMConnected"`
	IsSOLConnected  bool `json:"isSOLConnected"`
	IsIDERConnected bool `json:"isIDERConnected"`
}

type Device struct {
	ConnectionStatus bool        `json:"connectionStatus"`
	MPSInstance      string      `json:"mpsInstance"`
	Hostname         string      `json:"hostname"`
	GUID             string      `json:"guid"`
	MPSUsername      string      `json:"mpsusername"`
	Tags             []string    `json:"tags"`
	TenantID         string      `json:"tenantId"`
	FriendlyName     string      `json:"friendlyName"`
	DNSSuffix        string      `json:"dnsSuffix"`
	LastConnected    *time.Time  `json:"lastConnected,omitempty"`
	LastSeen         *time.Time  `json:"lastSeen,omitempty"`
	LastDisconnected *time.Time  `json:"lastDisconnected,omitempty"`
	DeviceInfo       *DeviceInfo `json:"deviceInfo,omitempty"`
	Username         string      `json:"username" binding:"max=16"`
	Password         string      `json:"password,omitempty"`
	MPSPassword      string      `json:"mpspassword,omitempty"`
	MEBXPassword     string      `json:"mebxpassword,omitempty"`
	UseTLS           bool        `json:"useTLS"`
	AllowSelfSigned  bool        `json:"allowSelfSigned"`
	CertHash         string      `json:"certHash"`
	// Server-managed. The readOnly tag marks them read-only in the generated
	// OpenAPI schema, since this struct is also the POST/PATCH request body.
	ID             string `json:"id,omitempty" readOnly:"true"`          // surrogate key
	CreatedDate    string `json:"createdDate,omitempty" readOnly:"true"` // set on insert
	LastUpdated    string `json:"lastUpdated,omitempty" readOnly:"true"` // set on insert + record edits
	ProductType    string `json:"productType,omitempty"`                 // manageability SKU (vPro/ISM)
	ConnectionType string `json:"connectionType,omitempty"`              // device connection type (CIRA/Direct)
	TestConnection bool   `json:"-"`                                     // request-only: POST ?testConnection=true
	// Management is computed on read for every device and is never stored.
	Management *Management `json:"management,omitempty"`
}

// Management says whether a discovered device can be managed. It is Eligible only
// when it supports ISM or vPro and is activated. Otherwise Reason says why:
// unsupported, notActivated, or unknown (discovery reported no AMT data).
type Management struct {
	Eligible bool   `json:"eligible"`
	Reason   string `json:"reason,omitempty"`
}

// MarshalJSON leaves the password properties out of the JSON output.
func (d Device) MarshalJSON() ([]byte, error) {
	type plain Device

	p := plain(d)
	p.Password, p.MPSPassword, p.MEBXPassword = "", "", ""

	return json.Marshal(p)
}

type DeviceInfo struct {
	FWVersion            string                     `json:"fwVersion"`
	FWBuild              string                     `json:"fwBuild"`
	FWSku                string                     `json:"fwSku"`
	Discovered           *bool                      `json:"discovered,omitempty"`
	GUIDUnresolved       *bool                      `json:"guidUnresolved,omitempty" readOnly:"true"` // server-set: guid is a placeholder until the AMT UUID is read
	FirstDiscovered      *time.Time                 `json:"firstDiscovered,omitempty"`
	CurrentMode          string                     `json:"currentMode"`
	Features             string                     `json:"features"`
	IPAddress            string                     `json:"ipAddress"`
	LastSynced           *time.Time                 `json:"lastSynced,omitempty"`
	LMSInstalled         *bool                      `json:"lmsInstalled,omitempty"`
	LMSVersion           string                     `json:"lmsVersion,omitempty"`
	TLSMode              string                     `json:"tlsMode,omitempty"`
	UPID                 map[string]json.RawMessage `json:"upid,omitempty"`
	AMTEnabledInBIOS     *bool                      `json:"amtEnabledInBIOS,omitempty"`
	MEInterfaceVersion   string                     `json:"meInterfaceVersion,omitempty"`
	DHCPEnabled          *bool                      `json:"dhcpEnabled,omitempty"`
	CertHashes           []string                   `json:"certHashes,omitempty"`
	OSName               string                     `json:"osName,omitempty"`
	OSVersion            string                     `json:"osVersion,omitempty"`
	OSDistro             string                     `json:"osDistro,omitempty"`
	DNSSuffixOS          string                     `json:"dnsSuffixOS,omitempty"`
	CPUModel             string                     `json:"cpuModel,omitempty"`
	SerialNumber         string                     `json:"serialNumber,omitempty"`
	OSIPAddress          string                     `json:"osIpAddress,omitempty"`
	EthernetAdapterCount *int                       `json:"ethernetAdapterCount,omitempty"`
	MonitorConnected     *bool                      `json:"monitorConnected,omitempty"`
	IEEE8021XEnabled     *bool                      `json:"ieee8021xEnabled,omitempty"`
	IsElevated           *bool                      `json:"isElevated,omitempty"`
	HECIAvailable        *bool                      `json:"heciAvailable,omitempty"`
	MENetwork            *MENetworkInfo             `json:"meNetwork,omitempty"`
	OSNetwork            *OSNetworkInfo             `json:"osNetwork,omitempty"`
	PlatformAdapters     *PlatformAdaptersInfo      `json:"platformAdapters,omitempty"`
}

type MENetworkInfo struct {
	Wired    *MEInterfaceInfo `json:"wired,omitempty"`
	Wireless *MEInterfaceInfo `json:"wireless,omitempty"`
}

type MEInterfaceInfo struct {
	IPAddress   string `json:"ipAddress,omitempty"`
	DHCPEnabled *bool  `json:"dhcpEnabled,omitempty"`
	DHCPMode    string `json:"dhcpMode,omitempty"`
	LinkStatus  string `json:"linkStatus,omitempty"`
	MACAddress  string `json:"macAddress,omitempty"`
}

type OSNetworkInfo struct {
	Wired    []OSInterfaceInfo `json:"wired,omitempty"`
	Wireless *OSInterfaceInfo  `json:"wireless,omitempty"`
}

type OSInterfaceInfo struct {
	Name        string `json:"name,omitempty"`
	IPAddress   string `json:"ipAddress,omitempty"`
	DHCPEnabled *bool  `json:"dhcpEnabled,omitempty"`
	LinkStatus  string `json:"linkStatus,omitempty"`
	MACAddress  string `json:"macAddress,omitempty"`
}

type PlatformAdaptersInfo struct {
	Wired    []string `json:"wired,omitempty"`
	Wireless []string `json:"wireless,omitempty"`
}

func (p *PlatformAdaptersInfo) UnmarshalJSON(data []byte) error {
	var raw struct {
		Wired    json.RawMessage `json:"wired"`
		Wireless json.RawMessage `json:"wireless"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	var err error

	p.Wired, err = unmarshalAdapterNames(raw.Wired)
	if err != nil {
		return err
	}

	p.Wireless, err = unmarshalAdapterNames(raw.Wireless)

	return err
}

func unmarshalAdapterNames(data json.RawMessage) ([]string, error) {
	if len(data) == 0 || string(data) == "null" {
		return nil, nil
	}

	var names []string
	if err := json.Unmarshal(data, &names); err == nil {
		return names, nil
	}

	var name string
	if err := json.Unmarshal(data, &name); err != nil {
		return nil, err
	}

	if name == "" {
		return nil, nil
	}

	return []string{name}, nil
}

// UnmarshalJSON implements custom JSON deserialization to support backwards compatibility
// for the lastUpdated -> lastSynced field rename. Existing clients may send the old
// "lastUpdated" key; this method migrates it to the new "lastSynced" field if present.
func (d *DeviceInfo) UnmarshalJSON(data []byte) error {
	type Alias DeviceInfo

	type deviceInfoCompat struct {
		*Alias
		LegacyLastUpdated *time.Time `json:"lastUpdated,omitempty"`
	}

	aux := deviceInfoCompat{Alias: (*Alias)(d)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	if d.LastSynced == nil && aux.LegacyLastUpdated != nil {
		d.LastSynced = aux.LegacyLastUpdated
	}

	return nil
}

type Explorer struct {
	XMLInput  string `json:"xmlInput"`
	XMLOutput string `json:"xmlOutput"`
}
type Certificate struct {
	GUID               string    `json:"guid"`
	CommonName         string    `json:"commonName"`
	IssuerName         string    `json:"issuerName"`
	SerialNumber       string    `json:"serialNumber"`
	NotBefore          time.Time `json:"notBefore"`
	NotAfter           time.Time `json:"notAfter"`
	DNSNames           []string  `json:"dnsNames"`
	SHA1Fingerprint    string    `json:"sha1Fingerprint"`
	SHA256Fingerprint  string    `json:"sha256Fingerprint"`
	PublicKeyAlgorithm string    `json:"publicKeyAlgorithm"`
	PublicKeySize      int       `json:"publicKeySize"`
}

type PinCertificate struct {
	SHA256Fingerprint string `json:"sha256Fingerprint"`
}
