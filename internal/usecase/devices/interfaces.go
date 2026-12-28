package devices

import (
	"context"

	"github.com/gorilla/websocket"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/config"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/power"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/wifi"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	dtov2 "github.com/device-management-toolkit/console/internal/entity/dto/v2"
	wsmanAPI "github.com/device-management-toolkit/console/internal/usecase/devices/wsman"
)

type (
	WSMAN interface {
		SetupWsmanClient(ctx context.Context, device entity.Device, isRedirection, logMessages bool) (wsmanAPI.Management, error)
		DestroyWsmanClient(device dto.Device)
		Worker()
	}

	WebSocketConn interface {
		ReadMessage() (int, []byte, error)
		WriteMessage(messageType int, data []byte) error
		Close() error
	}

	Redirection interface {
		SetupWsmanClient(ctx context.Context, device entity.Device, isRedirection, logMessages bool) (wsman.Messages, error)
		RedirectConnect(ctx context.Context, deviceConnection *DeviceConnection) error
		RedirectClose(ctx context.Context, deviceConnection *DeviceConnection) error
		RedirectListen(ctx context.Context, deviceConnection *DeviceConnection) ([]byte, error)
		RedirectSend(ctx context.Context, deviceConnection *DeviceConnection, message []byte) error
	}
	Repository interface {
		GetCount(context.Context, string) (int, error)
		Get(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error)
		GetByID(ctx context.Context, guid, tenantID string) (*entity.Device, error)
		GetByGUID(ctx context.Context, guid string) (*entity.Device, error)
		GetDistinctTags(ctx context.Context, tenantID string) ([]string, error)
		GetByTags(ctx context.Context, tags []string, method string, limit, offset int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error)
		Delete(ctx context.Context, guid, tenantID string) (bool, error)
		// SoftDelete flags a live device as deleted, stamps deleteddate and
		// clears its passwords. It returns false when no live device matches.
		SoftDelete(ctx context.Context, guid, tenantID string) (bool, error)
		// Restore revives the soft-deleted device with d's GUID and tenant,
		// writing d over it and keeping its id and createddate. It returns
		// false when no deleted device matches.
		Restore(ctx context.Context, d *entity.Device) (bool, error)
		Update(ctx context.Context, d *entity.Device) (bool, error)
		// ChangeGUID moves a record from oldGUID to newGUID and writes deviceInfo
		// and lastUpdated with it, in one statement; no other column is touched.
		// It returns false when no record matches oldGUID with readDeviceInfo.
		ChangeGUID(ctx context.Context, oldGUID, newGUID, tenantID, readDeviceInfo, deviceInfo, lastUpdated string) (bool, error)
		UpdateFields(ctx context.Context, d *entity.Device, fields map[string]bool) (bool, error)
		Insert(ctx context.Context, d *entity.Device) (string, error)
		GetByColumn(ctx context.Context, columnName, queryValue, tenantID string) ([]entity.Device, error)
		// GetActivated returns every managed device: anything not left in Discovered,
		// including legacy rows with no discovery information.
		GetActivated(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error)
		GetDiscovered(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]entity.Device, error)
		GetDeviceStateCounts(ctx context.Context, tenantID string) (activated, discovered int, err error)
		UpdateConnectionStatus(ctx context.Context, guid string, status bool) error
		SetConnectionInstance(ctx context.Context, guid, instanceName string) error
		ClearConnectionInstance(ctx context.Context, guid, instanceName string) error
		ClearInstanceStatus(ctx context.Context, instanceName string) error
		UpdateLastSeen(ctx context.Context, guid string) error
	}
	Feature interface {
		// Repository/Database Calls
		GetCount(context.Context, string) (int, error)
		Get(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]dto.Device, error)
		GetByID(ctx context.Context, guid, tenantID string, includeSecrets bool) (*dto.Device, error)
		// GetByGUID resolves a device without a tenant filter. CIRA devices
		// authenticate by GUID and cannot present a tenant.
		GetByGUID(ctx context.Context, guid string, includeSecrets bool) (*dto.Device, error)
		UpdateConnectionStatus(ctx context.Context, guid string, status bool) error
		SetConnectionInstance(ctx context.Context, guid, instanceName string) error
		ClearConnectionInstance(ctx context.Context, guid, instanceName string) error
		ClearInstanceStatus(ctx context.Context, instanceName string) error
		UpdateLastSeen(ctx context.Context, guid string) error
		GetDistinctTags(ctx context.Context, tenantID string) ([]string, error)
		GetByTags(ctx context.Context, tags, method string, limit, offset int, orderBy entity.DeviceOrderBy, tenantID string) ([]dto.Device, error)
		Delete(ctx context.Context, guid, tenantID string) error
		Update(ctx context.Context, d *dto.Device, fields map[string]bool) (*dto.Device, error)
		Insert(ctx context.Context, d *dto.Device) (*dto.Device, error)
		// ResolveGUID retries the AMT UUID lookup for a device saved under a
		// placeholder guid and returns the device as it stands afterwards.
		ResolveGUID(ctx context.Context, guid, tenantID string) (*dto.Device, error)
		GetByColumn(ctx context.Context, columnName, queryValue, tenantID string) ([]dto.Device, error)
		// GetActivated returns every managed device: anything not left in Discovered,
		// including legacy rows with no discovery information.
		GetActivated(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]dto.Device, error)
		GetDiscovered(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]dto.Device, error)
		GetDeviceStateCounts(ctx context.Context, tenantID string) (activated, discovered int, err error)
		// Management Calls
		GetVersion(ctx context.Context, guid, tenantID string) (dto.Version, dtov2.Version, error)
		GetFeatures(ctx context.Context, guid, tenantID string) (dto.Features, dtov2.Features, error)
		SetFeatures(ctx context.Context, guid, tenantID string, features dto.Features) (dto.Features, dtov2.Features, error)
		GetAlarmOccurrences(ctx context.Context, guid, tenantID string) ([]dto.AlarmClockOccurrence, error)
		CreateAlarmOccurrences(ctx context.Context, guid, tenantID string, alarm dto.AlarmClockOccurrenceInput) (dto.AddAlarmOutput, error)
		DeleteAlarmOccurrences(ctx context.Context, guid, instanceID, tenantID string) error
		GetHardwareInfo(ctx context.Context, guid, tenantID string) (dto.HardwareInfo, error)
		GetPowerState(ctx context.Context, guid, tenantID string) (dto.PowerState, error)
		GetPowerCapabilities(ctx context.Context, guid, tenantID string) (dto.PowerCapabilities, error)
		GetRemoteEraseCapabilities(ctx context.Context, guid, tenantID string) (dto.BootCapabilities, error)
		GetRemoteEraseStatus(ctx context.Context, guid, tenantID string) (dtov2.RemoteEraseStatus, error)
		SetRemoteEraseOptions(ctx context.Context, guid, tenantID string, req dto.RemoteEraseRequest) error
		GetGeneralSettings(ctx context.Context, guid, tenantID string) (dto.GeneralSettings, error)
		CancelUserConsent(ctx context.Context, guid, tenantID string) (dto.UserConsentMessage, error)
		GetUserConsentCode(ctx context.Context, guid, tenantID string) (dto.UserConsentMessage, error)
		SendConsentCode(ctx context.Context, code dto.UserConsentCode, guid, tenantID string) (dto.UserConsentMessage, error)
		SendPowerAction(ctx context.Context, guid, tenantID string, action int) (power.PowerActionResponse, error)
		SetBootOptions(ctx context.Context, guid, tenantID string, bootSetting dto.BootSetting) (power.PowerActionResponse, error)
		GetAuditLog(ctx context.Context, startIndex int, guid, tenantID string) (dto.AuditLog, error)
		GetEventLog(ctx context.Context, startIndex, maxReadRecords int, guid, tenantID string) (dto.EventLogs, error)
		Redirect(ctx context.Context, conn *websocket.Conn, guid, mode string) error
		GetNetworkSettings(c context.Context, guid, tenantID string) (dto.NetworkSettings, error)
		GetWiredNetworkSettings(c context.Context, guid, tenantID string) (dto.WiredNetworkInfo, error)
		PatchWiredNetworkSettings(c context.Context, guid, tenantID string, req dto.WiredNetworkConfigRequest) error
		RequestWirelessStateChange(c context.Context, guid, tenantID string, requestedState wifi.RequestedState) (wifi.RequestedState, error)
		GetWirelessState(c context.Context, guid, tenantID string) (wifi.EnabledState, error)
		GetWirelessProfileSync(c context.Context, guid, tenantID string) (dto.WirelessProfileSyncResponse, error)
		SetWirelessProfileSync(c context.Context, guid, tenantID string, req dto.WirelessProfileSyncRequest) (dto.WirelessProfileSyncResponse, error)
		GetWirelessProfiles(c context.Context, guid, tenantID string) ([]dto.WirelessProfileResponse, error)
		AddWirelessProfile(c context.Context, guid, tenantID string, profile config.WirelessProfile) error
		DeleteWirelessProfile(c context.Context, guid, profileName, tenantID string) error
		UpdateWirelessProfile(c context.Context, guid, tenantID string, profile config.WirelessProfile) error
		GetCertificates(c context.Context, guid, tenantID string) (dto.SecuritySettings, error)
		GetTLSSettingData(c context.Context, guid, tenantID string) ([]dto.SettingDataResponse, error)
		GetDiskInfo(c context.Context, guid, tenantID string) (dto.DiskInfo, error)
		GetDeviceCertificate(c context.Context, guid, tenantID string) (dto.Certificate, error)
		AddCertificate(c context.Context, guid, tenantID string, certInfo dto.CertInfo) (string, error)
		DeleteCertificate(c context.Context, guid, instanceID, tenantID string) error
		GetBootSourceSetting(c context.Context, guid, tenantID string) ([]dto.BootSources, error)
		// KVM Screen Settings (IPS_ScreenSettingData)
		GetKVMScreenSettings(c context.Context, guid, tenantID string) (dto.KVMScreenSettings, error)
		SetKVMScreenSettings(c context.Context, guid, tenantID string, req dto.KVMScreenSettingsRequest) (dto.KVMScreenSettings, error)
		// Link Preference (AMT_EthernetPortSettings)
		SetLinkPreference(c context.Context, guid, tenantID string, req dto.LinkPreferenceRequest) (dto.LinkPreferenceResponse, error)
	}
)
