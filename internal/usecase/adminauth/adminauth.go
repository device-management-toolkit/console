// Package adminauth owns the standalone administrator credentials held in the
// OS keyring: verifying a login, changing the password, and binding issued
// tokens to the stored password hash so a password change revokes them.
package adminauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"sync"

	"github.com/device-management-toolkit/console/pkg/logger"
	"github.com/device-management-toolkit/console/pkg/secrets"
)

// CredentialClaim is the JWT claim that binds a token to the stored password hash.
const CredentialClaim = "cred"

var (
	// ErrInvalidCredentials means the username or password did not match.
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrStorageUnavailable means the keyring could not be read or written.
	ErrStorageUnavailable = errors.New("password storage is unavailable")
	// ErrFieldsRequired means a required password field was empty.
	ErrFieldsRequired = errors.New("current password, new password, and confirmation are required")
	// ErrConfirmationMismatch means the new password and its confirmation differ.
	ErrConfirmationMismatch = errors.New("password confirmation does not match")
	// ErrWeakPassword means the new password does not meet the administrator password policy.
	ErrWeakPassword = errors.New("new password must be at least 8 characters and contain " +
		"a lowercase letter, an uppercase letter, a digit, and a symbol")
	// ErrSamePassword means the new password equals the current one.
	ErrSamePassword = errors.New("new password must differ from current password")
)

// Keyring is the part of the OS keyring this use case needs.
type Keyring interface {
	GetKeyValue(key string) (string, error)
	SetKeyValue(key, value string) error
}

// Feature is what controllers depend on.
type Feature interface {
	// Authenticate checks the username and password and returns the credential tag for new tokens.
	Authenticate(username, password string) (string, error)
	// Tag returns the credential tag for the currently stored password hash.
	Tag() (string, error)
	// Valid reports whether tag matches the currently stored password hash.
	Valid(tag string) bool
	// ChangePassword replaces the stored password after verifying the current one.
	ChangePassword(current, newPassword, confirmation string) error
}

// UseCase implements Feature on top of the keyring.
type UseCase struct {
	keyring Keyring
	jwtKey  string
	l       logger.Interface

	// changeMu serializes password changes.
	changeMu sync.Mutex
}

var _ Feature = (*UseCase)(nil)

// New returns a UseCase. The keyring is read on every call, so a password
// change takes effect immediately.
func New(keyring Keyring, jwtKey string, l logger.Interface) *UseCase {
	return &UseCase{keyring: keyring, jwtKey: jwtKey, l: l}
}

// tagFor is a keyed, non-reversible tag of a stored password hash.
func (u *UseCase) tagFor(storedHash string) string {
	mac := hmac.New(sha256.New, []byte(u.jwtKey))
	mac.Write([]byte(storedHash))

	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (u *UseCase) Authenticate(username, password string) (string, error) {
	storedUsername, err := u.keyring.GetKeyValue(secrets.KeyringAdminUsernameKey)
	if err != nil {
		u.l.Error(err, "adminauth - Authenticate - read username")

		return "", ErrStorageUnavailable
	}

	storedHash, err := u.keyring.GetKeyValue(secrets.KeyringAdminPasswordKey)
	if err != nil {
		u.l.Error(err, "adminauth - Authenticate - read password hash")

		return "", ErrStorageUnavailable
	}

	if storedHash == "" {
		return "", ErrInvalidCredentials
	}

	passwordMatches := secrets.VerifyPBKDF2Hash(storedHash, password)
	usernameMatches := subtle.ConstantTimeCompare([]byte(username), []byte(storedUsername)) == 1

	if !passwordMatches || !usernameMatches {
		return "", ErrInvalidCredentials
	}

	return u.tagFor(storedHash), nil
}

func (u *UseCase) Tag() (string, error) {
	storedHash, err := u.keyring.GetKeyValue(secrets.KeyringAdminPasswordKey)
	if err != nil {
		u.l.Error(err, "adminauth - Tag - read password hash")

		return "", ErrStorageUnavailable
	}

	return u.tagFor(storedHash), nil
}

func (u *UseCase) Valid(tag string) bool {
	if tag == "" {
		return false
	}

	storedHash, err := u.keyring.GetKeyValue(secrets.KeyringAdminPasswordKey)
	if err != nil {
		u.l.Error(err, "adminauth - Valid - read password hash")

		return false
	}

	return hmac.Equal([]byte(tag), []byte(u.tagFor(storedHash)))
}

func (u *UseCase) ChangePassword(current, newPassword, confirmation string) error {
	switch {
	case current == "" || newPassword == "" || confirmation == "":
		return ErrFieldsRequired
	case newPassword != confirmation:
		return ErrConfirmationMismatch
	case !secrets.IsStrongAdminPassword(newPassword):
		return ErrWeakPassword
	}

	u.changeMu.Lock()
	defer u.changeMu.Unlock()

	storedHash, err := u.keyring.GetKeyValue(secrets.KeyringAdminPasswordKey)
	if err != nil {
		u.l.Error(err, "adminauth - ChangePassword - read password hash")

		return ErrStorageUnavailable
	}

	if !secrets.VerifyPBKDF2Hash(storedHash, current) {
		return ErrInvalidCredentials
	}

	if newPassword == current {
		return ErrSamePassword
	}

	newHash, err := secrets.GeneratePBKDF2Hash(newPassword)
	if err != nil {
		u.l.Error(err, "adminauth - ChangePassword - hash new password")

		return ErrStorageUnavailable
	}

	if err := u.keyring.SetKeyValue(secrets.KeyringAdminPasswordKey, newHash); err != nil {
		u.l.Error(err, "adminauth - ChangePassword - store password hash")

		return ErrStorageUnavailable
	}

	return nil
}
