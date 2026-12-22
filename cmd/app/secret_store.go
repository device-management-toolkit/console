package main

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/authsetup"
	"github.com/device-management-toolkit/console/pkg/secrets"
)

const (
	keyringServiceName   = secrets.KeyringServiceName
	keyringAdminUsername = secrets.KeyringAdminUsernameKey
	keyringAdminPassword = secrets.KeyringAdminPasswordKey
)

var (
	errKeystoreUnavailable     = errors.New("OS keyring is unavailable; ensure a supported keyring is installed, unlocked, and accessible to this user before restarting Console")
	errPartialAdminCredentials = errors.New("partial administrator credentials are present; delete Console's administrator credentials from the OS keyring and restart Console")
	errInvalidAdminCredentials = errors.New("administrator credentials are incomplete or invalid; delete Console's administrator credentials from the OS keyring and restart Console")
)

type credentialStore interface {
	GetKeyValue(key string) (string, error)
	SetKeyValue(key, value string) error
	DeleteKeyValue(key string) error
}

var newKeyringStorageFunc = func() credentialStore {
	return security.NewKeyRingStorage(keyringServiceName)
}

// handleAdminCredentials resolves the standalone administrator credentials.
// It returns the first-run setup Manager when keyring setup is pending, or nil.
func handleAdminCredentials(cfg *config.Config) *authsetup.Manager {
	if cfg.Disabled {
		log.Print("Auth is disabled; skipping admin credential resolution.")

		return nil
	}

	if cfg.ClientID != "" {
		log.Print("OAuth2/OIDC is configured; skipping standalone admin credential resolution.")

		return nil
	}

	switch cfg.SecretBackend {
	case "config":
		handleAdminPassword(cfg)
	case "keyring":
		manager, err := loadKeyringAdminCredentials(cfg, newKeyringStorageFunc())
		if err != nil {
			log.Fatalf("keyring admin credentials: %v", err)
		}

		return manager
	default:
		log.Fatalf("%v", config.ErrAuthSecretBackendInvalid)
	}

	return nil
}

// loadKeyringAdminCredentials loads the keyring administrator credentials. When
// both entries are absent it returns the first-run setup Manager instead.
func loadKeyringAdminCredentials(cfg *config.Config, store credentialStore) (*authsetup.Manager, error) {
	if store == nil {
		return nil, errKeystoreUnavailable
	}

	username, usernameErr := store.GetKeyValue(keyringAdminUsername)
	passwordHash, passwordErr := store.GetKeyValue(keyringAdminPassword)
	usernameMissing := errors.Is(usernameErr, security.ErrKeyNotFound)
	passwordMissing := errors.Is(passwordErr, security.ErrKeyNotFound)

	switch {
	case usernameErr != nil && !usernameMissing:
		return nil, fmt.Errorf("reading administrator username from OS keyring; ensure the keyring is available and unlocked: %w", usernameErr)
	case passwordErr != nil && !passwordMissing:
		return nil, fmt.Errorf("reading administrator password hash from OS keyring; ensure the keyring is available and unlocked: %w", passwordErr)
	case usernameMissing && passwordMissing:
		return authsetup.NewManager(store)
	case usernameMissing || passwordMissing:
		return nil, errPartialAdminCredentials
	case strings.TrimSpace(username) == "" || !secrets.IsPBKDF2Hash(passwordHash):
		return nil, errInvalidAdminCredentials
	}

	cfg.AdminUsername = username
	cfg.AdminPassword = passwordHash

	return nil, nil
}
