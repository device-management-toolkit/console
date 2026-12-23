package devices

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/pkg/consoleerrors"
	"github.com/device-management-toolkit/console/pkg/logger"
)

const (
	RedirectionCommandsStartRedirectionSession      = 16
	RedirectionCommandsStartRedirectionSessionReply = 17
	RedirectionCommandsEndRedirectionSession        = 18
	RedirectionCommandsAuthenticateSession          = 19
	RedirectionCommandsAuthenticateSessionReply     = 20
	StartRedirectionSessionReplyStatusSuccess       = 0
	StartRedirectionSessionReplyStatusUnknown       = 1
	StartRedirectionSessionReplyStatusBusy          = 2
	StartRedirectionSessionReplyStatusUnsupported   = 3
	StartRedirectionSessionReplyStatusError         = 0xFF
	AuthenticationTypeQuery                         = 0
	AuthenticationTypeUserPass                      = 1
	AuthenticationTypeKerberos                      = 2
	AuthenticationTypeBadDigest                     = 3
	AuthenticationTypeDigest                        = 4
	AuthenticationStatusSuccess                     = 0
	AuthenticationStatusFail                        = 1
	AuthenticationStatusNotSupported                = 2

	// MinAMTVersion - minimum AMT version required for certain features in power capabilities.
	MinAMTVersion = 9

	passwordFieldKey      = "password"
	deviceInfoFieldKey    = "deviceinfo"
	deviceInfoFieldPrefix = deviceInfoFieldKey + "."
)

// UseCase -.
type UseCase struct {
	repo              Repository
	device            WSMAN
	redirection       Redirection
	redirConnections  map[string]*DeviceConnection
	redirInitializing map[string]chan struct{}
	redirMutex        sync.RWMutex // Protects redirConnections and redirInitializing maps
	log               logger.Interface
	safeRequirements  security.Cryptor
	softDelete        bool          // Delete flags the record instead of removing it
	guidLookupTimeout time.Duration // cap on the AMT UUID lookup
}

var ErrAMT = AMTError{Console: consoleerrors.CreateConsoleError("DevicesUseCase")}

// Option adjusts a UseCase at construction.
type Option func(*UseCase)

// WithSoftDelete makes Delete flag the record instead of removing it, so that
// adding the same GUID again restores it. Without it Delete removes the record.
func WithSoftDelete(enabled bool) Option {
	return func(uc *UseCase) { uc.softDelete = enabled }
}

// defaultGUIDLookupTimeout caps the AMT UUID lookup when a device is added.
const defaultGUIDLookupTimeout = 15 * time.Second

// WithGUIDLookupTimeout sets how long adding a device without a guid waits for
// the device to return its AMT UUID.
func WithGUIDLookupTimeout(timeout time.Duration) Option {
	return func(uc *UseCase) { uc.guidLookupTimeout = timeout }
}

// New -.
func New(r Repository, d WSMAN, redirection Redirection, log logger.Interface, safeRequirements security.Cryptor, opts ...Option) *UseCase {
	uc := &UseCase{
		repo:              r,
		device:            d,
		redirection:       redirection,
		redirConnections:  make(map[string]*DeviceConnection),
		redirInitializing: make(map[string]chan struct{}),
		log:               log,
		safeRequirements:  safeRequirements,

		guidLookupTimeout: defaultGUIDLookupTimeout,
	}

	for _, opt := range opts {
		opt(uc)
	}
	// start up the worker
	go d.Worker()

	return uc
}

// convert dto.Device to entity.Device.
func (uc *UseCase) dtoToEntity(d *dto.Device) (*entity.Device, error) {
	// convert []string to comma separated string
	if d.Tags == nil {
		d.Tags = []string{}
	}

	tags := strings.Join(d.Tags, ",")

	syncDiscoveryState(d.DeviceInfo)

	deviceInfo, err := marshalDeviceInfo(d.DeviceInfo)
	if err != nil {
		return nil, ErrDeviceUseCase.Wrap("dtoToEntity", "marshalDeviceInfo", err)
	}

	d1 := &entity.Device{
		ConnectionStatus: d.ConnectionStatus,
		MPSInstance:      d.MPSInstance,
		Hostname:         d.Hostname,
		GUID:             strings.ToLower(d.GUID), // Normalize GUID to lowercase for case-insensitive matching
		MPSUsername:      d.MPSUsername,
		Tags:             tags,
		TenantID:         d.TenantID,
		FriendlyName:     d.FriendlyName,
		DNSSuffix:        d.DNSSuffix,
		LastConnected:    d.LastConnected,
		LastSeen:         d.LastSeen,
		LastDisconnected: d.LastDisconnected,
		DeviceInfo:       deviceInfo,
		Username:         d.Username,
		Password:         d.Password,
		UseTLS:           d.UseTLS,
		AllowSelfSigned:  d.AllowSelfSigned,
		// ID/CreatedDate/LastUpdated are server-managed: set by Insert/Update, not
		// copied from the DTO. Leaving them zero keeps server-authority structural.
		ProductType:    d.ProductType,
		ConnectionType: d.ConnectionType,
	}

	// Sync the queryable mirror columns from the deviceinfo blob (source of truth).
	if d.DeviceInfo != nil {
		d1.CurrentMode = d.DeviceInfo.CurrentMode
		d1.Discovered = d.DeviceInfo.Discovered
	}

	d1.Password, err = uc.safeRequirements.Encrypt(d1.Password)
	if err != nil {
		return nil, ErrDeviceUseCase.Wrap("dtoToEntity", "failed to encrypt password", err)
	}

	if d.MPSPassword == "" {
		d1.MPSPassword = nil
	} else {
		encrypted, err := uc.safeRequirements.Encrypt(d.MPSPassword)
		if err != nil {
			return nil, ErrDeviceUseCase.Wrap("dtoToEntity", "failed to encrypt MPS password", err)
		}

		d1.MPSPassword = &encrypted
	}

	if d.MEBXPassword == "" {
		d1.MEBXPassword = nil
	} else {
		encrypted, err := uc.safeRequirements.Encrypt(d.MEBXPassword)
		if err != nil {
			return nil, ErrDeviceUseCase.Wrap("dtoToEntity", "failed to encrypt MEBX password", err)
		}

		d1.MEBXPassword = &encrypted
	}

	if d.CertHash == "" {
		d1.CertHash = nil
	} else {
		d1.CertHash = &d.CertHash
	}

	return d1, nil
}

// Keys are lowercased to match encoding/json's case-insensitive unmarshal.
// guid and tenantId identify the record and are intentionally omitted.
var deviceFieldSetters = map[string]func(dst, src *dto.Device){
	"connectionstatus": func(dst, src *dto.Device) { dst.ConnectionStatus = src.ConnectionStatus },
	"mpsinstance":      func(dst, src *dto.Device) { dst.MPSInstance = src.MPSInstance },
	"hostname":         func(dst, src *dto.Device) { dst.Hostname = src.Hostname },
	"mpsusername":      func(dst, src *dto.Device) { dst.MPSUsername = src.MPSUsername },
	"tags":             func(dst, src *dto.Device) { dst.Tags = src.Tags },
	"friendlyname":     func(dst, src *dto.Device) { dst.FriendlyName = src.FriendlyName },
	"dnssuffix":        func(dst, src *dto.Device) { dst.DNSSuffix = src.DNSSuffix },
	"lastconnected":    func(dst, src *dto.Device) { dst.LastConnected = src.LastConnected },
	"lastseen":         func(dst, src *dto.Device) { dst.LastSeen = src.LastSeen },
	"lastdisconnected": func(dst, src *dto.Device) { dst.LastDisconnected = src.LastDisconnected },
	"username":         func(dst, src *dto.Device) { dst.Username = src.Username },
	passwordFieldKey:   func(dst, src *dto.Device) { dst.Password = src.Password },
	"mpspassword":      func(dst, src *dto.Device) { dst.MPSPassword = src.MPSPassword },
	"mebxpassword":     func(dst, src *dto.Device) { dst.MEBXPassword = src.MEBXPassword },
	"usetls":           func(dst, src *dto.Device) { dst.UseTLS = src.UseTLS },
	"allowselfsigned":  func(dst, src *dto.Device) { dst.AllowSelfSigned = src.AllowSelfSigned },
	"certhash":         func(dst, src *dto.Device) { dst.CertHash = src.CertHash },
	deviceInfoFieldKey: func(dst, src *dto.Device) { dst.DeviceInfo = src.DeviceInfo },
	// id, createdDate, and lastUpdated are server-managed and intentionally not patchable.
	// connectionType is validated and, when absent, derived in Update/Insert.
	"producttype":    func(dst, src *dto.Device) { dst.ProductType = src.ProductType },
	"connectiontype": func(dst, src *dto.Device) { dst.ConnectionType = src.ConnectionType },
}

var deviceInfoFieldSetters = map[string]func(dst, src *dto.DeviceInfo){
	"fwversion":            func(dst, src *dto.DeviceInfo) { dst.FWVersion = src.FWVersion },
	"fwbuild":              func(dst, src *dto.DeviceInfo) { dst.FWBuild = src.FWBuild },
	"fwsku":                func(dst, src *dto.DeviceInfo) { dst.FWSku = src.FWSku },
	"discovered":           setDiscoveredOnce,
	"firstdiscovered":      setFirstDiscoveredOnce,
	"currentmode":          func(dst, src *dto.DeviceInfo) { dst.CurrentMode = src.CurrentMode },
	"features":             func(dst, src *dto.DeviceInfo) { dst.Features = src.Features },
	"ipaddress":            func(dst, src *dto.DeviceInfo) { dst.IPAddress = src.IPAddress },
	"lastupdated":          func(dst, src *dto.DeviceInfo) { dst.LastSynced = src.LastSynced }, // legacy alias for lastsynced
	"lastsynced":           func(dst, src *dto.DeviceInfo) { dst.LastSynced = src.LastSynced },
	"tlsmode":              func(dst, src *dto.DeviceInfo) { dst.TLSMode = src.TLSMode },
	"upid":                 func(dst, src *dto.DeviceInfo) { dst.UPID = src.UPID },
	"amtenabledinbios":     func(dst, src *dto.DeviceInfo) { dst.AMTEnabledInBIOS = src.AMTEnabledInBIOS },
	"meinterfaceversion":   func(dst, src *dto.DeviceInfo) { dst.MEInterfaceVersion = src.MEInterfaceVersion },
	"dhcpenabled":          func(dst, src *dto.DeviceInfo) { dst.DHCPEnabled = src.DHCPEnabled },
	"certhashes":           func(dst, src *dto.DeviceInfo) { dst.CertHashes = src.CertHashes },
	"lmsinstalled":         func(dst, src *dto.DeviceInfo) { dst.LMSInstalled = src.LMSInstalled },
	"lmsversion":           func(dst, src *dto.DeviceInfo) { dst.LMSVersion = src.LMSVersion },
	"osname":               func(dst, src *dto.DeviceInfo) { dst.OSName = src.OSName },
	"osversion":            func(dst, src *dto.DeviceInfo) { dst.OSVersion = src.OSVersion },
	"osdistro":             func(dst, src *dto.DeviceInfo) { dst.OSDistro = src.OSDistro },
	"dnssuffixos":          func(dst, src *dto.DeviceInfo) { dst.DNSSuffixOS = src.DNSSuffixOS },
	"cpumodel":             func(dst, src *dto.DeviceInfo) { dst.CPUModel = src.CPUModel },
	"serialnumber":         func(dst, src *dto.DeviceInfo) { dst.SerialNumber = src.SerialNumber },
	"osipaddress":          func(dst, src *dto.DeviceInfo) { dst.OSIPAddress = src.OSIPAddress },
	"ethernetadaptercount": func(dst, src *dto.DeviceInfo) { dst.EthernetAdapterCount = src.EthernetAdapterCount },
	"monitorconnected":     func(dst, src *dto.DeviceInfo) { dst.MonitorConnected = src.MonitorConnected },
	"ieee8021xenabled":     func(dst, src *dto.DeviceInfo) { dst.IEEE8021XEnabled = src.IEEE8021XEnabled },
	"iselevated":           func(dst, src *dto.DeviceInfo) { dst.IsElevated = src.IsElevated },
	"heciavailable":        func(dst, src *dto.DeviceInfo) { dst.HECIAvailable = src.HECIAvailable },
	"menetwork":            func(dst, src *dto.DeviceInfo) { dst.MENetwork = src.MENetwork },
	"osnetwork":            func(dst, src *dto.DeviceInfo) { dst.OSNetwork = src.OSNetwork },
	"platformadapters":     func(dst, src *dto.DeviceInfo) { dst.PlatformAdapters = src.PlatformAdapters },
}

// firstDiscovered and discovered are set once at initial discovery and are immutable
// thereafter: dst is the stored record, so keep its existing value if already present.
func setFirstDiscoveredOnce(dst, src *dto.DeviceInfo) {
	if dst.FirstDiscovered == nil {
		dst.FirstDiscovered = src.FirstDiscovered
	}
}

func setDiscoveredOnce(dst, src *dto.DeviceInfo) {
	if dst.Discovered == nil {
		dst.Discovered = src.Discovered
	}
}

// syncDiscoveryState only fills in a default Discovered value when the caller
// didn't explicitly provide one; an explicit value (e.g. from a later info
// sync) is preserved as-is rather than re-derived from CurrentMode.
func syncDiscoveryState(info *dto.DeviceInfo) {
	if info == nil || info.Discovered != nil {
		return
	}

	switch strings.ToLower(strings.TrimSpace(info.CurrentMode)) {
	case "not activated":
		discovered := true
		info.Discovered = &discovered
	case "admin", "admin control mode", "client", "client control mode":
		discovered := false
		info.Discovered = &discovered
	}
}

// manageWhenCredentialed moves a Discovered device to Managed when the caller
// supplies AMT credentials for it. Console then holds the credentials, so the
// user has chosen to manage it (profile-based activation, the edit device dialog).
// This is the only place the write-once discovered flag is cleared.
func manageWhenCredentialed(dst, src *dto.Device, fields map[string]bool) {
	if !fields[passwordFieldKey] || src.Password == "" {
		return
	}

	if dst.DeviceInfo != nil && dst.DeviceInfo.Discovered != nil && *dst.DeviceInfo.Discovered {
		managed := false
		dst.DeviceInfo.Discovered = &managed
	}
}

// hasEditableField reports whether fields names at least one patchable key.
// Nested deviceinfo keys always arrive together with their "deviceinfo"
// parent, so the parent counts only when it came alone (a wholesale replace)
// or with at least one nested key that is known.
func hasEditableField(fields map[string]bool) bool {
	nestedDeviceInfo := false

	for key := range fields {
		if subfield, nested := strings.CutPrefix(key, deviceInfoFieldPrefix); nested {
			if _, ok := deviceInfoFieldSetters[subfield]; ok {
				return true
			}

			nestedDeviceInfo = true

			continue
		}

		if _, ok := deviceFieldSetters[key]; ok && key != deviceInfoFieldKey {
			return true
		}
	}

	return fields[deviceInfoFieldKey] && !nestedDeviceInfo
}

func mergeDeviceFields(dst, src *dto.Device, fields map[string]bool) {
	defer manageWhenCredentialed(dst, src, fields)

	for key := range fields {
		if key == deviceInfoFieldKey || strings.HasPrefix(key, deviceInfoFieldPrefix) {
			continue
		}

		if apply, ok := deviceFieldSetters[key]; ok {
			apply(dst, src)
		}
	}

	if fields[deviceInfoFieldKey] {
		mergeDeviceInfo(dst, src, fields)
	}
}

func mergeDeviceInfo(dst, src *dto.Device, fields map[string]bool) {
	if src.DeviceInfo == nil {
		// A client may clear deviceInfo, but not the server-managed
		// placeholder-guid marker stored in it.
		dst.DeviceInfo = onlyGUIDMarker(dst.DeviceInfo)

		return
	}

	hasNestedFields := false

	if dst.DeviceInfo == nil {
		dst.DeviceInfo = &dto.DeviceInfo{}
	}

	for key := range fields {
		if !strings.HasPrefix(key, deviceInfoFieldPrefix) {
			continue
		}

		hasNestedFields = true

		subfield := strings.TrimPrefix(key, deviceInfoFieldPrefix)
		if apply, ok := deviceInfoFieldSetters[subfield]; ok {
			apply(dst.DeviceInfo, src.DeviceInfo)
		}
	}

	if !hasNestedFields {
		// Backward compatibility for callers that only send a top-level "deviceinfo"
		// key: replace wholesale, but keep the stored write-once fields.
		replaceDeviceInfoPreservingImmutable(dst, src.DeviceInfo)
	}
}

// onlyGUIDMarker returns what is left of stored once a client clears
// deviceInfo: the placeholder-guid marker when it is set, otherwise nothing.
func onlyGUIDMarker(stored *dto.DeviceInfo) *dto.DeviceInfo {
	if stored == nil || stored.GUIDUnresolved == nil {
		return nil
	}

	return &dto.DeviceInfo{GUIDUnresolved: stored.GUIDUnresolved}
}

// replaceDeviceInfoPreservingImmutable replaces dst.DeviceInfo with src, keeping the
// stored write-once fields (firstDiscovered/discovered) so they stay immutable.
func replaceDeviceInfoPreservingImmutable(dst *dto.Device, src *dto.DeviceInfo) {
	stored := dst.DeviceInfo
	dst.DeviceInfo = src

	// Server-managed: a client cannot set or clear the placeholder-guid marker.
	if dst.DeviceInfo != nil {
		dst.DeviceInfo.GUIDUnresolved = nil
	}

	if stored == nil {
		return
	}

	if dst.DeviceInfo != nil {
		dst.DeviceInfo.GUIDUnresolved = stored.GUIDUnresolved
	}

	if stored.FirstDiscovered != nil {
		dst.DeviceInfo.FirstDiscovered = stored.FirstDiscovered
	}

	if stored.Discovered != nil {
		dst.DeviceInfo.Discovered = stored.Discovered
	}
}

// convert entity.Device to dto.Device.
func (uc *UseCase) entityToDTO(d *entity.Device) (*dto.Device, error) {
	// convert comma separated string to []string
	var tags []string
	if d.Tags != "" {
		tags = strings.Split(d.Tags, ",")
	}

	deviceInfo, err := unmarshalDeviceInfo(d.DeviceInfo, d.GUID)
	if err != nil {
		return nil, err
	}

	d1 := &dto.Device{
		ConnectionStatus: d.ConnectionStatus,
		MPSInstance:      d.MPSInstance,
		Hostname:         d.Hostname,
		GUID:             d.GUID,
		MPSUsername:      d.MPSUsername,
		Tags:             tags,
		TenantID:         d.TenantID,
		FriendlyName:     d.FriendlyName,
		DNSSuffix:        d.DNSSuffix,
		LastConnected:    d.LastConnected,
		LastSeen:         d.LastSeen,
		LastDisconnected: d.LastDisconnected,
		DeviceInfo:       deviceInfo,
		Username:         d.Username,
		UseTLS:           d.UseTLS,
		AllowSelfSigned:  d.AllowSelfSigned,
		ID:               d.ID,
		CreatedDate:      d.CreatedDate,
		LastUpdated:      d.LastUpdated,
		ProductType:      d.ProductType,
		ConnectionType:   d.ConnectionType,
	}

	if deviceInfo != nil && deviceInfo.Discovered != nil && *deviceInfo.Discovered {
		d1.Management = managementFor(deviceInfo)
	}

	if d.CertHash != nil {
		d1.CertHash = *d.CertHash
	}

	if d.MPSPassword != nil {
		d1.MPSPassword = *d.MPSPassword
	}

	if d.MEBXPassword != nil {
		d1.MEBXPassword = *d.MEBXPassword
	}

	return d1, nil
}

func marshalDeviceInfo(info *dto.DeviceInfo) (string, error) {
	if info == nil {
		return "", nil
	}

	b, err := json.Marshal(info)
	if err != nil {
		return "", err
	}

	return string(b), nil
}

func unmarshalDeviceInfo(raw, guid string) (*dto.DeviceInfo, error) {
	if raw == "" {
		return nil, nil
	}

	var info dto.DeviceInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return nil, ErrDeviceUseCase.Wrap("unmarshalDeviceInfo", "failed to unmarshal deviceInfo for device "+guid, err)
	}

	return &info, nil
}
