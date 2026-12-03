// Package authsetup implements first-run administrator setup for
// AUTH_SECRET_BACKEND=keyring: a one-time token, held only in memory, that
// authorizes writing the first administrator credentials to the OS keyring.
package authsetup

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/pkg/secrets"
)

const (
	setupTokenLifetime = 10 * time.Minute
	setupTokenSize     = 32
	maxUsernameLength  = 64
)

var (
	ErrAlreadyConfigured  = errors.New("administrator credentials are already configured")
	ErrInvalidCredentials = errors.New("invalid administrator credentials")
	ErrInvalidSetupToken  = errors.New("invalid setup token")
	// ErrSetupTokenExpired means the token lifetime has passed; only a restart issues a new one.
	ErrSetupTokenExpired = errors.New("setup token expired")
)

// Manager owns the one-time setup token. The token is never written to disk,
// so the CLI, browser launch, tray, and setup listener share one Manager.
type Manager struct {
	store security.Storager
	now   func() time.Time

	mu        sync.Mutex // guards token and expiresAt, and serializes Bootstrap
	token     string
	expiresAt time.Time
	done      chan struct{} // closed once Bootstrap succeeds
}

// NewManager issues a setup token. Call it only when both keyring entries are
// absent.
func NewManager(store security.Storager) (*Manager, error) {
	raw := make([]byte, setupTokenSize)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate setup token: %w", err)
	}

	m := &Manager{
		store: store,
		now:   time.Now,
		token: base64.RawURLEncoding.EncodeToString(raw),
		done:  make(chan struct{}),
	}
	m.expiresAt = m.now().Add(setupTokenLifetime)

	return m, nil
}

// SetupToken returns the pending token, or "" once setup has completed.
func (m *Manager) SetupToken() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.token
}

// SetupRequired reports whether both keyring entries are still absent.
func (m *Manager) SetupRequired() (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.keyringEmpty()
}

// Bootstrap stores the first administrator credentials if token is valid and
// the keyring is still empty. The token is single-use.
func (m *Manager) Bootstrap(token, username, password, confirmation string) error {
	if !isValidAdminUsername(username) || strings.TrimSpace(password) != password ||
		password != confirmation || !secrets.IsStrongAdminPassword(password) {
		return ErrInvalidCredentials
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	empty, err := m.keyringEmpty()
	if err != nil {
		return err
	}

	if !empty {
		return ErrAlreadyConfigured
	}

	if m.token == "" {
		return ErrInvalidSetupToken
	}

	if !m.now().Before(m.expiresAt) {
		return ErrSetupTokenExpired
	}

	if subtle.ConstantTimeCompare([]byte(token), []byte(m.token)) != 1 {
		return ErrInvalidSetupToken
	}

	hash, err := secrets.GeneratePBKDF2Hash(password)
	if err != nil {
		return fmt.Errorf("hash administrator password: %w", err)
	}

	if err := m.store.SetKeyValue(secrets.KeyringAdminUsernameKey, username); err != nil {
		return fmt.Errorf("store administrator username: %w", err)
	}

	if err := m.store.SetKeyValue(secrets.KeyringAdminPasswordKey, hash); err != nil {
		if rollbackErr := m.store.DeleteKeyValue(secrets.KeyringAdminUsernameKey); rollbackErr != nil && !errors.Is(rollbackErr, security.ErrKeyNotFound) {
			return fmt.Errorf("store administrator password hash: %w (also failed to roll back username: %w)", err, rollbackErr)
		}

		return fmt.Errorf("store administrator password hash: %w", err)
	}

	m.token = ""
	// Bootstrap succeeds at most once: the token is cleared under m.mu above.
	close(m.done)

	return nil
}

// Done returns a channel that is closed once setup has completed, so the tray
// and terminal can announce it without polling.
func (m *Manager) Done() <-chan struct{} {
	return m.done
}

// Expired reports whether the pending token's lifetime has passed. Only a
// restart issues a new token.
func (m *Manager) Expired() bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.token != "" && !m.now().Before(m.expiresAt)
}

func (m *Manager) keyringEmpty() (bool, error) {
	_, usernameErr := m.store.GetKeyValue(secrets.KeyringAdminUsernameKey)
	_, passwordErr := m.store.GetKeyValue(secrets.KeyringAdminPasswordKey)
	usernameMissing := errors.Is(usernameErr, security.ErrKeyNotFound)
	passwordMissing := errors.Is(passwordErr, security.ErrKeyNotFound)

	switch {
	case usernameErr != nil && !usernameMissing:
		return false, fmt.Errorf("read administrator username from keyring: %w", usernameErr)
	case passwordErr != nil && !passwordMissing:
		return false, fmt.Errorf("read administrator password hash from keyring: %w", passwordErr)
	}

	return usernameMissing && passwordMissing, nil
}

// isValidAdminUsername applies the username rule of the former terminal
// prompt: 1-64 ASCII letters, digits, dots, underscores, or hyphens, starting
// with a letter or digit.
func isValidAdminUsername(username string) bool {
	if username == "" || len(username) > maxUsernameLength {
		return false
	}

	for index, char := range username {
		isLetterOrDigit := char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9'
		if index == 0 && !isLetterOrDigit {
			return false
		}

		if !isLetterOrDigit && char != '.' && char != '_' && char != '-' {
			return false
		}
	}

	return true
}
