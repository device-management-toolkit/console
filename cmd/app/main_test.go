package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/app"
	"github.com/device-management-toolkit/console/internal/authsetup"
	"github.com/device-management-toolkit/console/internal/certificates"
	"github.com/device-management-toolkit/console/pkg/logger"
	"github.com/device-management-toolkit/console/pkg/secrets"
	vault "github.com/device-management-toolkit/console/pkg/secrets/vault"
)

type mockCredentialStore struct {
	values      map[string]string
	errMap      map[string]error
	deletedKeys []string
}

func TestLogSetupURL(t *testing.T) {
	var output bytes.Buffer

	originalOutput := log.Writer()
	originalIsTerminal := logWriterIsTerminal

	log.SetOutput(&output)
	t.Cleanup(func() {
		log.SetOutput(originalOutput)

		logWriterIsTerminal = originalIsTerminal
	})

	t.Setenv("NO_COLOR", "1")

	// Interactive terminal: the URL and token are printed in every build, so a
	// host without a browser (for example over SSH) can still complete setup.
	logWriterIsTerminal = func() bool { return true }

	logSetupURL("https://localhost:44283", "one-time-token")
	assert.Contains(t, output.String(), "Setup URL (one-time token expires in 10 minutes): https://localhost:44283/setup#one-time-token")
	assert.Contains(t, output.String(), "If the setup page asks for a token, enter: one-time-token")

	output.Reset()
	logSetupURL("https://localhost:44283", "")
	assert.Empty(t, output.String(), "nothing to print once setup has completed")

	// Redirected output (file, pipe, journal): the token must not be written.
	logWriterIsTerminal = func() bool { return false }

	logSetupURL("https://localhost:44283", "one-time-token")
	assert.NotContains(t, output.String(), "one-time-token")
	assert.Contains(t, output.String(), "interactive terminal")
}

func TestSetupURLLogMessageCanBeColored(t *testing.T) {
	t.Parallel()

	message := setupURLLogMessage("https://localhost:44283", "one-time-token", true)

	assert.Contains(t, message, "\033[1;36mSetup URL\033[0m")
	assert.Contains(t, message, "\033[1;33mhttps://localhost:44283/setup#one-time-token\033[0m")
}

func (m *mockCredentialStore) GetKeyValue(key string) (string, error) {
	if err, ok := m.errMap[key]; ok {
		return "", err
	}

	if v, ok := m.values[key]; ok {
		return v, nil
	}

	return "", security.ErrKeyNotFound
}

func (m *mockCredentialStore) SetKeyValue(key, value string) error {
	if err, ok := m.errMap[key+":set"]; ok {
		return err
	}

	if m.values == nil {
		m.values = map[string]string{}
	}

	m.values[key] = value

	return nil
}

func (m *mockCredentialStore) GetOrCreateKeyValue(key, value string) (string, error) {
	stored, err := m.GetKeyValue(key)
	if err == nil {
		return stored, nil
	}

	if !isMissingSecret(err) {
		return "", err
	}

	if err := m.SetKeyValue(key, value); err != nil {
		return "", err
	}

	return value, nil
}

func (m *mockCredentialStore) DeleteKeyValue(key string) error {
	if err, ok := m.errMap[key+":delete"]; ok {
		return err
	}

	m.deletedKeys = append(m.deletedKeys, key)
	delete(m.values, key)

	return nil
}

func TestMainFunction(_ *testing.T) { //nolint:paralleltest // cannot have simultaneous tests modifying env variables.
	os.Setenv("GIN_MODE", "debug")

	// Mock functions
	initializeConfigFunc = func() (*config.Config, error) {
		return &config.Config{
			HTTP: config.HTTP{Port: "8080"},
			App:  config.App{EncryptionKey: "test"},
			Log:  config.Log{Level: "info"},
			Auth: config.Auth{Disabled: true},
		}, nil
	}

	initializeAppFunc = func(_ *config.Config) error {
		return nil
	}

	runAppFunc = func(_ *config.Config, _ logger.Interface, _ *app.FirstRunSetup) {}

	// Mock certificate functions
	loadOrGenerateRootCertFunc = func(_ security.Storager, _ bool, _, _, _ string, _ bool) (*x509.Certificate, *rsa.PrivateKey, error) {
		return &x509.Certificate{}, &rsa.PrivateKey{}, nil
	}

	loadOrGenerateWebServerCertFunc = func(_ security.Storager, _ certificates.CertAndKeyType, _ bool, _, _, _ string, _ certificates.LeafOptions) (*x509.Certificate, *rsa.PrivateKey, error) {
		return &x509.Certificate{}, &rsa.PrivateKey{}, nil
	}

	// Call the main function
	main()
}

// stubCertLoaders replaces the certificate loaders for one test and restores them afterwards.
func stubCertLoaders(t *testing.T, root, leaf *x509.Certificate, rootErr, leafErr error, gotOpts *certificates.LeafOptions) {
	t.Helper()

	origRoot, origLeaf := loadOrGenerateRootCertFunc, loadOrGenerateWebServerCertFunc

	t.Cleanup(func() { loadOrGenerateRootCertFunc, loadOrGenerateWebServerCertFunc = origRoot, origLeaf })

	loadOrGenerateRootCertFunc = func(_ security.Storager, _ bool, _, _, _ string, _ bool) (*x509.Certificate, *rsa.PrivateKey, error) {
		return root, &rsa.PrivateKey{}, rootErr
	}

	loadOrGenerateWebServerCertFunc = func(_ security.Storager, _ certificates.CertAndKeyType, _ bool, _, _, _ string, opts certificates.LeafOptions) (*x509.Certificate, *rsa.PrivateKey, error) {
		if gotOpts != nil {
			*gotOpts = opts
		}

		return leaf, &rsa.PrivateKey{}, leafErr
	}
}

func rsaCert(t *testing.T, bits int) *x509.Certificate {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, bits)
	require.NoError(t, err)

	return &x509.Certificate{PublicKey: &key.PublicKey}
}

func TestSetupCIRACertificates_PassesKeySizeAndReissueSwitch(t *testing.T) { //nolint:paralleltest // swaps package-level loaders and the log output
	tests := []struct {
		name    string
		size    int
		reissue bool
	}{
		{"default reissue off", config.DefaultCIRACertKeySize, false},
		{"3072 reissue on", 3072, true},
		{"2048 reissue on", 2048, true},
	}

	for _, tc := range tests { //nolint:paralleltest // swaps package-level loaders and the log output
		t.Run(tc.name, func(t *testing.T) {
			var got certificates.LeafOptions

			stubCertLoaders(t, &x509.Certificate{}, &x509.Certificate{}, nil, nil, &got)

			cfg := &config.Config{App: config.App{CommonName: "console.local", CIRACertKeySize: config.CertKeySize(tc.size), CIRACertReissueEnabled: tc.reissue}}

			require.NoError(t, setupCIRACertificates(cfg, nil))
			assert.Equal(t, certificates.LeafOptions{KeySize: tc.size, ReissueEnabled: tc.reissue}, got)
		})
	}
}

func TestSetupCIRACertificates_LogsLeafAndRootKeySizes(t *testing.T) { //nolint:paralleltest // swaps package-level loaders and the log output
	stubCertLoaders(t, rsaCert(t, 2048), rsaCert(t, 2048), nil, nil, nil)

	var logs bytes.Buffer

	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	require.NoError(t, setupCIRACertificates(&config.Config{App: config.App{CIRACertKeySize: 4096}}, nil))
	assert.Contains(t, logs.String(), "CIRA certificate key sizes at startup: leaf=2048-bit, root=2048-bit")
}

func TestSetupCIRACertificates_LogsUnknownWhenTheSizeCannotBeRead(t *testing.T) { //nolint:paralleltest // swaps package-level loaders and the log output
	stubCertLoaders(t, &x509.Certificate{}, &x509.Certificate{}, nil, nil, nil)

	var logs bytes.Buffer

	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	require.NoError(t, setupCIRACertificates(&config.Config{}, nil))
	assert.Contains(t, logs.String(), "leaf=unknown, root=unknown")
}

func TestSetupCIRACertificates_StopsOnLoaderErrors(t *testing.T) { //nolint:paralleltest // swaps package-level loaders
	boom := errors.New("stored certificate unusable")

	t.Run("root", func(t *testing.T) { //nolint:paralleltest // swaps package-level loaders
		stubCertLoaders(t, nil, nil, boom, nil, nil)

		err := setupCIRACertificates(&config.Config{}, nil)
		require.ErrorIs(t, err, boom)
		assert.Contains(t, err.Error(), "root certificate")
	})

	t.Run("leaf", func(t *testing.T) { //nolint:paralleltest // swaps package-level loaders
		stubCertLoaders(t, &x509.Certificate{}, nil, nil, boom, nil)

		err := setupCIRACertificates(&config.Config{}, nil)
		require.ErrorIs(t, err, boom)
		assert.Contains(t, err.Error(), "web server certificate")
	})
}

func TestSetupCIRACertificates_SkippedWhenCIRAIsDisabled(t *testing.T) { //nolint:paralleltest // swaps package-level loaders
	called := false

	origRoot := loadOrGenerateRootCertFunc

	t.Cleanup(func() { loadOrGenerateRootCertFunc = origRoot })

	loadOrGenerateRootCertFunc = func(_ security.Storager, _ bool, _, _, _ string, _ bool) (*x509.Certificate, *rsa.PrivateKey, error) {
		called = true

		return nil, nil, nil
	}

	require.NoError(t, setupCIRACertificates(&config.Config{App: config.App{DisableCIRA: true}}, nil))
	assert.False(t, called)
}

// TestGenerateRandomPassword tests the password generation function.
func TestGenerateRandomPassword(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		length int
	}{
		{"length 8", 8},
		{"length 16", 16},
		{"length 32", 32},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			password, err := generateRandomPassword(tc.length)
			require.NoError(t, err)
			assert.Len(t, password, tc.length)
		})
	}
}

// TestGenerateRandomPassword_SatisfiesPolicy locks the generator to the checker:
// a per-class miss would otherwise surface as a rare flake rather than a failure.
func TestGenerateRandomPassword_SatisfiesPolicy(t *testing.T) {
	t.Parallel()

	for _, length := range []int{adminPasswordMinLength, adminPasswordLength, 64} {
		for range 100 {
			password, err := generateRandomPassword(length)
			require.NoError(t, err)
			assert.True(t, secrets.IsStrongAdminPassword(password), "generated %q fails the policy", password)
		}
	}
}

// TestGenerateRandomPassword_ShellSafe guards the accept-wide/generate-narrow split.
func TestGenerateRandomPassword_ShellSafe(t *testing.T) {
	t.Parallel()

	const unsafeChars = "$!#%^&<>|\"'`\\ "

	for range 100 {
		password, err := generateRandomPassword(adminPasswordLength)
		require.NoError(t, err)
		assert.NotContains(t, password, "$")
		assert.NotContains(t, password, "!")
		assert.False(t, strings.ContainsAny(password, unsafeChars), "generated %q contains an unsafe character", password)
	}
}

func TestGenerateRandomPassword_LengthTooShort(t *testing.T) {
	t.Parallel()

	_, err := generateRandomPassword(adminPasswordMinLength - 1)
	require.ErrorIs(t, err, ErrPasswordLengthTooShort)
}

// TestGenerateRandomPassword_Uniqueness ensures generated passwords are unique.
func TestGenerateRandomPassword_Uniqueness(t *testing.T) {
	t.Parallel()

	passwords := make(map[string]bool)

	for range 100 {
		password, err := generateRandomPassword(16)
		require.NoError(t, err)
		assert.False(t, passwords[password], "generated duplicate password")

		passwords[password] = true
	}
}

// TestCheckStoredEncryptionKey covers the non-fatal paths: a usable key is
// silent, a weak but correctly sized key warns and lets Console start.
func TestCheckStoredEncryptionKey(t *testing.T) { //nolint:paralleltest // rebinds the shared log output
	tests := []struct {
		name        string
		key         string
		wantWarning bool
	}{
		{"usable key", "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL", false},
		{"weak key", "aaaaaaaaaaaaaaaa", true},
	}

	for _, tc := range tests { //nolint:paralleltest // subtests rebind the shared log output
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer

			log.SetOutput(&out)

			defer log.SetOutput(os.Stderr)

			checkStoredEncryptionKey(tc.key, "local keyring")

			if tc.wantWarning {
				assert.Contains(t, out.String(), "weak")
			} else {
				assert.Empty(t, out.String())
			}
		})
	}
}

// TestHandleEncryptionKey_EnvKeySyncsToVault covers the one new behavior: a key
// supplied via env/config must still end up in Vault, not just in memory.
func TestHandleEncryptionKey_EnvKeySyncsToVault(t *testing.T) {
	t.Parallel()

	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	store := &mockCredentialStore{}
	cfg := &config.Config{App: config.App{EncryptionKey: key}}

	require.NoError(t, handleEncryptionKey(cfg, store))

	assert.Equal(t, key, cfg.EncryptionKey)
	assert.Equal(t, key, store.values["default-security-key"])
}

// TestHandleEncryptionKey_EnvKeyNoVaultConfigured covers the same branch with no
// secret store at all, confirming the sync attempt is a harmless no-op.
func TestHandleEncryptionKey_EnvKeyNoVaultConfigured(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{App: config.App{EncryptionKey: "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"}}

	require.NoError(t, handleEncryptionKey(cfg, nil))

	assert.Equal(t, "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL", cfg.EncryptionKey)
}

// TestHandleEncryptionKey_EnvKeyMatchesStored covers the no-write case: nothing is
// sent to Vault when the stored key already matches the configured one.
func TestHandleEncryptionKey_EnvKeyMatchesStored(t *testing.T) { //nolint:paralleltest // rebinds the shared log output
	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	var out bytes.Buffer

	log.SetOutput(&out)

	defer log.SetOutput(os.Stderr)

	store := &mockCredentialStore{
		values: map[string]string{"default-security-key": key},
		errMap: map[string]error{"default-security-key:set": errors.New("must not be called")},
	}
	cfg := &config.Config{App: config.App{EncryptionKey: key}}

	require.NoError(t, handleEncryptionKey(cfg, store))

	assert.Equal(t, key, store.values["default-security-key"])
	assert.NotContains(t, out.String(), "Failed to sync")
}

// TestHandleEncryptionKey_EnvKeyDiffersFromStored covers the mismatch case: the
// stored key is left alone and a warning is logged, since existing data is
// encrypted with the stored key, not the configured one.
func TestHandleEncryptionKey_EnvKeyDiffersFromStored(t *testing.T) { //nolint:paralleltest // rebinds the shared log output
	var out bytes.Buffer

	log.SetOutput(&out)

	defer log.SetOutput(os.Stderr)

	store := &mockCredentialStore{values: map[string]string{"default-security-key": "stored-key"}}
	cfg := &config.Config{App: config.App{EncryptionKey: "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"}}

	require.NoError(t, handleEncryptionKey(cfg, store))

	assert.Equal(t, "stored-key", store.values["default-security-key"], "stored key must not be overwritten")
	assert.Contains(t, out.String(), "differs from the configured one")
}

// TestHandleEncryptionKey_VaultWriteFailureWarnsAndContinues covers a Vault write
// failure (e.g. sealed Vault or no permission): startup must continue with a warning.
func TestHandleEncryptionKey_VaultWriteFailureWarnsAndContinues(t *testing.T) { //nolint:paralleltest // rebinds the shared log output
	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	var out bytes.Buffer

	log.SetOutput(&out)

	defer log.SetOutput(os.Stderr)

	store := &mockCredentialStore{errMap: map[string]error{"default-security-key:set": errors.New("sealed")}}
	cfg := &config.Config{App: config.App{EncryptionKey: key}}

	require.NoError(t, handleEncryptionKey(cfg, store))

	assert.Equal(t, key, cfg.EncryptionKey, "startup must continue with the configured key")
	assert.Contains(t, out.String(), "Failed to sync key to secret store")
}

func TestGetOrCreateRemoteKeyLogsSuccess(t *testing.T) { //nolint:paralleltest // rebinds the shared log output
	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	var out bytes.Buffer

	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)

	store := &mockCredentialStore{}
	stored, err := getOrCreateRemoteKey(store, key)
	require.NoError(t, err)
	assert.Equal(t, key, stored)
	assert.Contains(t, out.String(), "Encryption key retrieved or saved in secret store")
	assert.NotContains(t, out.String(), key)

	out.Reset()

	stored, err = getOrCreateRemoteKey(store, key)
	require.NoError(t, err)
	assert.Equal(t, key, stored)
	assert.Contains(t, out.String(), "Encryption key retrieved or saved in secret store")
	assert.NotContains(t, out.String(), key)

	out.Reset()

	store = &mockCredentialStore{errMap: map[string]error{"default-security-key:set": errors.New("sealed")}}
	_, err = getOrCreateRemoteKey(store, key)
	require.Error(t, err)
	assert.Empty(t, out.String())
}

func TestRemoteEncryptionKeyRead(t *testing.T) {
	t.Parallel()

	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	readErr := errors.New("secret store unavailable")
	tests := []struct {
		name      string
		store     *mockCredentialStore
		wantFound bool
		wantError error
	}{
		{name: "found", store: &mockCredentialStore{values: map[string]string{"default-security-key": key}}, wantFound: true},
		{name: "missing key", store: &mockCredentialStore{errMap: map[string]error{"default-security-key": vault.ErrKeyNotFound}}},
		{name: "missing secret", store: &mockCredentialStore{errMap: map[string]error{"default-security-key": vault.ErrSecretNotFound}}},
		{name: "missing generic key", store: &mockCredentialStore{}},
		{name: "unavailable", store: &mockCredentialStore{errMap: map[string]error{"default-security-key": readErr}}, wantError: readErr},
		{name: "malformed secret", store: &mockCredentialStore{errMap: map[string]error{"default-security-key": vault.ErrUnexpectedDataFormat}}, wantError: vault.ErrUnexpectedDataFormat},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := &config.Config{}

			found, err := tryRemoteStorage(cfg, tt.store)
			if tt.wantError != nil {
				require.ErrorIs(t, err, tt.wantError)
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, tt.wantFound, found)

			if tt.wantFound {
				assert.Equal(t, key, cfg.EncryptionKey)
			} else {
				assert.Empty(t, cfg.EncryptionKey)
			}
		})
	}
}

func TestHandleSecretsConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		address    string
		token      string
		wantError  error
		wantFailed bool
	}{
		{
			name:       "missing address",
			token:      "test-token",
			wantError:  ErrSecretStoreAddressNotConfigured,
			wantFailed: true,
		},
		{
			name:       "missing token",
			address:    "http://127.0.0.1:8200",
			wantError:  ErrSecretStoreTokenNotConfigured,
			wantFailed: true,
		},
		{
			name:       "invalid address",
			address:    "://invalid",
			token:      "test-token",
			wantFailed: true,
		},
		{
			name:    "valid configuration",
			address: "http://127.0.0.1:8200",
			token:   "test-token",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := &config.Config{Secrets: config.Secrets{Address: tt.address, Token: tt.token}}

			client, err := handleSecretsConfig(cfg)
			if tt.wantFailed {
				require.Error(t, err)
				require.Nil(t, client)

				if tt.wantError != nil {
					require.ErrorIs(t, err, tt.wantError)
				}

				return
			}

			require.NoError(t, err)
			require.NotNil(t, client)
			assert.Implements(t, (*encryptionKeyStore)(nil), client)
		})
	}
}

func TestEncryptionKeyStoreRequiresAtomicInitialization(t *testing.T) {
	t.Parallel()

	var plainStore security.Storager = struct{ security.Storager }{Storager: &mockCredentialStore{}}

	_, supportsAtomicInitialization := plainStore.(encryptionKeyStore)
	assert.False(t, supportsAtomicInitialization)
	assert.Implements(t, (*encryptionKeyStore)(nil), &vault.Client{})
}

func TestHandleEncryptionKey_RemoteReadFailure(t *testing.T) {
	t.Parallel()

	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	readErr := errors.New("read failed")
	tests := []struct {
		name          string
		local         *mockCredentialStore
		wantError     error
		wantGenerated bool
	}{
		{name: "uses local key", local: &mockCredentialStore{values: map[string]string{"default-security-key": key}}},
		{name: "missing local key", local: &mockCredentialStore{}, wantError: readErr, wantGenerated: true},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			store := &mockCredentialStore{errMap: map[string]error{"default-security-key": readErr}}
			cfg := &config.Config{}
			generated := false

			err := handleEncryptionKeyWithLocalStorage(cfg, store, tt.local, func() string {
				generated = true

				return "new-key"
			})
			if tt.wantError != nil {
				require.ErrorIs(t, err, tt.wantError)
				assert.ErrorContains(t, err, "save generated encryption key")
				assert.Empty(t, cfg.EncryptionKey)
			} else {
				require.NoError(t, err)
				assert.Equal(t, key, cfg.EncryptionKey)
			}

			assert.Equal(t, tt.wantGenerated, generated)
			assert.Empty(t, store.values)
		})
	}
}

func TestInitializeLocalEncryptionKeyUsesExistingRemoteKey(t *testing.T) {
	t.Parallel()

	const winner = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	store := &mockCredentialStore{values: map[string]string{"default-security-key": winner}}
	cfg := &config.Config{}

	err := initializeLocalEncryptionKey(cfg, store, &mockCredentialStore{}, func() string { return "other-candidate" })
	require.NoError(t, err)
	assert.Equal(t, winner, cfg.EncryptionKey)
}

func TestInitializeLocalEncryptionKeyRecoversFromLocalKeyring(t *testing.T) {
	t.Parallel()

	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	readErr := errors.New("secret store unavailable")
	writeErr := errors.New("must not overwrite the existing key")
	tests := []struct {
		name          string
		remote        *mockCredentialStore
		wantError     error
		wantRemoteKey string
	}{
		{name: "local only"},
		{name: "initialize missing remote key", remote: &mockCredentialStore{}, wantRemoteKey: key},
		{
			name: "keep matching remote key",
			remote: &mockCredentialStore{
				values: map[string]string{"default-security-key": key},
				errMap: map[string]error{"default-security-key:set": writeErr},
			},
			wantRemoteKey: key,
		},
		{
			name:   "remote read failure",
			remote: &mockCredentialStore{errMap: map[string]error{"default-security-key": readErr}},
		},
		{
			name:   "remote write failure",
			remote: &mockCredentialStore{errMap: map[string]error{"default-security-key:set": writeErr}},
		},
		{
			name: "reject conflicting remote key",
			remote: &mockCredentialStore{
				values: map[string]string{"default-security-key": "different-key"},
			},
			wantError:     ErrEncryptionKeyMismatch,
			wantRemoteKey: "different-key",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := &config.Config{}
			local := &mockCredentialStore{values: map[string]string{"default-security-key": key}}

			var remote encryptionKeyStore
			if tt.remote != nil {
				remote = tt.remote
			}

			err := initializeLocalEncryptionKey(cfg, remote, local, func() string { return "unused" })
			if tt.wantError != nil {
				require.ErrorIs(t, err, tt.wantError)
				assert.ErrorContains(t, err, "restarting may load the secret store key")
				assert.ErrorContains(t, err, "make existing device credentials unreadable")
				assert.ErrorContains(t, err, "set APP_ENCRYPTION_KEY to the original key")
				assert.NotContains(t, err.Error(), key)
				assert.NotContains(t, err.Error(), tt.wantRemoteKey)
			} else {
				require.NoError(t, err)
				assert.Equal(t, key, cfg.EncryptionKey)
			}

			assert.Equal(t, key, local.values["default-security-key"])

			if tt.remote != nil && tt.wantRemoteKey != "" {
				assert.Equal(t, tt.wantRemoteKey, tt.remote.values["default-security-key"])
			}
		})
	}
}

func TestHandleEncryptionKey_LocalKeyWhenRemoteWriteFails(t *testing.T) {
	t.Parallel()

	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	remote := &mockCredentialStore{errMap: map[string]error{"default-security-key:set": errors.New("permission denied")}}
	local := &mockCredentialStore{values: map[string]string{"default-security-key": key}}
	cfg := &config.Config{}

	err := handleEncryptionKeyWithLocalStorage(cfg, remote, local, func() string {
		t.Fatal("must not generate a key")

		return ""
	})
	require.NoError(t, err)
	assert.Equal(t, key, cfg.EncryptionKey)
	assert.Equal(t, key, local.values["default-security-key"])
	assert.Empty(t, remote.values)
}

func TestSaveEncryptionKeySource(t *testing.T) {
	t.Parallel()

	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	tests := []struct {
		name   string
		remote encryptionKeyStore
		source string
	}{
		{name: "local keyring", source: "local keyring"},
		{name: "secret store", remote: &mockCredentialStore{}, source: "secret store"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			local := &mockCredentialStore{}
			saved, source, err := saveEncryptionKey(key, tt.remote, local)
			require.NoError(t, err)
			assert.Equal(t, key, saved)
			assert.Equal(t, tt.source, source)

			var store security.Storager = local
			if tt.remote != nil {
				store = tt.remote
			}

			stored, err := store.GetKeyValue("default-security-key")
			require.NoError(t, err)
			assert.Equal(t, key, stored)
		})
	}
}

func TestInitializeLocalEncryptionKey(t *testing.T) {
	t.Parallel()

	const key = "Jf3Q2nXJ+GZzN1dbVQms0wbB4+i/5PjL"

	storageErr := errors.New("storage unavailable")
	tests := []struct {
		name      string
		remote    *mockCredentialStore
		local     *mockCredentialStore
		wantError error
	}{
		{name: "save to local keyring", local: &mockCredentialStore{}},
		{name: "save to secret store", remote: &mockCredentialStore{}, local: &mockCredentialStore{}},
		{name: "local keyring write fails", local: &mockCredentialStore{errMap: map[string]error{"default-security-key:set": storageErr}}, wantError: storageErr},
		{name: "secret store write fails", remote: &mockCredentialStore{errMap: map[string]error{"default-security-key:set": storageErr}}, local: &mockCredentialStore{}, wantError: storageErr},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := &config.Config{}

			var remote encryptionKeyStore
			if tt.remote != nil {
				remote = tt.remote
			}

			err := initializeLocalEncryptionKey(cfg, remote, tt.local, func() string { return key })
			if tt.wantError != nil {
				require.ErrorIs(t, err, tt.wantError)
				assert.Empty(t, cfg.EncryptionKey)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, key, cfg.EncryptionKey)

			if tt.remote != nil {
				assert.Equal(t, key, tt.remote.values["default-security-key"])
			} else {
				assert.Equal(t, key, tt.local.values["default-security-key"])
			}
		})
	}
}

// TestHandleAdminPassword_AlreadyConfigured tests when password is already set.
func TestHandleAdminPassword_AlreadyConfigured(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		Auth: config.Auth{
			AdminPassword: "already-set",
		},
	}

	handleAdminPassword(cfg)

	assert.Equal(t, "already-set", cfg.AdminPassword)
}

func TestWarnOnWeakAdminPassword(t *testing.T) { //nolint:paralleltest // rebinds the global log output.
	tests := []struct {
		name     string
		password string
		wantLog  string
	}{
		{
			name:     "weak password warns",
			password: "weak",
			wantLog:  "WARNING: the configured admin password is weak",
		},
		{
			name:     "long but not complex still warns",
			password: "alllowercaseletters",
			wantLog:  "WARNING: the configured admin password is weak",
		},
		{
			name:     "compliant password is silent",
			password: "P@ssw0rdd",
			wantLog:  "",
		},
	}

	for _, tc := range tests { //nolint:paralleltest // rebinds the global log output.
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer

			orig := log.Writer()

			log.SetOutput(&buf)
			t.Cleanup(func() { log.SetOutput(orig) })

			warnOnWeakAdminPassword(tc.password)

			if tc.wantLog == "" {
				assert.Empty(t, buf.String())

				return
			}

			assert.Contains(t, buf.String(), tc.wantLog)
		})
	}
}

func TestHandleAdminPassword_WeakConfiguredPasswordStillStarts(t *testing.T) { //nolint:paralleltest // rebinds the global log output.
	var buf bytes.Buffer

	orig := log.Writer()

	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })

	cfg := &config.Config{
		Auth: config.Auth{
			AdminPassword: "weak",
		},
	}

	handleAdminPassword(cfg)

	assert.Equal(t, "weak", cfg.AdminPassword)
	assert.Contains(t, buf.String(), "Console is starting anyway")
}

// TestHandleAdminPassword_AuthDisabled verifies no password is generated (and
// nothing is persisted to config.yml) when authentication is turned off.
func TestHandleAdminPassword_AuthDisabled(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		Auth: config.Auth{
			Disabled:      true,
			AdminPassword: "",
		},
	}

	handleAdminPassword(cfg)

	assert.Empty(t, cfg.AdminPassword)
}

func TestLoadKeyringAdminCredentialsUsesOnlyKeyring(t *testing.T) {
	t.Parallel()

	hash, err := secrets.GeneratePBKDF2Hash("keyring-password")
	require.NoError(t, err)

	cfg := &config.Config{Auth: config.Auth{
		AdminUsername: "config-user",
		AdminPassword: "config-password",
	}}
	store := &mockCredentialStore{values: map[string]string{
		keyringAdminUsername: "keyring-user",
		keyringAdminPassword: hash,
	}}

	manager, err := loadKeyringAdminCredentials(cfg, store)
	require.NoError(t, err)
	require.Nil(t, manager, "no setup when credentials exist")
	assert.Equal(t, "keyring-user", cfg.AdminUsername)
	assert.Equal(t, hash, cfg.AdminPassword)
}

func TestLoadKeyringAdminCredentialsUnavailableStoreHasRecoveryGuidance(t *testing.T) {
	t.Parallel()

	_, err := loadKeyringAdminCredentials(&config.Config{}, nil)
	require.ErrorIs(t, err, errKeystoreUnavailable)
	assert.Contains(t, err.Error(), "installed, unlocked, and accessible")
}

func TestLoadKeyringAdminCredentialsReadErrorHasRecoveryGuidance(t *testing.T) {
	t.Parallel()

	const lockedError = "keyring locked"

	hash, err := secrets.GeneratePBKDF2Hash("stored-password")
	require.NoError(t, err)

	initialValues := map[string]string{
		keyringAdminUsername: "keyring-user",
		keyringAdminPassword: hash,
	}

	tests := []struct {
		name        string
		key         string
		wantMessage string
	}{
		{
			name:        "username",
			key:         keyringAdminUsername,
			wantMessage: "reading administrator username from OS keyring",
		},
		{
			name:        "password hash",
			key:         keyringAdminPassword,
			wantMessage: "reading administrator password hash from OS keyring",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			store := &mockCredentialStore{
				values: map[string]string{
					keyringAdminUsername: initialValues[keyringAdminUsername],
					keyringAdminPassword: initialValues[keyringAdminPassword],
				},
				errMap: map[string]error{
					tt.key: errors.New(lockedError),
				},
			}

			cfg := &config.Config{Auth: config.Auth{
				AdminUsername: "config-user",
				AdminPassword: "config-password",
			}}
			_, err := loadKeyringAdminCredentials(cfg, store)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantMessage)
			assert.Contains(t, err.Error(), "available and unlocked")
			assert.ErrorContains(t, err, lockedError)
			assert.Equal(t, "config-user", cfg.AdminUsername)
			assert.Equal(t, "config-password", cfg.AdminPassword)
			assert.Equal(t, initialValues, store.values)
		})
	}
}

func TestLoadKeyringAdminCredentialsUnavailableServiceDoesNotBootstrap(t *testing.T) {
	t.Parallel()

	serviceErr := errors.New("secret service unavailable: D-Bus session is not available")
	hash, err := secrets.GeneratePBKDF2Hash("stored-password")
	require.NoError(t, err)

	initialValues := map[string]string{
		keyringAdminUsername: "stored-user",
		keyringAdminPassword: hash,
	}
	store := &mockCredentialStore{
		values: map[string]string{
			keyringAdminUsername: initialValues[keyringAdminUsername],
			keyringAdminPassword: initialValues[keyringAdminPassword],
		},
		errMap: map[string]error{
			keyringAdminUsername: serviceErr,
			keyringAdminPassword: serviceErr,
		},
	}
	cfg := &config.Config{Auth: config.Auth{
		AdminUsername: "config-user",
		AdminPassword: "config-password",
	}}

	_, err = loadKeyringAdminCredentials(cfg, store)
	require.ErrorIs(t, err, serviceErr)
	assert.Contains(t, err.Error(), "ensure the keyring is available and unlocked")
	assert.Equal(t, "config-user", cfg.AdminUsername)
	assert.Equal(t, "config-password", cfg.AdminPassword)
	assert.Equal(t, initialValues, store.values)
}

func TestLoadKeyringAdminCredentialsRejectsPartialState(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{Auth: config.Auth{
		AdminUsername: "config-user",
		AdminPassword: "config-password",
	}}
	store := &mockCredentialStore{values: map[string]string{
		keyringAdminUsername: "keyring-user",
	}}

	_, err := loadKeyringAdminCredentials(cfg, store)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "partial")
	assert.Equal(t, "config-user", cfg.AdminUsername)
	assert.Equal(t, "config-password", cfg.AdminPassword)
}

//nolint:paralleltest // mutates the global keyring factory
func TestHandleAdminCredentials_FirstRunCreatesSetupTokenWithoutPrompting(t *testing.T) {
	store := &mockCredentialStore{values: map[string]string{}}
	origFunc := newKeyringStorageFunc
	newKeyringStorageFunc = func() credentialStore { return store }

	t.Cleanup(func() { newKeyringStorageFunc = origFunc })

	cfg := &config.Config{Auth: config.Auth{SecretBackend: "keyring"}}
	manager := handleAdminCredentials(cfg)

	assert.Empty(t, store.values, "first-run startup must not write credentials")
	assert.Empty(t, cfg.AdminUsername)
	assert.Empty(t, cfg.AdminPassword)
	require.NotNil(t, manager)
	assert.NotEmpty(t, manager.SetupToken())
}

//nolint:paralleltest // mutates the global newKeyringStorageFunc
func TestHandleAdminCredentials_OAuthConfiguredSkipsBootstrap(t *testing.T) {
	cfg := &config.Config{
		Auth: config.Auth{
			ClientID: "oauth-client-id",
		},
	}

	var callCount int

	origFunc := newKeyringStorageFunc
	newKeyringStorageFunc = func() credentialStore {
		callCount++

		return nil
	}

	t.Cleanup(func() { newKeyringStorageFunc = origFunc })

	handleAdminCredentials(cfg)
	assert.Equal(t, 0, callCount, "keyring storage should not be accessed when OAuth2 is configured")
}

//nolint:paralleltest // mutates the global newKeyringStorageFunc
func TestHandleAdminCredentials_ConfigBackendDoesNotUseKeyring(t *testing.T) {
	cfg := &config.Config{Auth: config.Auth{
		SecretBackend: "config",
		AdminUsername: "config-user",
		AdminPassword: "config-password",
	}}

	var callCount int

	origFunc := newKeyringStorageFunc
	newKeyringStorageFunc = func() credentialStore {
		callCount++

		return nil
	}

	t.Cleanup(func() { newKeyringStorageFunc = origFunc })

	handleAdminCredentials(cfg)

	assert.Zero(t, callCount)
	assert.Equal(t, "config-user", cfg.AdminUsername)
	assert.Equal(t, "config-password", cfg.AdminPassword)
}

func TestPrepareSetupListener(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{}
	setup, err := prepareSetupListener(cfg, nil)
	require.NoError(t, err)
	require.Nil(t, setup, "no listener unless setup is pending")

	manager, err := authsetup.NewManager(&mockCredentialStore{values: map[string]string{}})
	require.NoError(t, err)

	setup, err = prepareSetupListener(cfg, manager)
	require.NoError(t, err)
	require.NotNil(t, setup)
	require.Same(t, manager, setup.Manager)

	t.Cleanup(func() { _ = setup.Listener.Close() })

	addr, ok := setup.Listener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	require.True(t, addr.IP.IsLoopback(), "setup listener must bind to loopback only")
	require.Equal(t, "https://localhost:"+strconv.Itoa(addr.Port), cfg.SetupAPIBase)
}
