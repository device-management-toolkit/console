package adminauth_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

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
	getCalls int
	setCalls int
}

func (k *memoryKeyring) GetKeyValue(key string) (string, error) {
	k.getCalls++

	if k.failGet {
		return "", errKeyring
	}

	value, ok := k.values[key]
	if !ok {
		return "", security.ErrKeyNotFound
	}

	return value, nil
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

	return adminauth.New(keyring, jwtKey, "", logger.New("error")), keyring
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

func TestMissingKeyringEntriesAreNotStorageFailures(t *testing.T) {
	t.Parallel()

	uc := adminauth.New(&memoryKeyring{values: map[string]string{}}, jwtKey, "", logger.New("error"))

	_, err := uc.Authenticate(user, oldPass)
	require.ErrorIs(t, err, adminauth.ErrInvalidCredentials)

	_, err = uc.Tag()
	require.ErrorIs(t, err, adminauth.ErrInvalidCredentials)

	require.False(t, uc.Valid("any-tag"))
}

func TestHashIsReadFromKeyringOnce(t *testing.T) {
	t.Parallel()

	uc, keyring := newUseCase(t)
	tag, err := uc.Tag()
	require.NoError(t, err)

	reads := keyring.getCalls
	keyring.failGet = true

	for range 3 {
		require.True(t, uc.Valid(tag), "a cached hash must not need the keyring")
	}

	require.Equal(t, reads, keyring.getCalls)
}

func TestStartupHashSurvivesALockedKeyring(t *testing.T) {
	t.Parallel()

	hash, err := secrets.GeneratePBKDF2Hash(oldPass)
	require.NoError(t, err)

	keyring := &memoryKeyring{values: map[string]string{secrets.KeyringAdminUsernameKey: user}, failGet: true}
	uc := adminauth.New(keyring, jwtKey, hash, logger.New("error"))

	tag, err := uc.Tag()
	require.NoError(t, err)
	require.True(t, uc.Valid(tag))
	require.Zero(t, keyring.getCalls, "a startup hash must not need the keyring")
}

func TestValidRejectsEmptyUnknownAndUnreadable(t *testing.T) {
	t.Parallel()

	uc, _ := newUseCase(t)
	tag, err := uc.Tag()
	require.NoError(t, err)

	require.True(t, uc.Valid(tag))
	require.False(t, uc.Valid(""))
	require.False(t, uc.Valid("not-the-tag"))

	fresh, keyring := newUseCase(t)
	keyring.failGet = true

	require.False(t, fresh.Valid(tag), "an unreadable keyring must not validate tokens")

	_, err = fresh.Tag()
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
