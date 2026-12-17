package v1

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/controller/httpapi/middleware"
	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
)

const (
	// maxExportRecords is the hard cap on records returned by a single export.
	maxExportRecords = 500

	// exportTimeout bounds how long an export may take before it is abandoned.
	exportTimeout = 60 * time.Second

	outcomeSuccess = "success"
	outcomeError   = "error"
)

// export handles GET /api/v1/devices/export. It returns a tenant-scoped,
// snapshot of every device details stored in deatabase.
func (dr *deviceRoutes) export(c *gin.Context) {
	start := time.Now()

	userID := ""
	tenantID := middleware.TenantID(c)

	ctx, cancel := context.WithTimeout(c.Request.Context(), exportTimeout)
	defer cancel()

	devicesList, err := dr.t.Get(ctx, maxExportRecords, 0, entity.DeviceOrderBy{}, tenantID)
	if err != nil {
		dr.logExportAudit(c, userID, tenantID, 0, time.Since(start), outcomeError+": "+err.Error())
		dr.l.Error(err, "http - devices - v1 - export")
		// Never emit a partial file: discard everything and signal unavailability.
		c.JSON(http.StatusServiceUnavailable, gin.H{errorKey: "export unavailable"})

		return
	}

	records := make([]dto.DeviceExportRecord, 0, len(devicesList))
	for i := range devicesList {
		records = append(records, flatToNested(&devicesList[i]))
	}

	resp := dto.DeviceExport{
		Metadata: dto.ExportMetadata{
			ExportedAt: time.Now().UTC(),
			SwVersion:  swVersion(),
		},
		Summary: dto.ExportSummary{TotalCount: len(records)},
		Data:    records,
	}

	dr.logExportAudit(c, userID, tenantID, len(records), time.Since(start), outcomeSuccess)
	c.JSON(http.StatusOK, resp)
}

// swVersion formats the running software version for the export metadata.
func swVersion() string {
	version := "unknown"
	if config.ConsoleConfig != nil {
		version = config.ConsoleConfig.Version
	}

	return "console " + version
}

// logExportAudit writes a server-side audit record for every export attempt,
func (dr *deviceRoutes) logExportAudit(c *gin.Context, userID, tenantID string, count int, dur time.Duration, outcome string) {
	serverHostname, _ := os.Hostname()

	msg := fmt.Sprintf("device export | outcome=%q userId=%q tenantId=%q sourceIp=%q serverHostname=%q deviceCount=%d durationMs=%d",
		outcome, userID, tenantID, c.ClientIP(), serverHostname, count, dur.Milliseconds())

	dr.l.Info(msg)
}

// flatToNested maps a flat stored device into the nested export shape.
// This is the single place where flat->nested shaping happens, so SQL and
// MongoDB backends produce an identical response.
func flatToNested(d *dto.Device) dto.DeviceExportRecord {
	tags := d.Tags
	if tags == nil {
		tags = []string{}
	}

	record := dto.DeviceExportRecord{
		GUID:         d.GUID,
		Hostname:     d.Hostname,
		FriendlyName: d.FriendlyName,
		Tags:         tags,
		TenantID:     d.TenantID,
		DeviceInfo: dto.DeviceExportInfo{
			BMC: nil, // export-gap: high-level BMC data is not collected yet.
		},
	}

	info := d.DeviceInfo
	if info == nil {
		return record
	}

	record.FirstDiscovered = info.FirstDiscovered
	record.LastSynced = info.LastSynced
	// export-gap: lastUpdated has no writer yet; add once the device DTO gains a lastUpdated field.

	record.DeviceInfo.ME = buildExportME(d, info)
	record.DeviceInfo.OS = buildExportOS(info)
	record.DeviceInfo.Platform = buildExportPlatform(info)

	return record
}

// buildExportME returns the ME subsystem, or nil for devices without a
// Management Engine
func buildExportME(d *dto.Device, info *dto.DeviceInfo) *dto.ExportME {
	network := buildExportMENetwork(info.MENetwork)

	hasME := info.FWVersion != "" || info.FWSku != "" || info.CurrentMode != "" ||
		(info.AMTEnabledInBIOS != nil && *info.AMTEnabledInBIOS) ||
		info.HECIAvailable != nil || network != nil
	if !hasME {
		return nil
	}

	me := &dto.ExportME{
		DNSSuffix:         d.DNSSuffix,
		CurrentMode:       info.CurrentMode,
		MEBXEnabledInBIOS: info.AMTEnabledInBIOS,
		FWVersion:         info.FWVersion,
		FWBuild:           info.FWBuild,
		FWSku:             info.FWSku,
		Features:          info.Features,
		TLSMode:           info.TLSMode,
		DHCPEnabled:       info.DHCPEnabled,
		CertHashes:        info.CertHashes,
		UPID:              info.UPID,
		HECIAvailable:     info.HECIAvailable,
	}

	if network != nil {
		me.Network = network
	} else if info.IPAddress != "" {
		me.Network = &dto.ExportMENetwork{
			Wired: &dto.ExportMEInterface{
				IPAddress:   info.IPAddress,
				DHCPEnabled: info.DHCPEnabled,
			},
		}
	}

	return me
}

func buildExportMENetwork(network *dto.MENetworkInfo) *dto.ExportMENetwork {
	if network == nil {
		return nil
	}

	exportNetwork := &dto.ExportMENetwork{
		Wired:    buildExportMEInterface(network.Wired),
		Wireless: buildExportMEInterface(network.Wireless),
	}
	if exportNetwork.Wired == nil && exportNetwork.Wireless == nil {
		return nil
	}

	return exportNetwork
}

func buildExportMEInterface(adapter *dto.MEInterfaceInfo) *dto.ExportMEInterface {
	if adapter == nil {
		return nil
	}

	if adapter.IPAddress == "" && adapter.DHCPEnabled == nil && adapter.DHCPMode == "" &&
		adapter.LinkStatus == "" && adapter.MACAddress == "" {
		return nil
	}

	exportAdapter := dto.ExportMEInterface(*adapter)

	return &exportAdapter
}

// buildExportOS returns the OS subsystem, or nil when no OS data was reported.
func buildExportOS(info *dto.DeviceInfo) *dto.ExportOS {
	network := buildExportOSNetwork(info.OSNetwork)

	hasOS := info.OSName != "" || info.OSVersion != "" || info.OSDistro != "" ||
		info.OSIPAddress != "" || info.LMSInstalled != nil || info.LMSVersion != "" ||
		info.MEInterfaceVersion != "" || info.MonitorConnected != nil || info.IEEE8021XEnabled != nil ||
		info.IsElevated != nil || info.DNSSuffixOS != "" || network != nil
	if !hasOS {
		return nil
	}

	osInfo := &dto.ExportOS{
		DNSSuffix:          info.DNSSuffixOS,
		Name:               info.OSName,
		Version:            info.OSVersion,
		Distro:             info.OSDistro,
		LMSInstalled:       info.LMSInstalled,
		LMSVersion:         info.LMSVersion,
		MEInterfaceVersion: info.MEInterfaceVersion,
		MonitorConnected:   info.MonitorConnected,
		IEEE8021XEnabled:   info.IEEE8021XEnabled,
		IsElevated:         info.IsElevated,
	}

	if network != nil {
		osInfo.Network = network
	} else if info.OSIPAddress != "" {
		osInfo.Network = &dto.ExportOSNetwork{
			Wired: []dto.ExportOSInterface{{IPAddress: info.OSIPAddress}},
		}
	}

	return osInfo
}

func buildExportOSNetwork(network *dto.OSNetworkInfo) *dto.ExportOSNetwork {
	if network == nil {
		return nil
	}

	wired := make([]dto.ExportOSInterface, 0, len(network.Wired))
	for _, adapter := range network.Wired {
		if exportAdapter := buildExportOSInterface(&adapter); exportAdapter != nil {
			wired = append(wired, *exportAdapter)
		}
	}

	exportNetwork := &dto.ExportOSNetwork{
		Wired:    wired,
		Wireless: buildExportOSInterface(network.Wireless),
	}
	if len(exportNetwork.Wired) == 0 && exportNetwork.Wireless == nil {
		return nil
	}

	return exportNetwork
}

func buildExportOSInterface(adapter *dto.OSInterfaceInfo) *dto.ExportOSInterface {
	if adapter == nil {
		return nil
	}

	if adapter.Name == "" && adapter.IPAddress == "" && adapter.DHCPEnabled == nil &&
		adapter.LinkStatus == "" && adapter.MACAddress == "" {
		return nil
	}

	exportAdapter := dto.ExportOSInterface(*adapter)

	return &exportAdapter
}

// buildExportPlatform returns the platform subsystem, or nil when no platform
// data was reported.
func buildExportPlatform(info *dto.DeviceInfo) *dto.ExportPlatform {
	hasAdapters := info.PlatformAdapters != nil &&
		(len(info.PlatformAdapters.Wired) > 0 || len(info.PlatformAdapters.Wireless) > 0)
	if info.CPUModel == "" && info.EthernetAdapterCount == nil && !hasAdapters {
		return nil
	}

	platform := &dto.ExportPlatform{
		CPU:                  info.CPUModel,
		EthernetAdapterCount: info.EthernetAdapterCount,
	}
	if hasAdapters {
		platform.Adapters = &dto.ExportPlatformAdapters{
			Wired:    info.PlatformAdapters.Wired,
			Wireless: info.PlatformAdapters.Wireless,
		}
	}

	return platform
}
