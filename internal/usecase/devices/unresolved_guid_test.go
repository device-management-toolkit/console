package devices_test

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	"github.com/device-management-toolkit/console/internal/usecase/devices"
)

const (
	unresolvedTenant   = "tenant-id-456"
	placeholderGUID    = "0f8fad5b-d9cb-469f-a165-70867728950e"
	resolvedAMTUUID    = "4c4c4544-0046-3510-8050-c2c04f365033"
	unresolvedInfoJSON = `{"guidUnresolved":true}`
)

var errLookupTimeout error = &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}

// guidUnresolved reads the placeholder marker out of a stored deviceinfo blob.
func guidUnresolved(t *testing.T, deviceInfo string) bool {
	t.Helper()

	if deviceInfo == "" {
		return false
	}

	var info dto.DeviceInfo

	require.NoError(t, json.Unmarshal([]byte(deviceInfo), &info))

	return info.GUIDUnresolved != nil && *info.GUIDUnresolved
}

// TestInsert_AllowUnresolved: with the opt-in, a device whose AMT UUID cannot
// be read is saved under a generated placeholder guid and marked, so the
// lookup can be retried later. Without it nothing is saved (covered by
// TestInsert_ResolvesGUIDFromDevice).
func TestInsert_AllowUnresolved(t *testing.T) {
	t.Parallel()

	incoming := func() *dto.Device {
		return &dto.Device{
			TenantID: unresolvedTenant, Hostname: "10.0.0.5", Username: "admin", Password: "P@ssw0rd",
			AllowUnresolved: true,
		}
	}

	t.Run("saves under a placeholder guid when the lookup fails", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)
		client := mocks.NewMockManagement(gomock.NewController(t))

		management.EXPECT().SetupWsmanClient(context.Background(), gomock.Any(), false, true).Return(client, nil)
		client.EXPECT().GetUUID().Return("", errLookupTimeout)
		management.EXPECT().DestroyWsmanClient(gomock.Any())

		var savedGUID string

		repo.EXPECT().
			Insert(context.Background(), gomock.Any()).
			DoAndReturn(func(_ context.Context, d *entity.Device) (string, error) {
				require.NotEmpty(t, d.GUID)
				require.True(t, guidUnresolved(t, d.DeviceInfo))
				require.Equal(t, entity.ConnectionTypeDirect, d.ConnectionType)

				savedGUID = d.GUID

				return "", nil
			})
		repo.EXPECT().
			GetByID(context.Background(), gomock.Any(), unresolvedTenant).
			DoAndReturn(func(_ context.Context, guid, _ string) (*entity.Device, error) {
				return &entity.Device{GUID: guid, TenantID: unresolvedTenant, DeviceInfo: unresolvedInfoJSON}, nil
			})

		got, err := useCase.Insert(context.Background(), incoming())
		require.NoError(t, err)
		require.Equal(t, savedGUID, got.GUID)
		require.NotNil(t, got.DeviceInfo)
		require.NotNil(t, got.DeviceInfo.GUIDUnresolved)
		require.True(t, *got.DeviceInfo.GUIDUnresolved)
	})

	t.Run("uses the AMT UUID and no marker when the lookup works", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)
		client := mocks.NewMockManagement(gomock.NewController(t))

		management.EXPECT().SetupWsmanClient(context.Background(), gomock.Any(), false, true).Return(client, nil)
		client.EXPECT().GetUUID().Return(resolvedAMTUUID, nil)
		management.EXPECT().DestroyWsmanClient(gomock.Any())
		repo.EXPECT().
			Insert(context.Background(), gomock.Any()).
			DoAndReturn(func(_ context.Context, d *entity.Device) (string, error) {
				require.Equal(t, resolvedAMTUUID, d.GUID)
				require.False(t, guidUnresolved(t, d.DeviceInfo))

				return "", nil
			})
		repo.EXPECT().
			GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).
			Return(&entity.Device{GUID: resolvedAMTUUID, TenantID: unresolvedTenant}, nil)

		_, err := useCase.Insert(context.Background(), incoming())
		require.NoError(t, err)
	})

	t.Run("does not save a CIRA device under a placeholder", func(t *testing.T) {
		t.Parallel()

		for name, change := range map[string]func(*dto.Device){
			"mpsusername set":     func(d *dto.Device) { d.MPSUsername = "admin" },
			"connectionType CIRA": func(d *dto.Device) { d.ConnectionType = "cira" },
		} {
			change := change

			t.Run(name, func(t *testing.T) {
				t.Parallel()

				useCase, _, management := devicesTest(t)
				client := mocks.NewMockManagement(gomock.NewController(t))

				management.EXPECT().SetupWsmanClient(context.Background(), gomock.Any(), false, true).Return(client, nil)
				client.EXPECT().GetUUID().Return("", errLookupTimeout)
				management.EXPECT().DestroyWsmanClient(gomock.Any())

				in := incoming()
				change(in)

				_, err := useCase.Insert(context.Background(), in)

				var validationErr devices.ValidationError

				require.ErrorAs(t, err, &validationErr)
				require.Contains(t, validationErr.Console.FriendlyMessage(), "Add the device with its guid")
			})
		}
	})

	t.Run("still requires hostname and credentials", func(t *testing.T) {
		t.Parallel()

		useCase, _, _ := devicesTest(t)

		_, err := useCase.Insert(context.Background(), &dto.Device{TenantID: unresolvedTenant, Hostname: "10.0.0.5", AllowUnresolved: true})

		var validationErr devices.ValidationError

		require.ErrorAs(t, err, &validationErr)
	})

	t.Run("ignores a marker sent by the client", func(t *testing.T) {
		t.Parallel()

		useCase, repo, _ := devicesTest(t)

		marker := true

		repo.EXPECT().
			Insert(context.Background(), gomock.Any()).
			DoAndReturn(func(_ context.Context, d *entity.Device) (string, error) {
				require.False(t, guidUnresolved(t, d.DeviceInfo))

				return "", nil
			})
		repo.EXPECT().
			GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).
			Return(&entity.Device{GUID: resolvedAMTUUID, TenantID: unresolvedTenant}, nil)

		_, err := useCase.Insert(context.Background(), &dto.Device{
			GUID: resolvedAMTUUID, TenantID: unresolvedTenant,
			DeviceInfo: &dto.DeviceInfo{GUIDUnresolved: &marker},
		})
		require.NoError(t, err)
	})
}

func TestResolveGUID(t *testing.T) {
	t.Parallel()

	placeholder := func() *entity.Device {
		return &entity.Device{
			GUID: placeholderGUID, TenantID: unresolvedTenant, Hostname: "10.0.0.5", Username: "admin",
			Password: "encrypted", ID: "record-id", DeviceInfo: unresolvedInfoJSON,
		}
	}

	// lookup wires the WSMAN probe to return amtUUID or err.
	lookup := func(t *testing.T, management *mocks.MockWSMAN, amtUUID string, err error) {
		t.Helper()

		client := mocks.NewMockManagement(gomock.NewController(t))

		management.EXPECT().SetupWsmanClient(context.Background(), gomock.Any(), false, true).Return(client, nil)
		client.EXPECT().GetUUID().Return(amtUUID, err)
	}

	t.Run("returns not found for a missing device", func(t *testing.T) {
		t.Parallel()

		useCase, repo, _ := devicesTest(t)

		repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(nil, nil)

		_, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)
		require.ErrorIs(t, err, devices.ErrNotFound)
	})

	t.Run("leaves a device with a real guid alone", func(t *testing.T) {
		t.Parallel()

		useCase, repo, _ := devicesTest(t)

		repo.EXPECT().
			GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).
			Return(&entity.Device{GUID: resolvedAMTUUID, TenantID: unresolvedTenant}, nil)

		got, err := useCase.ResolveGUID(context.Background(), resolvedAMTUUID, unresolvedTenant)
		require.NoError(t, err)
		require.Equal(t, resolvedAMTUUID, got.GUID)
	})

	t.Run("reports why the lookup failed and changes nothing", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)

		repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(placeholder(), nil)
		lookup(t, management, "", errLookupTimeout)
		management.EXPECT().DestroyWsmanClient(gomock.Any())

		// gomock fails the test on any write: the placeholder must stay as it is.
		_, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)

		var validationErr devices.ValidationError

		require.ErrorAs(t, err, &validationErr)
		require.Contains(t, validationErr.Console.FriendlyMessage(), "could not be reached")
	})

	t.Run("stops when the placeholder was deleted during the write", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)

		gomock.InOrder(
			// Read before the lookup, after it, and once more after the missed write.
			repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(placeholder(), nil).Times(2),
			repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(nil, nil),
		)
		lookup(t, management, resolvedAMTUUID, nil)
		management.EXPECT().DestroyWsmanClient(gomock.Any())
		repo.EXPECT().GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).Return(nil, nil)
		repo.EXPECT().Restore(context.Background(), gomock.Any()).Return(false, nil)
		repo.EXPECT().
			ChangeGUID(context.Background(), placeholderGUID, resolvedAMTUUID, unresolvedTenant, gomock.Any(), gomock.Any(), gomock.Any()).
			Return(false, nil)

		_, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)
		require.ErrorIs(t, err, devices.ErrNotFound)
	})

	t.Run("retries the write with an edit made between the read and the write", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)

		edited := placeholder()
		edited.DeviceInfo = `{"guidUnresolved":true,"osName":"edited late"}`

		gomock.InOrder(
			repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(placeholder(), nil).Times(2),
			repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(edited, nil),
		)
		lookup(t, management, resolvedAMTUUID, nil)
		management.EXPECT().DestroyWsmanClient(gomock.Any()).Times(2)
		repo.EXPECT().GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).Return(nil, nil).Times(2)
		repo.EXPECT().Restore(context.Background(), gomock.Any()).Return(false, nil).Times(2)
		gomock.InOrder(
			repo.EXPECT().
				ChangeGUID(context.Background(), placeholderGUID, resolvedAMTUUID, unresolvedTenant, placeholder().DeviceInfo, gomock.Any(), gomock.Any()).
				Return(false, nil),
			repo.EXPECT().
				ChangeGUID(context.Background(), placeholderGUID, resolvedAMTUUID, unresolvedTenant, edited.DeviceInfo, gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _, _, _, _, deviceInfo, _ string) (bool, error) {
					require.Contains(t, deviceInfo, "edited late")
					require.False(t, guidUnresolved(t, deviceInfo))

					return true, nil
				}),
		)
		repo.EXPECT().
			GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).
			Return(&entity.Device{GUID: resolvedAMTUUID, TenantID: unresolvedTenant}, nil)

		_, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)
		require.NoError(t, err)
	})

	t.Run("returns a conflict when every write loses to an edit", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)

		// A fresh copy each time: every read still finds a placeholder.
		repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).
			DoAndReturn(func(context.Context, string, string) (*entity.Device, error) { return placeholder(), nil }).
			Times(4)
		lookup(t, management, resolvedAMTUUID, nil)
		management.EXPECT().DestroyWsmanClient(gomock.Any())
		repo.EXPECT().GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).Return(nil, nil).Times(3)
		repo.EXPECT().Restore(context.Background(), gomock.Any()).Return(false, nil).Times(3)
		repo.EXPECT().
			ChangeGUID(context.Background(), placeholderGUID, resolvedAMTUUID, unresolvedTenant, gomock.Any(), gomock.Any(), gomock.Any()).
			Return(false, nil).Times(3)

		_, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)

		var conflict repoerrors.NotUniqueError

		require.ErrorAs(t, err, &conflict)
	})

	t.Run("moves the record to the AMT UUID and clears the marker", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)

		// Read before the lookup and again after it.
		repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(placeholder(), nil).Times(2)
		lookup(t, management, "4C4C4544-0046-3510-8050-C2C04F365033", nil)
		management.EXPECT().DestroyWsmanClient(gomock.Any()).Times(2)
		repo.EXPECT().GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).Return(nil, nil)
		repo.EXPECT().Restore(context.Background(), gomock.Any()).Return(false, nil)
		// Only guid, device info and lastUpdated are written; gomock fails the
		// test on repo.Update, which would write the whole record.
		repo.EXPECT().
			ChangeGUID(context.Background(), placeholderGUID, resolvedAMTUUID, unresolvedTenant, gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _, _, readDeviceInfo, deviceInfo, lastUpdated string) (bool, error) {
				require.Equal(t, placeholder().DeviceInfo, readDeviceInfo)
				require.False(t, guidUnresolved(t, deviceInfo))
				require.NotEmpty(t, lastUpdated)

				return true, nil
			})
		repo.EXPECT().
			GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).
			Return(&entity.Device{GUID: resolvedAMTUUID, TenantID: unresolvedTenant, ID: "record-id"}, nil)

		got, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)
		require.NoError(t, err)
		require.Equal(t, resolvedAMTUUID, got.GUID)
		require.Equal(t, "record-id", got.ID)
	})

	t.Run("keeps an edit made while the device was being read", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)

		const editedInfo = `{"guidUnresolved":true,"osName":"edited meanwhile"}`

		edited := placeholder()
		edited.DeviceInfo = editedInfo

		gomock.InOrder(
			repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(placeholder(), nil),
			repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(edited, nil),
		)
		lookup(t, management, resolvedAMTUUID, nil)
		management.EXPECT().DestroyWsmanClient(gomock.Any()).Times(2)
		repo.EXPECT().GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).Return(nil, nil)
		repo.EXPECT().Restore(context.Background(), gomock.Any()).Return(false, nil)
		repo.EXPECT().
			ChangeGUID(context.Background(), placeholderGUID, resolvedAMTUUID, unresolvedTenant, gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _, _, readDeviceInfo, deviceInfo, _ string) (bool, error) {
				require.Equal(t, editedInfo, readDeviceInfo)
				require.Contains(t, deviceInfo, "edited meanwhile")
				require.False(t, guidUnresolved(t, deviceInfo))

				return true, nil
			})
		repo.EXPECT().
			GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).
			Return(&entity.Device{GUID: resolvedAMTUUID, TenantID: unresolvedTenant}, nil)

		_, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)
		require.NoError(t, err)
	})

	t.Run("writes nothing when another request resolved it meanwhile", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)

		gomock.InOrder(
			repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(placeholder(), nil),
			repo.EXPECT().
				GetByID(context.Background(), placeholderGUID, unresolvedTenant).
				Return(&entity.Device{GUID: placeholderGUID, TenantID: unresolvedTenant}, nil),
		)
		lookup(t, management, resolvedAMTUUID, nil)
		management.EXPECT().DestroyWsmanClient(gomock.Any())

		got, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)
		require.NoError(t, err)
		require.Equal(t, placeholderGUID, got.GUID)
	})

	t.Run("conflicts when a live record already has the AMT UUID", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)

		// Read before the lookup and again after it.
		repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(placeholder(), nil).Times(2)
		lookup(t, management, resolvedAMTUUID, nil)
		management.EXPECT().DestroyWsmanClient(gomock.Any())
		repo.EXPECT().
			GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).
			Return(&entity.Device{GUID: resolvedAMTUUID, TenantID: unresolvedTenant}, nil)

		_, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)

		var notUnique repoerrors.NotUniqueError

		require.ErrorAs(t, err, &notUnique)
		require.Contains(t, notUnique.Console.FriendlyMessage(), resolvedAMTUUID)
	})

	t.Run("restores a soft-deleted record that has the AMT UUID", func(t *testing.T) {
		t.Parallel()

		useCase, repo, management := devicesTest(t)

		// Read before the lookup and again after it.
		repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(placeholder(), nil).Times(2)
		lookup(t, management, resolvedAMTUUID, nil)
		management.EXPECT().DestroyWsmanClient(gomock.Any()).Times(2)
		repo.EXPECT().GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).Return(nil, nil)
		repo.EXPECT().
			Restore(context.Background(), gomock.Any()).
			DoAndReturn(func(_ context.Context, d *entity.Device) (bool, error) {
				require.Equal(t, resolvedAMTUUID, d.GUID)
				require.Equal(t, "10.0.0.5", d.Hostname)

				return true, nil
			})
		repo.EXPECT().Delete(context.Background(), placeholderGUID, unresolvedTenant).Return(true, nil)
		repo.EXPECT().
			GetByID(context.Background(), resolvedAMTUUID, unresolvedTenant).
			Return(&entity.Device{GUID: resolvedAMTUUID, TenantID: unresolvedTenant, ID: "old-id"}, nil)

		got, err := useCase.ResolveGUID(context.Background(), placeholderGUID, unresolvedTenant)
		require.NoError(t, err)
		require.Equal(t, "old-id", got.ID)
	})
}

// TestUpdate_NullDeviceInfoKeepsUnresolvedMarker: a PATCH that sends
// "deviceInfo": null clears the client's data but not the server-managed
// placeholder-guid marker.
func TestUpdate_NullDeviceInfoKeepsUnresolvedMarker(t *testing.T) {
	t.Parallel()

	const placeholderGUID = "0b9f3d52-6c0e-4c53-9d2a-5f1f0a7f3c11"

	useCase, repo, management := devicesTest(t)

	stored := &entity.Device{GUID: placeholderGUID, TenantID: unresolvedTenant, DeviceInfo: unresolvedInfoJSON}

	repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(stored, nil)
	repo.EXPECT().
		UpdateFields(context.Background(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, d *entity.Device, _ map[string]bool) (bool, error) {
			require.True(t, guidUnresolved(t, d.DeviceInfo), "the marker must survive a null deviceInfo")

			return true, nil
		})
	repo.EXPECT().GetByID(context.Background(), placeholderGUID, unresolvedTenant).Return(stored, nil)
	management.EXPECT().DestroyWsmanClient(gomock.Any())

	_, err := useCase.Update(
		context.Background(),
		&dto.Device{GUID: placeholderGUID, TenantID: unresolvedTenant},
		map[string]bool{"guid": true, "deviceinfo": true},
	)
	require.NoError(t, err)
}
