package openapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-fuego/fuego"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
)

func (f *FuegoAdapter) RegisterDeviceRoutes() {
	f.registerDeviceAuthRoutes()
	f.registerDeviceQueryRoutes()
	f.registerDeviceCertificateRoutes()
	f.registerDeviceMutationRoutes()
	f.registerDeviceExportRoutes()
}

func (f *FuegoAdapter) registerDeviceExportRoutes() {
	fuego.Get(
		f.server, "/api/v1/devices/export", f.exportDevices,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Export Devices"),
		fuego.OptionDescription("Export a tenant-scoped snapshot of all devices as JSON. "+
			"The response follows the nested schema (metadata, summary, data) and "+
			"excludes credential fields. Results are capped and the total record count is "+
			"returned in the response body's summary.totalCount."),
		fuego.OptionAddResponse(http.StatusServiceUnavailable, "Export generation failed or timed out", fuego.Response{Type: ErrorResponse{}}),
		protectedRouteOptions(),
	)
}

func (f *FuegoAdapter) registerDeviceAuthRoutes() {
	fuego.Post(
		f.server, "/api/v1/authorize/password", f.changePassword,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Change administrator password"),
		fuego.OptionDescription("Change the standalone administrator password after authenticating and verifying "+
			"the current password. Requires matching confirmation and at least eight characters including a "+
			"lowercase letter, an uppercase letter, a digit, and a symbol. Registered only for standalone "+
			"authentication with AUTH_SECRET_BACKEND=keyring; the new password is stored as a PBKDF2 hash in the "+
			"OS keyring. Config-backed passwords are unchanged and must be updated in the deployment "+
			"configuration; this route is then not registered and returns 404. A successful change revokes all "+
			"previously issued tokens across clients and restarts: login tokens, device redirection tokens "+
			"(KVM, SOL, IDER), and RPC package auth tokens."),
		protectedRouteOptions(),
		fuego.OptionAddResponse(http.StatusBadRequest, "Invalid password or confirmation", fuego.Response{Type: ErrorResponse{}}),
		fuego.OptionAddResponse(http.StatusUnauthorized, "Invalid session or current password", fuego.Response{Type: ErrorResponse{}}),
		fuego.OptionAddResponse(http.StatusNotFound, "Not available: Console is not using standalone keyring authentication", fuego.Response{Type: ErrorResponse{}}),
		fuego.OptionAddResponse(http.StatusInternalServerError, "Password storage failed", fuego.Response{Type: ErrorResponse{}}),
	)

	fuego.Post(
		f.server, "/api/v1/authorize", f.login,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Authorize"),
		fuego.OptionDescription("Authenticate and return an access token.\n\n"+
			"The token is returned in the body for `Authorization: Bearer` clients, and also "+
			"set as an HttpOnly session cookie so browsers need not store it. The cookie is "+
			"named `"+config.DefaultSessionCookieName+"` unless the deployment overrides "+
			"`auth.cookieName`, and is not issued at all when cookie auth is disabled or "+
			"OIDC is configured.\n\n"+
			"When `auth.disabled` is true, any credentials are accepted, `token` is an empty "+
			"string, and no cookie is set."),
		fuego.OptionAddResponse(http.StatusUnauthorized, "Unauthorized: invalid credentials", fuego.Response{Type: ErrorResponse{}}),
	)

	fuego.Post(
		f.server, "/api/v1/authorize/logout", f.logout,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Logout"),
		fuego.OptionDescription("Expire the session cookie.\n\n"+
			"Public, so an already-expired session can still clear it. Not revocation: "+
			"the JWT is stateless and stays valid until it expires."),
	)

	fuego.Get(
		f.server, "/api/v1/authorize/redirection/{id}", f.loginRedirection,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Authorize Redirection"),
		fuego.OptionDescription("Generate an authorization token for device redirection.\n\n"+
			"When `auth.disabled` is true, `token` is the unsigned placeholder `direct`."),
		fuego.OptionPath("id", "Device ID"),
		protectedRouteOptions(),
	)
}

func (f *FuegoAdapter) registerDeviceQueryRoutes() {
	fuego.Get(
		f.server, "/api/v1/devices", f.getDevices,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("List Devices"),
		fuego.OptionDescription("Retrieve devices with optional pagination. SQLite and PostgreSQL 16+ support $filter and $orderby without schema changes. "+
			"When either option is supplied, all legacy filters combine, filtering precedes pagination, and totalCount counts matches. "+
			"Requests without these options retain legacy behavior. MongoDB returns 501 for these options. "+
			"Text comparisons are case-insensitive; GUID and tenant identity remain exact. Inventory with missing LMS is not false. "+
			"$top=0 returns no rows on the new query path. AMT versions use numeric-segment ordering with GUID as tie-breaker."),
		fuego.OptionQuery("$filter", "Supported predicates: skuType eq 'vPro'|'ISM'|'none', currentMode eq 'ACM'|'CCM'|'notActivated', lmsInstalled eq true|false, contains(os,'text'), startswith(amtVersion,'prefix'). Combine using and/or and parentheses. OS uses osDistro, falling back to osName."),
		fuego.OptionQuery("$orderby", "Comma-separated fields with optional asc/desc: skuType, os, amtVersion, currentMode, lmsInstalled, hostname, friendlyName, guid, connectionStatus, mpsInstance, mpsusername, dnsSuffix."),
		fuego.OptionAddResponse(http.StatusBadRequest, "Malformed or unsupported query option", fuego.Response{Type: ErrorResponse{}}),
		fuego.OptionAddResponse(http.StatusNotImplemented, "Database provider does not support these options", fuego.Response{Type: ErrorResponse{}}),
		fuego.OptionQueryInt("$top", "Number of records to return"),
		fuego.OptionQueryInt("$skip", "Number of records to skip"),
		fuego.OptionQueryBool("$count", "Include total count"),
		fuego.OptionQuery("tags", "Comma-separated list of tags to filter devices"),
		fuego.OptionQuery("method", "Method to filter tags (any/all)"),
		fuego.OptionQuery("hostname", "Filter devices by host name"),
		fuego.OptionQuery("friendlyName", "Filter devices by friendly name"),
		fuego.OptionQueryBool("activated", "Return managed devices: every device not left in Discovered, whatever its AMT control mode"),
		fuego.OptionQueryBool("discovered", "Return discovered devices that have not been moved to Managed, including ones already activated. PATCH /api/v1/devices with a password to manage them"),
		protectedRouteOptions(),
	)

	fuego.Get(
		f.server, "/api/v1/devices/stats", f.getDeviceStats,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Get Device Statistics"),
		fuego.OptionDescription("Retrieve statistics for devices"),
		protectedRouteOptions(),
	)

	fuego.Get(
		f.server, "/api/v1/devices/redirectstatus/{guid}", f.getRedirectStatus,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Get Redirect Status"),
		fuego.OptionDescription("Retrieve redirect status for a specific device"),
		fuego.OptionPath("guid", "Device GUID"),
		protectedRouteOptions(),
	)

	fuego.Get(
		f.server, "/api/v1/devices/{guid}", f.getDeviceByID,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Get Device by ID"),
		fuego.OptionDescription("Retrieve a specific device by ID"),
		fuego.OptionPath("guid", "Device GUID"),
		protectedRouteOptions(),
	)

	fuego.Get(
		f.server, "/api/v1/devices/tags", f.getTags,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Get Available Device Tags"),
		fuego.OptionDescription("Retrieve a list of all available device tags"),
		protectedRouteOptions(),
	)
}

func (f *FuegoAdapter) registerDeviceCertificateRoutes() {
	fuego.Get(
		f.server, "/api/v1/devices/cert/{guid}", f.getDeviceCertificate,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Get Device Certificate"),
		fuego.OptionDescription("Retrieve the certificate for a specific device"),
		fuego.OptionPath("guid", "Device GUID"),
		protectedRouteOptions(),
	)

	fuego.Post(
		f.server, "/api/v1/devices/cert/{guid}", f.pinDeviceCertificate,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Pin Device Certificate"),
		fuego.OptionDescription("Pin the certificate for a specific device"),
		fuego.OptionPath("guid", "Device GUID"),
		protectedRouteOptions(),
	)

	fuego.Delete(
		f.server, "/api/v1/devices/cert/{guid}", f.deleteDeviceCertificate,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Delete Device Certificate"),
		fuego.OptionDescription("Delete the pinned certificate for a specific device"),
		fuego.OptionPath("guid", "Device GUID"),
		protectedRouteOptions(),
	)
}

// DeviceExistsResponse is the 409 body of Create Device. error and message
// keep the shape of every other error; guid and discovered name the record
// the device already has.
type DeviceExistsResponse struct {
	Error      string `json:"error" example:"This device is already added."`
	Message    string `json:"message" example:"This device is already added."`
	GUID       string `json:"guid" example:"123e4567-e89b-12d3-a456-426614174000"`
	Discovered bool   `json:"discovered" example:"false"`
}

func (f *FuegoAdapter) registerDeviceMutationRoutes() {
	fuego.Post(
		f.server, "/api/v1/devices", f.createDevice,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Create Device"),
		fuego.OptionDescription("Create a new device. If useTLS is omitted, it defaults to true. "+
			"id, createdDate, and lastUpdated are server-generated and read-only. "+
			"connectionType is CIRA or Direct; when omitted or empty it is derived from the MPS credentials "+
			"(CIRA when mpsusername is set, otherwise Direct). A discovered device without mpsusername has none "+
			"until it is managed. productType is optional client-supplied metadata. "+
			"When guid is omitted, Console connects to the device with the supplied hostname and AMT credentials, "+
			"reads the AMT UUID, and uses it as the guid; the request fails with 400 if the device cannot be reached. "+
			"With allowUnresolved=true a failed lookup saves the device under a placeholder guid and sets "+
			"deviceInfo.guidUnresolved; POST /api/v1/devices/resolve/{guid} retries the lookup later. "+
			"A CIRA device (mpsusername set, or connectionType CIRA) is not saved that way: "+
			"it signs in with its AMT UUID, so the request fails with 400 and asks for the guid. "+
			"When the guid already has a record the request fails with 409; the response names that record's guid and "+
			"says whether it is still a discovered device."),
		fuego.OptionQueryBool("allowUnresolved", "Save the device under a placeholder guid when the AMT UUID lookup fails"),
		fuego.OptionDefaultStatusCode(http.StatusCreated),
		fuego.OptionAddResponse(http.StatusConflict, "The device already has a record", fuego.Response{Type: DeviceExistsResponse{}}),
		protectedRouteOptions(),
	)

	fuego.Patch(
		f.server, "/api/v1/devices", f.updateDevice,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Update Device"),
		fuego.OptionDescription("Update an existing device. id and createdDate are immutable; lastUpdated is refreshed by the "+
			"server on every edit. A request that names no editable field changes nothing and leaves lastUpdated as is. "+
			"connectionType is CIRA or Direct; a PATCH that omits it or sends it empty keeps the stored "+
			"value, unless the same PATCH changes mpsusername, in which case it is derived again (CIRA when mpsusername is set, "+
			"otherwise Direct). A device that has none gets one derived the same way. productType is optional client-supplied metadata.\n\n"+
			"Supplying a password for a discovered device moves it to managed."),
		protectedRouteOptions(),
	)

	fuego.Post(
		f.server, "/api/v1/devices/resolve/{guid}", f.resolveDeviceGUID,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Resolve Device GUID"),
		fuego.OptionDescription("Retry the AMT UUID lookup for a device that was added under a placeholder guid "+
			"(deviceInfo.guidUnresolved) and return the device as it stands afterwards. If its guid is not a "+
			"placeholder, it is returned unchanged. If the AMT UUID still cannot be read, the request fails with 400 "+
			"and a short reason, and nothing changes. If the AMT UUID is read, the "+
			"record moves to that guid and keeps its id. If the AMT UUID belongs to a soft-deleted record, that record "+
			"is restored with this record's details. If it belongs to a live record, the request fails with 409."),
		fuego.OptionPath("guid", "Device GUID"),
		fuego.OptionAddResponse(http.StatusBadRequest, "The AMT UUID could not be read; the message says why", fuego.Response{Type: ErrorResponse{}}),
		fuego.OptionAddResponse(http.StatusConflict, "The device is already registered under its AMT UUID", fuego.Response{Type: ErrorResponse{}}),
		protectedRouteOptions(),
	)

	fuego.Delete(
		f.server, "/api/v1/devices/{guid}", f.deleteDevice,
		fuego.OptionTags("Devices"),
		fuego.OptionSummary("Delete Device"),
		fuego.OptionDescription("Delete a device by GUID. By default the record is removed. When Console runs with "+
			"soft delete enabled (app.soft_delete_devices / APP_SOFT_DELETE_DEVICES), the record is kept, flagged and "+
			"hidden from every read; adding a device with the same GUID later restores it with the new details, "+
			"keeping its original id and createdDate."),
		fuego.OptionPath("guid", "Device GUID"),
		fuego.OptionDefaultStatusCode(http.StatusNoContent),
		protectedRouteOptions(),
	)
}

type AuthorizeRedirectionResponse struct {
	Token string `json:"token"`
}

func (f *FuegoAdapter) changePassword(c fuego.ContextWithBody[dto.PasswordChangeRequest]) (dto.PasswordChangeResponse, error) {
	if _, err := c.Body(); err != nil {
		return dto.PasswordChangeResponse{}, err
	}

	return dto.PasswordChangeResponse{Message: "password changed"}, nil
}

func (f *FuegoAdapter) login(c fuego.ContextWithBody[dto.Credentials]) (AuthorizeRedirectionResponse, error) {
	_, err := c.Body()
	if err != nil {
		return AuthorizeRedirectionResponse{}, err
	}

	return AuthorizeRedirectionResponse{Token: "example-token"}, nil
}

func (f *FuegoAdapter) loginRedirection(_ fuego.ContextNoBody) (AuthorizeRedirectionResponse, error) {
	return AuthorizeRedirectionResponse{Token: "example-token"}, nil
}

// LogoutResponse acknowledges that the session cookie was expired.
type LogoutResponse struct {
	Message string `json:"message" example:"logged out"`
}

func (f *FuegoAdapter) logout(_ fuego.ContextNoBody) (LogoutResponse, error) {
	return LogoutResponse{Message: "logged out"}, nil
}

func (f *FuegoAdapter) getDevices(_ fuego.ContextNoBody) (dto.DeviceCountResponse, error) {
	devices := []dto.Device{
		{
			GUID:             exampleDeviceGUID,
			MPSUsername:      "mpsuser1",
			Username:         "admin1",
			ConnectionStatus: true,
			Hostname:         exampleDeviceHost,
			DeviceInfo:       exampleDeviceInfo(),
			ID:               exampleDeviceID,
			CreatedDate:      exampleCreatedDate,
			LastUpdated:      exampleLastUpdated,
			ConnectionType:   entity.ConnectionTypeCIRA,
			ProductType:      "vPro",
		},
		{
			GUID:             "example-guid-2",
			MPSUsername:      "mpsuser2",
			Username:         "admin2",
			ConnectionStatus: false,
			Hostname:         "device2.example.com",
			DeviceInfo:       exampleDeviceInfo(),
			ID:               "7a1d4c0e-3b7f-4e1a-9c2d-0f6b8e5a2c11",
			CreatedDate:      exampleCreatedDate,
			LastUpdated:      exampleLastUpdated,
			ConnectionType:   entity.ConnectionTypeDirect,
			ProductType:      "ISM",
		},
	}

	return dto.DeviceCountResponse{
		Count: len(devices),
		Data:  devices,
	}, nil
}

func (f *FuegoAdapter) getDeviceStats(_ fuego.ContextNoBody) (dto.DeviceStatResponse, error) {
	return dto.DeviceStatResponse{
		TotalCount:        5,
		ConnectedCount:    3,
		DisconnectedCount: 2,
		ActivatedCount:    4,
		DiscoveredCount:   1,
	}, nil
}

func exampleDeviceExportRecord() dto.DeviceExportRecord {
	firstDiscovered := time.Date(2025, 6, 15, 10, 30, 0, 0, time.UTC)
	lastSynced := time.Date(2026, 7, 20, 14, 22, 15, 0, time.UTC)
	mebxEnabled := true
	dhcpEnabled := true
	lmsInstalled := true
	monitorConnected := true
	ieee8021xEnabled := false
	isElevated := true
	heciAvailable := true
	ethernetAdapterCount := 2

	return dto.DeviceExportRecord{
		GUID:            exampleDeviceGUID,
		Hostname:        exampleDeviceHost,
		FriendlyName:    "Lab PC Alpha",
		Tags:            []string{"campus-lab", "shared-device"},
		TenantID:        defaultTenantID,
		FirstDiscovered: &firstDiscovered,
		LastSynced:      &lastSynced,
		DeviceInfo: dto.DeviceExportInfo{
			ME: &dto.ExportME{
				DNSSuffix:         "corp.example.com",
				CurrentMode:       "Admin",
				MEBXEnabledInBIOS: &mebxEnabled,
				FWVersion:         "16.1.32",
				FWBuild:           "3400",
				FWSku:             "16392",
				Features:          "AMT Pro Corporate",
				TLSMode:           "TLS 1.2",
				DHCPEnabled:       &dhcpEnabled,
				CertHashes:        []string{"a1b2c3xxx", "d4e5f6xxx"},
				UPID: map[string]json.RawMessage{
					"csmeId":            json.RawMessage(`"4A45A39C5ED9462082510000"`),
					"oemId":             json.RawMessage(`""`),
					"oemPlatformIdType": json.RawMessage(`"Not Set (0)"`),
				},
				HECIAvailable: &heciAvailable,
				Network: &dto.ExportMENetwork{
					Wired: &dto.ExportMEInterface{IPAddress: "10.0.0.12", DHCPEnabled: &dhcpEnabled},
				},
			},
			OS: &dto.ExportOS{
				Name:               "linux",
				Version:            "6.8.0-51-generic",
				Distro:             "Ubuntu 24.04 LTS",
				LMSInstalled:       &lmsInstalled,
				LMSVersion:         "2410.5.0.0",
				MEInterfaceVersion: "16.1.25.2124",
				MonitorConnected:   &monitorConnected,
				IEEE8021XEnabled:   &ieee8021xEnabled,
				IsElevated:         &isElevated,
				Network: &dto.ExportOSNetwork{
					Wired: []dto.ExportOSInterface{{IPAddress: "10.49.76.163"}},
				},
			},
			Platform: &dto.ExportPlatform{
				CPU:                  "Intel(R) Core(TM) Ultra 7 165H",
				EthernetAdapterCount: &ethernetAdapterCount,
			},
			BMC: nil,
		},
	}
}

func (f *FuegoAdapter) exportDevices(_ fuego.ContextNoBody) (dto.DeviceExport, error) {
	records := []dto.DeviceExportRecord{exampleDeviceExportRecord()}

	return dto.DeviceExport{
		Metadata: dto.ExportMetadata{
			ExportedAt: time.Now().UTC(),
			SwVersion:  "console v1.38.1",
		},
		Summary: dto.ExportSummary{TotalCount: len(records)},
		Data:    records,
	}, nil
}

type DeviceRedirectStatusResponse struct {
	IsSOLConnected  bool `json:"isSOLConnected"`
	IsIDERConnected bool `json:"isIDERConnected"`
}

func (f *FuegoAdapter) getRedirectStatus(_ fuego.ContextNoBody) (DeviceRedirectStatusResponse, error) {
	return DeviceRedirectStatusResponse{
		IsSOLConnected:  false,
		IsIDERConnected: false,
	}, nil
}

func (f *FuegoAdapter) getDeviceCertificate(_ fuego.ContextNoBody) (dto.Certificate, error) {
	return dto.Certificate{
		GUID:       exampleDeviceGUID,
		CommonName: exampleDeviceHost,
		NotBefore:  time.Now(),
		NotAfter:   time.Now().Add(365 * 24 * time.Hour),
	}, nil
}

func (f *FuegoAdapter) pinDeviceCertificate(c fuego.ContextWithBody[dto.PinCertificate]) (dto.Device, error) {
	req, err := c.Body()
	if err != nil {
		return dto.Device{}, err
	}

	return dto.Device{
		GUID:     exampleDeviceGUID,
		Hostname: exampleDeviceHost,
		CertHash: req.SHA256Fingerprint,
		TenantID: defaultTenantID,
		Tags:     []string{},
		UseTLS:   true,
	}, nil
}

func (f *FuegoAdapter) deleteDeviceCertificate(_ fuego.ContextNoBody) (dto.Device, error) {
	return dto.Device{}, nil
}

func (f *FuegoAdapter) getDeviceByID(_ fuego.ContextNoBody) (dto.Device, error) {
	return dto.Device{
		GUID:             exampleDeviceGUID,
		MPSUsername:      "mpsuser1",
		Username:         "admin1",
		ConnectionStatus: true,
		Hostname:         exampleDeviceHost,
		DeviceInfo:       exampleDeviceInfo(),
		ID:               exampleDeviceID,
		CreatedDate:      exampleCreatedDate,
		LastUpdated:      exampleLastUpdated,
		ConnectionType:   entity.ConnectionTypeCIRA,
		ProductType:      "vPro",
	}, nil
}

func exampleDeviceInfo() *dto.DeviceInfo {
	firstDiscovered := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	lastSynced := time.Date(2026, 5, 21, 0, 0, 0, 0, time.UTC)
	lmsInstalled := true
	amtEnabledInBIOS := true
	dhcpEnabled := true
	ethernetAdapterCount := 2
	monitorConnected := true
	ieee8021xEnabled := false
	isElevated := true
	heciAvailable := true

	return &dto.DeviceInfo{
		FWVersion:            "16.1.30",
		FWBuild:              "3400",
		FWSku:                "11",
		FirstDiscovered:      &firstDiscovered,
		CurrentMode:          "Admin",
		Features:             "SOL,IDER,KVM",
		IPAddress:            "10.0.0.12",
		LastSynced:           &lastSynced,
		LMSInstalled:         &lmsInstalled,
		LMSVersion:           "2410.5.0.0",
		TLSMode:              "TLS 1.2",
		UPID:                 map[string]json.RawMessage{"oemPlatformIdType": json.RawMessage(`"Not Set (0)"`), "oemId": json.RawMessage(`""`), "csmeId": json.RawMessage(`"4A45A39C5ED9462082510000"`)},
		AMTEnabledInBIOS:     &amtEnabledInBIOS,
		MEInterfaceVersion:   "16.1.25.2124",
		DHCPEnabled:          &dhcpEnabled,
		CertHashes:           []string{"a1b2c3", "d4e5f6"},
		OSName:               "linux",
		OSVersion:            "6.8.0-51-generic",
		OSDistro:             "Ubuntu 24.04 LTS",
		CPUModel:             "Intel(R) Core(TM) Ultra 7 165H",
		SerialNumber:         "PF4ABCDE",
		OSIPAddress:          "10.49.76.163",
		EthernetAdapterCount: &ethernetAdapterCount,
		MonitorConnected:     &monitorConnected,
		IEEE8021XEnabled:     &ieee8021xEnabled,
		IsElevated:           &isElevated,
		HECIAvailable:        &heciAvailable,
	}
}

func (f *FuegoAdapter) getTags(_ fuego.ContextNoBody) ([]string, error) {
	return []string{"tag1", "tag2", "tag3"}, nil
}

func (f *FuegoAdapter) createDevice(c fuego.ContextWithBody[dto.Device]) (dto.Device, error) {
	device, err := c.Body()
	if err != nil {
		return dto.Device{}, err
	}

	return device, nil
}

func (f *FuegoAdapter) updateDevice(c fuego.ContextWithBody[dto.Device]) (dto.Device, error) {
	device, err := c.Body()
	if err != nil {
		return dto.Device{}, err
	}

	return device, nil
}

func (f *FuegoAdapter) deleteDevice(_ fuego.ContextNoBody) (NoContentResponse, error) {
	return NoContentResponse{}, nil
}

func (f *FuegoAdapter) resolveDeviceGUID(_ fuego.ContextNoBody) (dto.Device, error) {
	return dto.Device{GUID: exampleDeviceGUID}, nil
}
