package devices

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	"github.com/device-management-toolkit/console/pkg/consoleerrors"
)

var (
	ErrDeviceUseCase = consoleerrors.CreateConsoleError("DevicesUseCase")
	ErrDatabase      = repoerrors.DatabaseError{Console: ErrDeviceUseCase}
	ErrNotFound      = repoerrors.NotFoundError{Console: ErrDeviceUseCase}
	ErrCancelled     = dto.CanceledError{Console: ErrDeviceUseCase}
)

// History - getting translate history from store.
func (uc *UseCase) GetCount(ctx context.Context, tenantID string) (int, error) {
	count, err := uc.repo.GetCount(ctx, tenantID)
	if err != nil {
		return 0, ErrDatabase.Wrap("Count", "uc.repo.GetCount", err)
	}

	return count, nil
}

func (uc *UseCase) Get(ctx context.Context, top, skip int, tenantID string) ([]dto.Device, error) {
	data, err := uc.repo.Get(ctx, top, skip, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("Get", "uc.repo.Get", err)
	}

	// iterate over the data and convert each entity to dto
	d1 := make([]dto.Device, len(data))

	for i := range data {
		tmpEntity := data[i] // create a new variable to avoid memory aliasing

		d, err := uc.entityToDTO(&tmpEntity)
		if err != nil {
			return nil, err
		}

		d1[i] = *d
	}

	return d1, nil
}

func (uc *UseCase) GetByColumn(ctx context.Context, columnName, queryValue, tenantID string) ([]dto.Device, error) {
	data, err := uc.repo.GetByColumn(ctx, columnName, queryValue, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("GetByColumn", "uc.repo.GetByColumn", err)
	}

	// iterate over the data and convert each entity to dto
	d1 := make([]dto.Device, len(data))

	for i := range data {
		tmpEntity := data[i] // create a new variable to avoid memory aliasing

		d, err := uc.entityToDTO(&tmpEntity)
		if err != nil {
			return nil, err
		}

		d1[i] = *d
	}

	return d1, nil
}

// entitiesToDTOs converts a slice of device entities into their DTO representations.
func (uc *UseCase) entitiesToDTOs(data []entity.Device) ([]dto.Device, error) {
	d1 := make([]dto.Device, len(data))

	for i := range data {
		tmpEntity := data[i] // create a new variable to avoid memory aliasing

		d, err := uc.entityToDTO(&tmpEntity)
		if err != nil {
			return nil, err
		}

		d1[i] = *d
	}

	return d1, nil
}

func (uc *UseCase) GetActivated(ctx context.Context, top, skip int, tenantID string) ([]dto.Device, error) {
	data, err := uc.repo.GetActivated(ctx, top, skip, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("GetActivated", "uc.repo.GetActivated", err)
	}

	return uc.entitiesToDTOs(data)
}

func (uc *UseCase) GetDiscovered(ctx context.Context, top, skip int, tenantID string) ([]dto.Device, error) {
	data, err := uc.repo.GetDiscovered(ctx, top, skip, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("GetDiscovered", "uc.repo.GetDiscovered", err)
	}

	return uc.entitiesToDTOs(data)
}

func (uc *UseCase) GetDeviceStateCounts(ctx context.Context, tenantID string) (activated, discovered int, err error) {
	activated, discovered, err = uc.repo.GetDeviceStateCounts(ctx, tenantID)
	if err != nil {
		return 0, 0, ErrDatabase.Wrap("GetDeviceStateCounts", "uc.repo.GetDeviceStateCounts", err)
	}

	return activated, discovered, nil
}

func (uc *UseCase) GetByID(ctx context.Context, guid, tenantID string, includeSecrets bool) (*dto.Device, error) {
	data, err := uc.repo.GetByID(ctx, strings.ToLower(guid), tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("GetByID", "uc.repo.GetByID", err)
	}

	if data == nil || data.GUID == "" {
		return nil, ErrNotFound
	}

	d2, err := uc.entityToDTO(data)
	if err != nil {
		return nil, err
	}

	if includeSecrets {
		if err := uc.decryptSecrets(d2, data); err != nil {
			return nil, err
		}
	}

	return d2, nil
}

// GetByGUID resolves a device without a tenant filter, for callers that
// identify themselves by GUID alone and cannot supply one.
func (uc *UseCase) GetByGUID(ctx context.Context, guid string, includeSecrets bool) (*dto.Device, error) {
	data, err := uc.repo.GetByGUID(ctx, strings.ToLower(guid))
	if err != nil {
		return nil, ErrDatabase.Wrap("GetByGUID", "uc.repo.GetByGUID", err)
	}

	if data == nil || data.GUID == "" {
		return nil, ErrNotFound
	}

	d2, err := uc.entityToDTO(data)
	if err != nil {
		return nil, err
	}

	if includeSecrets {
		if err := uc.decryptSecrets(d2, data); err != nil {
			return nil, err
		}
	}

	return d2, nil
}

func (uc *UseCase) decryptSecrets(d2 *dto.Device, data *entity.Device) error {
	var err error

	d2.Password, err = uc.safeRequirements.Decrypt(data.Password)
	if err != nil {
		return ErrDeviceUseCase.Wrap("decryptSecrets", "uc.safeRequirements.Decrypt Password", err)
	}

	if data.MPSPassword != nil {
		d2.MPSPassword, err = uc.safeRequirements.Decrypt(*data.MPSPassword)
		if err != nil {
			return ErrDeviceUseCase.Wrap("decryptSecrets", "uc.safeRequirements.Decrypt MPSPassword", err)
		}
	}

	if data.MEBXPassword != nil {
		d2.MEBXPassword, err = uc.safeRequirements.Decrypt(*data.MEBXPassword)
		if err != nil {
			return ErrDeviceUseCase.Wrap("decryptSecrets", "uc.safeRequirements.Decrypt MEBXPassword", err)
		}
	}

	return nil
}

func (uc *UseCase) GetDistinctTags(ctx context.Context, tenantID string) ([]string, error) {
	data, err := uc.repo.GetDistinctTags(ctx, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("GetDistinctTags", "uc.repo.GetDistinctTags", err)
	}

	allTags := make([]string, 0)

	for _, v := range data {
		tags := strings.Split(v, ",")

		allTags = append(allTags, tags...)
	}

	return allTags, nil
}

func (uc *UseCase) GetByTags(ctx context.Context, tags, method string, limit, offset int, tenantID string) ([]dto.Device, error) {
	splitTags := strings.Split(tags, ",")

	data, err := uc.repo.GetByTags(ctx, splitTags, method, limit, offset, tenantID)
	if err != nil {
		return nil, fmt.Errorf("DevicesUseCase - GetByTags - uc.repo.GetByTags: %w", err)
	}

	// iterate over the data and convert each entity to dto
	d1 := make([]dto.Device, len(data))

	for i := range data {
		tmpEntity := data[i] // create a new variable to avoid memory aliasing

		d, err := uc.entityToDTO(&tmpEntity)
		if err != nil {
			return nil, err
		}

		d1[i] = *d
	}

	return d1, nil
}

func (uc *UseCase) UpdateConnectionStatus(ctx context.Context, guid string, status bool) error {
	err := uc.repo.UpdateConnectionStatus(ctx, strings.ToLower(guid), status)
	if err != nil {
		return ErrDatabase.Wrap("UpdateConnectionStatus", "uc.repo.UpdateConnectionStatus", err)
	}

	return nil
}

func (uc *UseCase) UpdateLastSeen(ctx context.Context, guid string) error {
	err := uc.repo.UpdateLastSeen(ctx, strings.ToLower(guid))
	if err != nil {
		return ErrDatabase.Wrap("UpdateLastSeen", "uc.repo.UpdateLastSeen", err)
	}

	return nil
}

// Delete removes the device. With soft delete enabled the record is flagged
// instead, and adding the same GUID again restores it.
func (uc *UseCase) Delete(ctx context.Context, guid, tenantID string) error {
	remove := uc.repo.Delete
	if uc.softDelete {
		remove = uc.repo.SoftDelete
	}

	isSuccessful, err := remove(ctx, strings.ToLower(guid), tenantID)
	if err != nil {
		return ErrDatabase.Wrap("Delete", "uc.repo.Delete", err)
	}

	if !isSuccessful {
		return ErrNotFound
	}

	return nil
}

// Update persists d. fields == nil writes d as-is; non-nil merges only the
// listed JSON keys onto the existing record.
func (uc *UseCase) Update(ctx context.Context, d *dto.Device, fields map[string]bool) (*dto.Device, error) {
	if fields != nil {
		// A PATCH naming only server-managed or unknown keys edits nothing, so
		// it must not write the record or advance lastUpdated.
		if !hasEditableField(fields) {
			return uc.GetByID(ctx, d.GUID, d.TenantID, false)
		}

		existing, err := uc.GetByID(ctx, d.GUID, d.TenantID, true)
		if err != nil {
			return nil, err
		}

		storedConnectionType := existing.ConnectionType

		mergeDeviceFields(existing, d, fields)
		d = existing

		// A PATCH that omits connectionType, or sends it empty, keeps the stored
		// value. Only a row that has none (a legacy row, or a discovered device
		// that is now being managed) gets one derived below.
		if strings.TrimSpace(d.ConnectionType) == "" {
			d.ConnectionType = storedConnectionType
		}
	}

	d1, err := uc.dtoToEntity(d)
	if err != nil {
		return nil, err
	}

	if err := resolveConnectionType(d1); err != nil {
		return nil, err
	}

	// Refreshed on every record edit; dtoToEntity doesn't copy it from the DTO.
	d1.LastUpdated = time.Now().UTC().Format(time.RFC3339Nano)

	updated, err := uc.repo.Update(ctx, d1)
	if err != nil {
		return nil, ErrDatabase.Wrap("Update", "uc.repo.Update", err)
	}

	if !updated {
		return nil, ErrNotFound.Wrap("Update", "uc.repo.Update", nil)
	}

	updateDevice, err := uc.repo.GetByID(ctx, d1.GUID, d1.TenantID)
	if err != nil {
		return nil, err
	}

	d2, err := uc.entityToDTO(updateDevice)
	if err != nil {
		return nil, err
	}

	// invalidate connection cache
	uc.device.DestroyWsmanClient(*d2)

	return d2, nil
}

func (uc *UseCase) Insert(ctx context.Context, d *dto.Device) (*dto.Device, error) {
	// Server-managed: only Console marks a guid as a placeholder.
	if d.DeviceInfo != nil {
		d.DeviceInfo.GUIDUnresolved = nil
	}

	d1, err := uc.dtoToEntity(d)
	if err != nil {
		return nil, err
	}

	if d1.GUID == "" {
		if err := uc.assignGUID(ctx, d, d1); err != nil {
			return nil, err
		}
	}

	if err := resolveConnectionType(d1); err != nil {
		return nil, err
	}

	// Server-managed: client values ignored. Nanosecond UTC keeps createddate
	// sortable and collision-free within a second.
	d1.ID = uuid.New().String()
	d1.CreatedDate = time.Now().UTC().Format(time.RFC3339Nano)
	// Starts at createddate; only the main Update path refreshes it, never heartbeats.
	d1.LastUpdated = d1.CreatedDate

	_, err = uc.repo.Insert(ctx, d1)
	if err != nil {
		restored, restoreErr := uc.restoreDeleted(ctx, d1, err)
		if restoreErr != nil {
			return nil, restoreErr
		}

		if !restored {
			return nil, ErrDatabase.Wrap("Insert", "uc.repo.Insert", err)
		}
	}

	newDevice, err := uc.repo.GetByID(ctx, d1.GUID, d1.TenantID)
	if err != nil {
		return nil, err
	}

	d2, err := uc.entityToDTO(newDevice)
	if err != nil {
		return nil, err
	}

	if newDevice.Tags == "" {
		d2.Tags = []string{}
	}

	return d2, nil
}

// resolveConnectionType canonicalizes a client-supplied connectionType, or
// derives it when absent: a device provisioned with an MPS username reaches
// Console over CIRA, anything else is managed directly. A discovered device
// without an MPS username keeps none: Console does not yet know how it will
// be reached, so Direct would be a guess. Values other than CIRA or Direct
// (case-insensitive) are rejected.
func resolveConnectionType(d *entity.Device) error {
	switch strings.ToLower(strings.TrimSpace(d.ConnectionType)) {
	case "":
		switch {
		case d.MPSUsername != "":
			d.ConnectionType = entity.ConnectionTypeCIRA
		case d.Discovered != nil && *d.Discovered:
			d.ConnectionType = ""
		default:
			d.ConnectionType = entity.ConnectionTypeDirect
		}
	case "cira":
		d.ConnectionType = entity.ConnectionTypeCIRA
	case "direct":
		d.ConnectionType = entity.ConnectionTypeDirect
	default:
		return ValidationError{}.Wrap("resolveConnectionType", "connectionType", "connectionType must be CIRA or Direct")
	}

	return nil
}

// restoreDeleted handles an Insert that collided with a soft-deleted record
// for the same GUID and tenant: the record is revived in place with the new
// details, keeping its original id and createdDate when it has them. It
// returns false when the error is not a uniqueness conflict or the existing
// record is live, so the caller reports the original conflict.
func (uc *UseCase) restoreDeleted(ctx context.Context, d *entity.Device, insertErr error) (bool, error) {
	var notUnique repoerrors.NotUniqueError
	if !errors.As(insertErr, &notUnique) {
		return false, nil
	}

	restored, err := uc.repo.Restore(ctx, d)
	if err != nil {
		return false, ErrDatabase.Wrap("Insert", "uc.repo.Restore", err)
	}

	return restored, nil
}

// assignGUID gives a device that was added without a guid its key. Normally
// that is the AMT UUID read from the device. When the lookup fails and the
// caller asked for it (d.AllowUnresolved), the device is saved under a
// generated placeholder guid and marked guidUnresolved, so the lookup can be
// retried later; otherwise the lookup error is returned and nothing is saved.
func (uc *UseCase) assignGUID(ctx context.Context, d *dto.Device, stored *entity.Device) error {
	if d.Hostname == "" || d.Username == "" || d.Password == "" {
		return ValidationError{}.Wrap("Insert", "resolveGUID",
			"guid was omitted, so hostname, username, and password are required to read the AMT UUID from the device")
	}

	resolved, err := uc.resolveGUID(ctx, d.Hostname, stored)
	if err == nil {
		stored.GUID = resolved

		return nil
	}

	if !d.AllowUnresolved {
		return err
	}

	uc.log.Warn("device added under a placeholder guid; AMT UUID lookup failed: " + err.Error())

	info := dto.DeviceInfo{}
	if d.DeviceInfo != nil {
		info = *d.DeviceInfo
	}

	unresolved := true
	info.GUIDUnresolved = &unresolved

	deviceInfo, err := marshalDeviceInfo(&info)
	if err != nil {
		return err
	}

	stored.GUID = uuid.New().String()
	stored.DeviceInfo = deviceInfo

	return nil
}

// resolveGUID reads the AMT UUID from a device that was added without a guid,
// so the record is keyed by the hardware identity that rpc-go and CIRA present
// later rather than by a generated value nothing can ever match. The probe
// client is cached under a throwaway key for the lookup only and evicted
// afterwards; the real client is created on demand once the record exists.
func (uc *UseCase) resolveGUID(ctx context.Context, hostname string, stored *entity.Device) (string, error) {
	probe := *stored
	probe.GUID = "resolve-" + uuid.New().String()
	// The lookup always goes to the hostname. With an MPS username the client
	// would look for a CIRA connection under the throwaway guid and find none.
	probe.MPSUsername = ""

	defer uc.device.DestroyWsmanClient(dto.Device{GUID: probe.GUID})

	client, err := uc.device.SetupWsmanClient(ctx, probe, false, true)
	if err != nil {
		return "", uc.probeFailed(hostname, err)
	}

	amtUUID, err := client.GetUUID()
	if err != nil {
		return "", uc.probeFailed(hostname, err)
	}

	amtUUID = strings.ToLower(strings.TrimSpace(amtUUID))
	if amtUUID == "" {
		return "", ValidationError{}.Wrap("Insert", "resolveGUID", hostname+" returned an empty AMT UUID")
	}

	return amtUUID, nil
}

// probeFailed logs the raw lookup error for support and returns the short
// message shown to the caller.
func (uc *UseCase) probeFailed(hostname string, err error) error {
	uc.log.Warn("AMT UUID lookup on " + hostname + " failed: " + err.Error())

	return ValidationError{}.Wrap("Insert", "resolveGUID", describeProbeFailure(hostname, err))
}

// probeFailureHints maps substrings of the raw lookup error to the one short
// sentence shown to the user; the first match wins.
var probeFailureHints = []struct {
	markers  []string
	guidance func(host string) string
}{
	{
		// The device accepted the connection and then dropped it. CIRA is one
		// known reason, so it is offered as a possibility, not stated as fact.
		markers: []string{"forcibly closed", "connection reset"},
		guidance: func(host string) string {
			return host + " closed the connection before answering. One possible cause is that the device is configured for CIRA."
		},
	},
	{
		markers: []string{"refused"},
		guidance: func(host string) string {
			return host + " refused the connection. Check Use TLS, AMT activation, and whether the device uses CIRA."
		},
	},
	{
		markers: []string{"401", "unauthorized", "authentication", "digest"},
		guidance: func(host string) string {
			return host + " rejected the AMT username or password."
		},
	},
	{
		markers: []string{"tls", "certificate", "x509", "handshake"},
		guidance: func(host string) string {
			return "The secure connection to " + host + " failed. Check Use TLS and Allow Self-Signed Certificates."
		},
	},
	{
		markers: []string{"timeout", "timed out", "no route", "unreachable", "no such host", "failed to respond", "did not properly respond"},
		guidance: func(host string) string {
			return host + " could not be reached. Check the hostname and the network."
		},
	},
}

// describeProbeFailure turns the error from the AMT UUID lookup into one short
// sentence that names the likely cause. The raw error is not included: it can
// carry the device's whole reply, so the caller logs it instead.
func describeProbeFailure(host string, err error) string {
	cause := strings.ToLower(err.Error())

	for _, hint := range probeFailureHints {
		for _, marker := range hint.markers {
			if strings.Contains(cause, marker) {
				return hint.guidance(host)
			}
		}
	}

	return "Console could not read the AMT UUID from " + host + "."
}

// ResolveGUID retries the AMT UUID lookup for a device that was added under a
// placeholder guid (deviceInfo.guidUnresolved) and returns the device as it
// stands afterwards:
//   - not a placeholder: unchanged;
//   - the AMT UUID still cannot be read: a validation error with the reason,
//     nothing changes;
//   - AMT UUID read and unused: the record moves to that guid, same id;
//   - AMT UUID belongs to a soft-deleted record: that record is restored with
//     this record's details and the placeholder is removed;
//   - AMT UUID belongs to a live record: a conflict error, nothing changes.
func (uc *UseCase) ResolveGUID(ctx context.Context, guid, tenantID string) (*dto.Device, error) {
	stored, err := uc.repo.GetByID(ctx, strings.ToLower(guid), tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("ResolveGUID", "uc.repo.GetByID", err)
	}

	if stored == nil || stored.GUID == "" {
		return nil, ErrNotFound
	}

	info, err := unmarshalDeviceInfo(stored.DeviceInfo, stored.GUID)
	if err != nil {
		return nil, err
	}

	if info == nil || info.GUIDUnresolved == nil || !*info.GUIDUnresolved {
		return uc.entityToDTO(stored)
	}

	// A failed lookup is reported with the same short reason as on add. The
	// record is not touched and stays a placeholder.
	amtUUID, err := uc.resolveGUID(ctx, stored.Hostname, stored)
	if err != nil {
		return nil, err
	}

	placeholderGUID := stored.GUID

	info.GUIDUnresolved = nil

	stored.DeviceInfo, err = marshalDeviceInfo(info)
	if err != nil {
		return nil, err
	}

	stored.LastUpdated = time.Now().UTC().Format(time.RFC3339Nano)

	if err := uc.moveToResolvedGUID(ctx, stored, amtUUID); err != nil {
		return nil, err
	}

	uc.device.DestroyWsmanClient(dto.Device{GUID: placeholderGUID})

	return uc.GetByID(ctx, amtUUID, tenantID, false)
}

// moveToResolvedGUID re-keys d, a placeholder record whose marker the caller
// has already cleared, to the AMT UUID that was just read from the device.
func (uc *UseCase) moveToResolvedGUID(ctx context.Context, d *entity.Device, amtUUID string) error {
	placeholderGUID := d.GUID

	if amtUUID != placeholderGUID {
		restored, err := uc.claimResolvedGUID(ctx, d, amtUUID)
		if err != nil || restored {
			return err
		}
	}

	if _, err := uc.repo.Update(ctx, d); err != nil {
		return ErrDatabase.Wrap("ResolveGUID", "uc.repo.Update", err)
	}

	return nil
}

// claimResolvedGUID gives d the AMT UUID in place of its placeholder guid. A
// live record under that UUID is a conflict. A soft-deleted one is restored
// with d's details and the placeholder is dropped, the same rule as adding a
// device whose guid was soft-deleted; restored then reports that d is already
// written.
func (uc *UseCase) claimResolvedGUID(ctx context.Context, d *entity.Device, amtUUID string) (restored bool, err error) {
	placeholderGUID := d.GUID

	existing, err := uc.repo.GetByID(ctx, amtUUID, d.TenantID)
	if err != nil {
		return false, ErrDatabase.Wrap("ResolveGUID", "uc.repo.GetByID", err)
	}

	if existing != nil && existing.GUID != "" {
		conflict := repoerrors.NotUniqueError{Console: ErrDeviceUseCase}
		conflict.Console.Message = "this device is already registered as " + amtUUID

		return false, conflict
	}

	d.GUID = amtUUID

	restored, err = uc.repo.Restore(ctx, d)
	if err != nil {
		return false, ErrDatabase.Wrap("ResolveGUID", "uc.repo.Restore", err)
	}

	if restored {
		if _, err := uc.repo.Delete(ctx, placeholderGUID, d.TenantID); err != nil {
			return false, ErrDatabase.Wrap("ResolveGUID", "uc.repo.Delete", err)
		}

		return true, nil
	}

	moved, err := uc.repo.ChangeGUID(ctx, placeholderGUID, amtUUID, d.TenantID)
	if err != nil {
		return false, ErrDatabase.Wrap("ResolveGUID", "uc.repo.ChangeGUID", err)
	}

	// Another request moved or deleted the placeholder after it was read.
	// Writing d now would land on a record this request does not own.
	if !moved {
		return false, ErrNotFound
	}

	return false, nil
}
