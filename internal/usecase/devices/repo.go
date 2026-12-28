package devices

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"syscall"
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

func (uc *UseCase) Get(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]dto.Device, error) {
	data, err := uc.repo.Get(ctx, top, skip, orderBy, tenantID)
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

func (uc *UseCase) GetActivated(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]dto.Device, error) {
	data, err := uc.repo.GetActivated(ctx, top, skip, orderBy, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("GetActivated", "uc.repo.GetActivated", err)
	}

	return uc.entitiesToDTOs(data)
}

func (uc *UseCase) GetDiscovered(ctx context.Context, top, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]dto.Device, error) {
	data, err := uc.repo.GetDiscovered(ctx, top, skip, orderBy, tenantID)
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

func (uc *UseCase) GetByTags(ctx context.Context, tags, method string, limit, offset int, orderBy entity.DeviceOrderBy, tenantID string) ([]dto.Device, error) {
	splitTags := strings.Split(tags, ",")

	data, err := uc.repo.GetByTags(ctx, splitTags, method, limit, offset, orderBy, tenantID)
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

func (uc *UseCase) SetConnectionInstance(ctx context.Context, guid, instanceName string) error {
	err := uc.repo.SetConnectionInstance(ctx, strings.ToLower(guid), instanceName)
	if err != nil {
		return ErrDatabase.Wrap("SetConnectionInstance", "uc.repo.SetConnectionInstance", err)
	}

	return nil
}

func (uc *UseCase) ClearConnectionInstance(ctx context.Context, guid, instanceName string) error {
	err := uc.repo.ClearConnectionInstance(ctx, strings.ToLower(guid), instanceName)
	if err != nil {
		return ErrDatabase.Wrap("ClearConnectionInstance", "uc.repo.ClearConnectionInstance", err)
	}

	return nil
}

func (uc *UseCase) ClearInstanceStatus(ctx context.Context, instanceName string) error {
	err := uc.repo.ClearInstanceStatus(ctx, instanceName)
	if err != nil {
		return ErrDatabase.Wrap("ClearInstanceStatus", "uc.repo.ClearInstanceStatus", err)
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

	var updated bool
	if fields == nil {
		updated, err = uc.repo.Update(ctx, d1)
	} else {
		writeFields := withConnectionType(fields, d.ConnectionType, d1.ConnectionType)
		updated, err = uc.repo.UpdateFields(ctx, d1, writeFields)
	}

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
			return nil, uc.describeConflict(ctx, d1, err)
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

func withConnectionType(fields map[string]bool, before, after string) map[string]bool {
	if before == after {
		return fields
	}

	writeFields := make(map[string]bool, len(fields)+1)
	for field, selected := range fields {
		writeFields[field] = selected
	}

	writeFields["connectiontype"] = true

	return writeFields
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

// ExistsError reports that an add collided with a live record for the same
// GUID. It names that record and says whether it is still in Discovered, so a
// client can offer to move it to Managed instead of failing. It unwraps to
// the original conflict, which keeps the 409 mapping.
type ExistsError struct {
	GUID       string
	Discovered bool
	Err        error
}

func (e ExistsError) Error() string { return e.Err.Error() }

func (e ExistsError) Unwrap() error { return e.Err }

// FriendlyMessage is the short text shown to the user.
func (e ExistsError) FriendlyMessage() string {
	if e.Discovered {
		return "This device is already in Discovered."
	}

	return "This device is already added."
}

// describeConflict turns a uniqueness conflict on Insert into an ExistsError
// when the existing record can be read. Any other error is wrapped as before.
func (uc *UseCase) describeConflict(ctx context.Context, d *entity.Device, insertErr error) error {
	wrapped := ErrDatabase.Wrap("Insert", "uc.repo.Insert", insertErr)

	var notUnique repoerrors.NotUniqueError
	if !errors.As(insertErr, &notUnique) {
		return wrapped
	}

	existing, err := uc.repo.GetByID(ctx, d.GUID, d.TenantID)
	if err != nil || existing == nil {
		return wrapped
	}

	// The discovered flag is read back as part of the stored device info.
	discovered := false
	if view, dtoErr := uc.entityToDTO(existing); dtoErr == nil && view.DeviceInfo != nil && view.DeviceInfo.Discovered != nil {
		discovered = *view.DeviceInfo.Discovered
	}

	return ExistsError{GUID: existing.GUID, Discovered: discovered, Err: wrapped}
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

// assignGUID keys a device added without a guid: a placeholder by default, the AMT UUID with d.TestConnection.
func (uc *UseCase) assignGUID(ctx context.Context, d *dto.Device, stored *entity.Device) error {
	if !d.TestConnection {
		// A CIRA device signs in with its AMT UUID, so a placeholder could never connect.
		if d.MPSUsername != "" || strings.EqualFold(strings.TrimSpace(d.ConnectionType), entity.ConnectionTypeCIRA) {
			return ValidationError{}.Wrap("Insert", "resolveGUID",
				"A CIRA device cannot be added without its guid. Add the device with its guid.")
		}

		return uc.assignPlaceholderGUID(d, stored)
	}

	if d.Hostname == "" || d.Username == "" || d.Password == "" {
		return ValidationError{}.Wrap("Insert", "resolveGUID",
			"guid was omitted, so hostname, username, and password are required to read the AMT UUID from the device")
	}

	resolved, err := uc.resolveGUID(ctx, d.Hostname, stored)
	if err != nil {
		return err
	}

	stored.GUID = resolved

	return nil
}

// assignPlaceholderGUID sets a generated guid, marked guidUnresolved when a later lookup is possible.
func (uc *UseCase) assignPlaceholderGUID(d *dto.Device, stored *entity.Device) error {
	stored.GUID = uuid.New().String()

	if d.Hostname == "" || d.Username == "" || d.Password == "" {
		return nil
	}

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

	amtUUID, err := uc.readAMTUUID(ctx, probe)
	if err != nil {
		return "", uc.probeFailed(hostname, err)
	}

	amtUUID = strings.ToLower(strings.TrimSpace(amtUUID))
	if amtUUID == "" {
		return "", ValidationError{}.Wrap("Insert", "resolveGUID", hostname+" returned an empty AMT UUID")
	}

	return amtUUID, nil
}

// readAMTUUID reads the AMT UUID and gives up after guidLookupTimeout. GetUUID
// takes no context, and the WSMAN client waits at least 30 seconds.
func (uc *UseCase) readAMTUUID(ctx context.Context, probe entity.Device) (string, error) {
	type result struct {
		uuid string
		err  error
	}

	done := make(chan result, 1)

	go func() {
		var r result

		client, err := uc.device.SetupWsmanClient(ctx, probe, false, true)
		if err != nil {
			r.err = err
		} else {
			r.uuid, r.err = client.GetUUID()
		}

		// Evict the probe client before reporting.
		uc.device.DestroyWsmanClient(dto.Device{GUID: probe.GUID})

		done <- r
	}()

	timer := time.NewTimer(uc.guidLookupTimeout)
	defer timer.Stop()

	select {
	case r := <-done:
		return r.uuid, r.err
	case <-timer.C:
		return "", context.DeadlineExceeded
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// probeFailed logs the raw lookup error for support and returns the short
// message shown to the caller.
func (uc *UseCase) probeFailed(hostname string, err error) error {
	uc.log.Warn("AMT UUID lookup on " + hostname + " failed: " + err.Error())

	return ValidationError{}.Wrap("Insert", "resolveGUID", describeProbeFailure(hostname, err))
}

// resolveWriteAttempts: how often ResolveGUID retries a write that lost to an edit.
const resolveWriteAttempts = 3

// Winsock error numbers. On Windows the syscall.E* constants never match.
const (
	wsaeNetUnreach  = syscall.Errno(10051)
	wsaeConnAborted = syscall.Errno(10053)
	wsaeConnReset   = syscall.Errno(10054)
	wsaeTimedOut    = syscall.Errno(10060)
	wsaeConnRefused = syscall.Errno(10061)
	wsaeHostUnreach = syscall.Errno(10065)
)

// describeProbeFailure names the likely cause of a failed AMT UUID lookup in
// one short sentence. It reads the error's type, not its text, and leaves the
// raw error for the log.
func describeProbeFailure(host string, err error) string {
	switch {
	case isAnyOf(err, syscall.ECONNRESET, syscall.ECONNABORTED, wsaeConnReset, wsaeConnAborted):
		// Dropped after connecting; the cause is unknown.
		return host + " closed the connection."
	case isAnyOf(err, syscall.ECONNREFUSED, wsaeConnRefused):
		return host + " refused the connection. Check Use TLS, AMT activation, and whether the device uses CIRA."
	case isTLSFailure(err):
		return "The secure connection to " + host + " failed. Check Use TLS and Allow Self-Signed Certificates."
	case isUnreachable(err):
		return host + " could not be reached. Check the hostname and the network."
	case isUnauthorized(err):
		return host + " rejected the AMT username or password."
	}

	return "Console could not read the AMT UUID from " + host + "."
}

func isAnyOf(err error, targets ...error) bool {
	for _, target := range targets {
		if errors.Is(err, target) {
			return true
		}
	}

	return false
}

// isTLSFailure: a failed handshake or certificate check, or a Use TLS mismatch.
func isTLSFailure(err error) bool {
	var (
		verification *tls.CertificateVerificationError
		recordHeader tls.RecordHeaderError
		alert        tls.AlertError
		unknownCA    x509.UnknownAuthorityError
		hostname     x509.HostnameError
		invalid      x509.CertificateInvalidError
	)

	return errors.Is(err, http.ErrSchemeMismatch) ||
		errors.As(err, &verification) || errors.As(err, &recordHeader) || errors.As(err, &alert) ||
		errors.As(err, &unknownCA) || errors.As(err, &hostname) || errors.As(err, &invalid)
}

// isUnreachable: a timeout, an unknown host, or no route.
func isUnreachable(err error) bool {
	var (
		netErr net.Error
		dnsErr *net.DNSError
	)

	return errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &netErr) && netErr.Timeout()) ||
		errors.As(err, &dnsErr) ||
		isAnyOf(err, syscall.ETIMEDOUT, syscall.EHOSTUNREACH, syscall.ENETUNREACH, wsaeTimedOut, wsaeHostUnreach, wsaeNetUnreach)
}

// isUnauthorized: AMT answered 401. go-wsman-messages has no typed error for
// it, so the status line of its message is checked.
func isUnauthorized(err error) bool {
	status, _, _ := strings.Cut(err.Error(), "\n")

	return strings.Contains(status, "post received: 401") || strings.Contains(status, "failed digest auth")
}

// ResolveGUID looks up the AMT UUID of a device that was added under a
// placeholder guid (deviceInfo.guidUnresolved) and returns the device as it
// stands afterwards:
//   - not a placeholder: unchanged;
//   - the AMT UUID cannot be read: a validation error with the reason,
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

	// The lookup is slow, so the record is read again. The write is retried
	// when an edit lands between that read and the write.
	for range resolveWriteAttempts {
		resolved, done, err := uc.writeResolvedGUID(ctx, placeholderGUID, tenantID, amtUUID)
		if err != nil || done {
			return resolved, err
		}
	}

	conflict := repoerrors.NotUniqueError{Console: ErrDeviceUseCase}
	conflict.Console.Message = "the device was edited while it was being resolved; try again"

	return nil, conflict
}

// writeResolvedGUID reads the placeholder and moves it to amtUUID. done is
// false when an edit landed between the read and the write.
func (uc *UseCase) writeResolvedGUID(ctx context.Context, placeholderGUID, tenantID, amtUUID string) (resolved *dto.Device, done bool, err error) {
	current, info, err := uc.readPlaceholder(ctx, placeholderGUID, tenantID)
	if err != nil {
		return nil, false, err
	}

	if info == nil {
		// Another request resolved it meanwhile.
		resolved, err = uc.entityToDTO(current)

		return resolved, true, err
	}

	readDeviceInfo := current.DeviceInfo
	info.GUIDUnresolved = nil

	current.DeviceInfo, err = marshalDeviceInfo(info)
	if err != nil {
		return nil, false, err
	}

	current.LastUpdated = entity.Timestamp(time.Now())

	moved, err := uc.moveToResolvedGUID(ctx, current, readDeviceInfo, amtUUID)
	if err != nil || !moved {
		return nil, false, err
	}

	uc.device.DestroyWsmanClient(dto.Device{GUID: placeholderGUID})

	resolved, err = uc.GetByID(ctx, amtUUID, tenantID, false)

	return resolved, true, err
}

// readPlaceholder reads the record under guid. info is its device info while
// the record is still a placeholder, and nil once it no longer is.
func (uc *UseCase) readPlaceholder(ctx context.Context, guid, tenantID string) (*entity.Device, *dto.DeviceInfo, error) {
	current, err := uc.repo.GetByID(ctx, guid, tenantID)
	if err != nil {
		return nil, nil, ErrDatabase.Wrap("ResolveGUID", "uc.repo.GetByID", err)
	}

	if current == nil || current.GUID == "" {
		return nil, nil, ErrNotFound
	}

	info, err := unmarshalDeviceInfo(current.DeviceInfo, current.GUID)
	if err != nil {
		return nil, nil, err
	}

	if info == nil || info.GUIDUnresolved == nil || !*info.GUIDUnresolved {
		return current, nil, nil
	}

	return current, info, nil
}

// moveToResolvedGUID re-keys placeholder d to amtUUID. A live record there is
// a conflict; a soft-deleted one is restored with d's details. Otherwise only
// guid, device info and lastUpdated are written, in one statement. It returns
// false when the record no longer holds readDeviceInfo.
func (uc *UseCase) moveToResolvedGUID(ctx context.Context, d *entity.Device, readDeviceInfo, amtUUID string) (bool, error) {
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

	restored, err := uc.repo.Restore(ctx, d)
	if err != nil {
		return false, ErrDatabase.Wrap("ResolveGUID", "uc.repo.Restore", err)
	}

	if restored {
		if _, err := uc.repo.Delete(ctx, placeholderGUID, d.TenantID); err != nil {
			return false, ErrDatabase.Wrap("ResolveGUID", "uc.repo.Delete", err)
		}

		return true, nil
	}

	moved, err := uc.repo.ChangeGUID(ctx, placeholderGUID, amtUUID, d.TenantID, readDeviceInfo, d.DeviceInfo, d.LastUpdated)
	if err != nil {
		return false, ErrDatabase.Wrap("ResolveGUID", "uc.repo.ChangeGUID", err)
	}

	return moved, nil
}
