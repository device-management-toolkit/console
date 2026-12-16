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

	// Drop the cached connection of the deleted device.
	uc.device.DestroyWsmanClient(dto.Device{GUID: strings.ToLower(guid)})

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
		storedMPSUsername := existing.MPSUsername

		mergeDeviceFields(existing, d, fields)
		d = existing

		d.ConnectionType = patchedConnectionType(d, fields, storedConnectionType, storedMPSUsername)
	}

	d1, err := uc.dtoToEntity(d)
	if err != nil {
		return nil, err
	}

	if err := resolveConnectionType(d1); err != nil {
		return nil, err
	}

	// Refreshed on every record edit; dtoToEntity doesn't copy it from the DTO.
	d1.LastUpdated = entity.Timestamp(time.Now())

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
	d1, err := uc.dtoToEntity(d)
	if err != nil {
		return nil, err
	}

	if d1.GUID == "" {
		d1.GUID = uuid.New().String()
	}

	if err := resolveConnectionType(d1); err != nil {
		return nil, err
	}

	// Server-managed: client values ignored. Nanosecond UTC keeps createddate
	// sortable and collision-free within a second.
	d1.ID = uuid.New().String()
	d1.CreatedDate = entity.Timestamp(time.Now())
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

// patchedConnectionType picks the connectionType after a PATCH. An explicit
// value wins. Otherwise the stored one is kept, unless the PATCH changed the
// MPS username: then it is empty, so it is derived again.
func patchedConnectionType(d *dto.Device, fields map[string]bool, stored, storedMPSUsername string) string {
	if fields["connectiontype"] && strings.TrimSpace(d.ConnectionType) != "" {
		return d.ConnectionType
	}

	if d.MPSUsername != storedMPSUsername {
		return ""
	}

	return stored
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

	if restored {
		// Drop a connection cached for the old hostname or credentials.
		uc.device.DestroyWsmanClient(dto.Device{GUID: d.GUID})
	}

	return restored, nil
}
