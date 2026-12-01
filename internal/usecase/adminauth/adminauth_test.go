package adminauth_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/usecase/adminauth"
	"github.com/device-management-toolkit/console/pkg/logger"
	"github.com/device-management-toolkit/console/pkg/secrets"
)

const (
	user    = "admin"
	oldPass = "Old-Secret-123!"
	newPass = "New-Secret-123!"
	jwtKey  = "test-jwt-key"
)

var errKeyring = errors.New("keyring locked")

type memoryKeyring struct {
	values   map[string]string
	failGet  bool
	failSet  bool
	setCalls int
}

func (k *memoryKeyring) GetKeyValue(key string) (string, error) {
	if k.failGet {
		return "", errKeyring
	}

	return k.values[key], nil
}

func (k *memoryKeyring) SetKeyValue(key, value string) error {
	k.setCalls++

	if k.failSet {
		return errKeyring
	}

	k.values[key] = value

	return nil
}

func newUseCase(t *testing.T) (*adminauth.UseCase, *memoryKeyring) {
	t.Helper()

	hash, err := secrets.GeneratePBKDF2Hash(oldPass)
	require.NoError(t, err)

	keyring := &memoryKeyring{values: map[string]string{
		secrets.KeyringAdminUsernameKey: user,
		secrets.KeyringAdminPasswordKey: hash,
	}}

	return adminauth.New(keyring, jwtKey, logger.New("error")), keyring
}

func TestAuthenticate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, user, pass string
		fail             bool
		wantErr          error
	}{
		{name: "valid", user: user, pass: oldPass},
		{name: "wrong password", user: user, pass: "wrong", wantErr: adminauth.ErrInvalidCredentials},
		{name: "wrong username", user: "other", pass: oldPass, wantErr: adminauth.ErrInvalidCredentials},
		{name: "keyring unavailable", user: user, pass: oldPass, fail: true, wantErr: adminauth.ErrStorageUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			uc, keyring := newUseCase(t)
			keyring.failGet = tt.fail

			tag, err := uc.Authenticate(tt.user, tt.pass)
			require.ErrorIs(t, err, tt.wantErr)

			if tt.wantErr == nil {
				require.NotEmpty(t, tag)
				require.True(t, uc.Valid(tag))
			}
		})
	}
}

func TestValidRejectsEmptyUnknownAndUnreadable(t *testing.T) {
	t.Parallel()

	uc, keyring := newUseCase(t)
	tag, err := uc.Tag()
	require.NoError(t, err)

	require.True(t, uc.Valid(tag))
	require.False(t, uc.Valid(""))
	require.False(t, uc.Valid("not-the-tag"))

	keyring.failGet = true

	require.False(t, uc.Valid(tag), "an unreadable keyring must not validate tokens")

	_, err = uc.Tag()
	require.ErrorIs(t, err, adminauth.ErrStorageUnavailable)
}

func TestChangePasswordRevokesEarlierTags(t *testing.T) {
	t.Parallel()

	uc, keyring := newUseCase(t)
	before, err := uc.Tag()
	require.NoError(t, err)

	require.NoError(t, uc.ChangePassword(oldPass, newPass, newPass))
	require.True(t, secrets.VerifyPBKDF2Hash(keyring.values[secrets.KeyringAdminPasswordKey], newPass))
	require.False(t, uc.Valid(before))

	_, err = uc.Authenticate(user, oldPass)
	require.ErrorIs(t, err, adminauth.ErrInvalidCredentials)

	_, err = uc.Authenticate(user, newPass)
	require.NoError(t, err)
}

func TestChangePasswordRejections(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                   string
		current, next, confirm string
		failGet, failSet       bool
		wantErr                error
	}{
		{name: "missing", current: "", next: newPass, confirm: newPass, wantErr: adminauth.ErrFieldsRequired},
		{name: "mismatch", current: oldPass, next: newPass, confirm: newPass + "x", wantErr: adminauth.ErrConfirmationMismatch},
		{name: "weak", current: oldPass, next: "weakpass", confirm: "weakpass", wantErr: adminauth.ErrWeakPassword},
		{name: "wrong current", current: "Wrong-1!aa", next: newPass, confirm: newPass, wantErr: adminauth.ErrInvalidCredentials},
		{name: "same", current: oldPass, next: oldPass, confirm: oldPass, wantErr: adminauth.ErrSamePassword},
		{name: "read fails", current: oldPass, next: newPass, confirm: newPass, failGet: true, wantErr: adminauth.ErrStorageUnavailable},
		{name: "write fails", current: oldPass, next: newPass, confirm: newPass, failSet: true, wantErr: adminauth.ErrStorageUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			uc, keyring := newUseCase(t)
			original := keyring.values[secrets.KeyringAdminPasswordKey]
			keyring.failGet, keyring.failSet = tt.failGet, tt.failSet

			require.ErrorIs(t, uc.ChangePassword(tt.current, tt.next, tt.confirm), tt.wantErr)
			require.Equal(t, original, keyring.values[secrets.KeyringAdminPasswordKey], "stored hash must be unchanged")
		})
	}
}
