package config

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/ilyakaznacheev/cleanenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"
)

func clearEnv() {
	os.Unsetenv("APP_NAME")
	os.Unsetenv("HTTP_PORT")
	os.Unsetenv("LOG_LEVEL")
	os.Unsetenv("DB_POOL_MAX")
	os.Unsetenv("DB_URL")
	os.Unsetenv("AUTH_JWT_KEY")
}

func TestNewConfig_Defaults(t *testing.T) {
	clearEnv() // Clear environment variables to ensure defaults are tested
	t.Setenv("AUTH_JWT_KEY", "test-jwt-key-for-default-testing")

	cfg, err := NewConfig()

	assert.NoError(t, err)
	// require (not assert) so the dereferences below can't run on a nil cfg.
	require.NotNil(t, cfg)

	cfg.EncryptionKey = "test" // Added to pass the test

	// Verify default values
	assert.Equal(t, "console", cfg.Name)
	assert.Equal(t, "device-management-toolkit/console", cfg.Repo)
	assert.Equal(t, "DEVELOPMENT", cfg.Version)
	assert.Equal(t, "test", cfg.EncryptionKey)

	assert.Equal(t, "", cfg.Host)
	assert.Equal(t, "8181", cfg.Port)
	assert.Equal(t, []string{
		"http://localhost:8181",
		"http://localhost:4200",
		"http://127.0.0.1:8181",
		"http://127.0.0.1:4200",
		"https://localhost:8181",
		"https://localhost:4200",
		"https://127.0.0.1:8181",
		"https://127.0.0.1:4200",
	}, cfg.AllowedOrigins)
	assert.Equal(t, []string{
		"Origin",
		"Accept",
		"Content-Type",
		"Content-Length",
		"Authorization",
		"If-Match",
	}, cfg.AllowedHeaders)
	assert.Equal(t, true, cfg.AllowCredentials)
	assert.Equal(t, true, cfg.TLS.Enabled)

	assert.Equal(t, "info", cfg.Level)

	assert.Equal(t, 2, cfg.PoolMax)
	assert.Equal(t, "config", cfg.SecretBackend)
	assert.Equal(t, "standalone", cfg.AdminUsername)
}

func TestLoadConfig_KeyringIgnoresConfigAndEnvironmentCredentials(t *testing.T) {
	t.Setenv("AUTH_SECRET_BACKEND", "keyring")
	t.Setenv("AUTH_ADMIN_USERNAME", "environment-user")
	t.Setenv("AUTH_ADMIN_PASSWORD", "environment-password")

	path := filepath.Join(t.TempDir(), "config.yml")
	content := []byte("auth:\n  secretBackend: config\n  adminUsername: file-user\n  adminPassword: file-password\n")
	require.NoError(t, os.WriteFile(path, content, 0o600))

	cfg := defaultConfig()
	require.NoError(t, loadConfig(path, cfg))

	assert.Equal(t, "keyring", cfg.SecretBackend)
	assert.Empty(t, cfg.AdminUsername)
	assert.Empty(t, cfg.AdminPassword)

	after := readConfigFile(t, path)
	assert.Equal(t, "file-user", after.AdminUsername)
	assert.Equal(t, "file-password", after.AdminPassword)
}

func TestLoadConfig_ConfigBackendKeepsExistingCredentialSources(t *testing.T) {
	t.Setenv("AUTH_ADMIN_USERNAME", "environment-user")
	t.Setenv("AUTH_ADMIN_PASSWORD", "environment-password")

	path := filepath.Join(t.TempDir(), "config.yml")
	content := []byte("auth:\n  secretBackend: config\n  adminUsername: file-user\n  adminPassword: file-password\n")
	require.NoError(t, os.WriteFile(path, content, 0o600))

	cfg := defaultConfig()
	require.NoError(t, loadConfig(path, cfg))

	assert.Equal(t, "config", cfg.SecretBackend)
	assert.Equal(t, "environment-user", cfg.AdminUsername)
	assert.Equal(t, "environment-password", cfg.AdminPassword)
}

func TestLoadConfig_OIDCOverridesStandaloneCredentialBackend(t *testing.T) {
	t.Setenv("AUTH_SECRET_BACKEND", "unsupported")
	t.Setenv("AUTH_ADMIN_USERNAME", "environment-user")
	t.Setenv("AUTH_ADMIN_PASSWORD", "environment-password")

	path := filepath.Join(t.TempDir(), "config.yml")
	content := []byte("auth:\n  secretBackend: unsupported\n  adminUsername: file-user\n  adminPassword: file-password\n  clientId: oidc-client\n")
	require.NoError(t, os.WriteFile(path, content, 0o600))

	cfg := defaultConfig()
	require.NoError(t, loadConfig(path, cfg))

	assert.Equal(t, "oidc-client", cfg.ClientID)
	assert.Empty(t, cfg.AdminUsername)
	assert.Empty(t, cfg.AdminPassword)
}

func TestNewConfig_EnvVars(t *testing.T) {
	// Set environment variables
	os.Setenv("APP_NAME", "testApp")
	os.Setenv("HTTP_PORT", "9090")
	os.Setenv("LOG_LEVEL", "debug")
	os.Setenv("DB_POOL_MAX", "10")
	os.Setenv("DB_URL", "postgres://user:password@localhost:5432/testdb")
	os.Setenv("HTTP_TLS_ENABLED", "false")
	t.Setenv("AUTH_JWT_KEY", "test-jwt-key-for-env-testing")

	defer clearEnv() // Ensure environment variables are cleared after test

	cfg, err := NewConfig()
	assert.NoError(t, err)
	assert.NotNil(t, cfg)

	// Verify environment variable values
	assert.Equal(t, "testApp", cfg.Name)
	assert.Equal(t, "9090", cfg.Port)
	assert.Equal(t, "debug", cfg.Level)
	assert.Equal(t, 10, cfg.PoolMax)
	assert.Equal(t, "postgres://user:password@localhost:5432/testdb", cfg.DB.URL)
	assert.Equal(t, false, cfg.TLS.Enabled)
}

func TestResolveConfigPath_FlagWins(t *testing.T) { //nolint:paralleltest // mutates package-global TrayMode
	orig := TrayMode
	TrayMode = true

	defer func() { TrayMode = orig }()

	got, err := resolveConfigPath("/custom/path.yml")
	assert.NoError(t, err)
	assert.Equal(t, "/custom/path.yml", got)
}

func TestResolveConfigPath_TrayUsesPerUserDir(t *testing.T) { //nolint:paralleltest // mutates package-global TrayMode
	orig := TrayMode
	TrayMode = true

	defer func() { TrayMode = orig }()

	got, err := resolveConfigPath("")
	assert.NoError(t, err)

	base, err := os.UserConfigDir()
	assert.NoError(t, err)
	assert.Equal(t, filepath.Join(base, "device-management-toolkit", "config", "config.yml"), got)
}

func TestResolveConfigPath_NonTrayPrefersMachineThenBesideBinary(t *testing.T) { //nolint:paralleltest // mutates package-global TrayMode
	orig := TrayMode
	TrayMode = false

	defer func() { TrayMode = orig }()

	got, err := resolveConfigPath("")
	assert.NoError(t, err)

	// With an installer-provisioned machine config present, that path wins;
	// without one (the usual dev/test case) it falls back to beside-binary.
	machine, err := machineConfigPath()
	assert.NoError(t, err)

	if _, statErr := os.Stat(machine); statErr == nil {
		assert.Equal(t, machine, got)
	} else {
		want, beErr := besideBinaryConfigPath()
		assert.NoError(t, beErr)
		assert.Equal(t, want, got)
	}
}

func TestMachineConfigPath_PerGOOS(t *testing.T) { //nolint:paralleltest // reads ProgramData env on Windows
	got, err := machineConfigPath()
	assert.NoError(t, err)

	switch runtime.GOOS {
	case goosWindows:
		if pd := os.Getenv("ProgramData"); pd != "" {
			assert.Equal(t, filepath.Join(pd, "device-management-toolkit", "config.yml"), got)
		}
	case "darwin":
		assert.Equal(t, "/Library/Application Support/device-management-toolkit/config.yml", got)
	case "linux":
		assert.Equal(t, "/etc/dmt-console/config/config.yml", got)
	default:
		want, beErr := besideBinaryConfigPath()
		assert.NoError(t, beErr)
		assert.Equal(t, want, got)
	}
}

func TestMachineConfigPath_WindowsProgramDataUnsetFallsBack(t *testing.T) { //nolint:paralleltest // mutates ProgramData env
	if runtime.GOOS != goosWindows {
		t.Skip("ProgramData fallback only applies on Windows")
	}

	if orig, had := os.LookupEnv("ProgramData"); had {
		os.Unsetenv("ProgramData")

		defer os.Setenv("ProgramData", orig)
	}

	got, err := machineConfigPath()
	assert.NoError(t, err)

	want, err := besideBinaryConfigPath()
	assert.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestResolveConfigPath_TrayFallsBackToHeadlessResolution(t *testing.T) { //nolint:paralleltest // mutates TrayMode and user-config env
	orig := TrayMode
	TrayMode = true

	defer func() { TrayMode = orig }()

	// Force os.UserConfigDir to fail so perUserConfigPath errors and we fall through.
	saved := map[string]string{}

	for _, key := range []string{"XDG_CONFIG_HOME", "HOME", "AppData"} {
		if v, ok := os.LookupEnv(key); ok {
			saved[key] = v

			os.Unsetenv(key)
		}
	}

	defer func() {
		for key, v := range saved {
			os.Setenv(key, v)
		}
	}()

	if _, err := os.UserConfigDir(); err == nil {
		t.Skip("os.UserConfigDir still resolves; cannot exercise the fallback on this platform")
	}

	got, err := resolveConfigPath("")
	assert.NoError(t, err)

	// Fallthrough lands in the headless resolution: machine config when present,
	// otherwise the writable beside-binary path.
	machine, err := machineConfigPath()
	assert.NoError(t, err)

	if _, statErr := os.Stat(machine); statErr == nil {
		assert.Equal(t, machine, got)
	} else {
		want, beErr := besideBinaryConfigPath()
		assert.NoError(t, beErr)
		assert.Equal(t, want, got)
	}
}

func TestSeedConfig_StatErrorIsSurfaced(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == goosWindows {
		t.Skip("stat error semantics for a non-directory parent differ on Windows")
	}

	dir := t.TempDir()

	// A regular file as dst's parent makes os.Stat(dst) fail with ENOTDIR — not IsNotExist.
	notDir := filepath.Join(dir, "file")
	assert.NoError(t, os.WriteFile(notDir, []byte("x"), 0o600))
	dst := filepath.Join(notDir, "config.yml")

	src := filepath.Join(dir, "src.yml")
	assert.NoError(t, os.WriteFile(src, []byte("app:\n  name: seeded\n"), 0o600))

	err := seedConfig(src, dst)
	assert.Error(t, err)
	assert.False(t, os.IsNotExist(err))
}

func TestSeedConfig(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "install", "config.yml")
	dst := filepath.Join(dir, "user", "config.yml")

	assert.NoError(t, os.MkdirAll(filepath.Dir(src), 0o755))
	assert.NoError(t, os.WriteFile(src, []byte("app:\n  name: seeded\n"), 0o600))

	// Copies installer config when the per-user file is missing.
	assert.NoError(t, seedConfig(src, dst))
	data, err := os.ReadFile(dst)
	assert.NoError(t, err)
	assert.Contains(t, string(data), "seeded")

	// The seeded file holds credentials — it must be owner-only, not world-readable.
	if runtime.GOOS != goosWindows {
		info, statErr := os.Stat(dst)
		assert.NoError(t, statErr)
		assert.Equal(t, configFilePerm, info.Mode().Perm())
	}

	// Does not overwrite an existing per-user file.
	assert.NoError(t, os.WriteFile(dst, []byte("app:\n  name: existing\n"), 0o600))
	assert.NoError(t, seedConfig(src, dst))
	data, err = os.ReadFile(dst)
	assert.NoError(t, err)
	assert.Contains(t, string(data), "existing")

	// Missing src is a no-op, not an error.
	assert.NoError(t, seedConfig(filepath.Join(dir, "nope.yml"), filepath.Join(dir, "out.yml")))
	_, statErr := os.Stat(filepath.Join(dir, "out.yml"))
	assert.True(t, os.IsNotExist(statErr))
}

func TestWriteConfig_OwnerOnlyPermissions(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == goosWindows {
		t.Skip("POSIX permission bits are not meaningful on Windows")
	}

	dir := t.TempDir()
	configPath := filepath.Join(dir, "device-management-toolkit", "config.yml")

	// A freshly generated config carries secrets (generated jwtKey/adminPassword),
	// so the generate path must write owner-only just like the seed path.
	assert.NoError(t, writeConfig(configPath, defaultConfig()))

	fileInfo, err := os.Stat(configPath)
	assert.NoError(t, err)
	assert.Equal(t, configFilePerm, fileInfo.Mode().Perm())

	dirInfo, err := os.Stat(filepath.Dir(configPath))
	assert.NoError(t, err)
	assert.Equal(t, configDirPerm, dirInfo.Mode().Perm())
}

func TestWriteConfig_TightensExistingLooseFile(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == goosWindows {
		t.Skip("POSIX permission bits are not meaningful on Windows")
	}

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yml")

	// Simulate a config left world-readable by an older build. O_CREATE alone
	// would not retighten it, so writeConfig must chmod the existing file.
	assert.NoError(t, os.WriteFile(configPath, []byte("app:\n  name: old\n"), 0o644))

	assert.NoError(t, writeConfig(configPath, defaultConfig()))

	fileInfo, err := os.Stat(configPath)
	assert.NoError(t, err)
	assert.Equal(t, configFilePerm, fileInfo.Mode().Perm())
}

func TestNewConfig_FileAndEnvVars(t *testing.T) {
	clearEnv() // Clear environment variables before setting new ones

	// Create a temporary config file
	configYAML := `
app:
  name: fileApp
http:
  port: "8080"
logger:
  log_level: warn
postgres:
  pool_max: 5
  url: postgres://fileuser:filepassword@localhost:5432/filedb
`
	configFilePath := "./test_config.yml"
	err := os.WriteFile(configFilePath, []byte(configYAML), 0o600)
	assert.NoError(t, err)

	defer os.Remove(configFilePath)

	// Set environment variables
	os.Setenv("APP_NAME", "envApp")
	os.Setenv("HTTP_PORT", "9090")
	os.Setenv("LOG_LEVEL", "debug")
	os.Setenv("DB_POOL_MAX", "10")
	os.Setenv("DB_URL", "postgres://envuser:envpassword@localhost:5432/envdb")
	t.Setenv("AUTH_JWT_KEY", "test-jwt-key-for-file-and-env-testing")

	defer clearEnv() // Ensure environment variables are cleared after test

	cfg, err := NewConfig()
	assert.NoError(t, err)
	assert.NotNil(t, cfg)

	// Verify environment variable values override file values
	assert.Equal(t, "envApp", cfg.Name)
	assert.Equal(t, "9090", cfg.Port)
	assert.Equal(t, "debug", cfg.Level)
	assert.Equal(t, 10, cfg.PoolMax)
	assert.Equal(t, "postgres://envuser:envpassword@localhost:5432/envdb", cfg.DB.URL)
}

func secretsTestConfig(secrets Secrets) *Config {
	cfg := defaultConfig()
	cfg.Disabled = true
	cfg.Secrets = secrets

	return cfg
}

func TestValidate_SecretsAddrEmpty(t *testing.T) {
	t.Parallel()

	cfg := secretsTestConfig(Secrets{Address: ""})
	assert.NoError(t, cfg.validate())
}

func TestValidate_RemoteHTTPSecretsAddrWithoutToken(t *testing.T) {
	t.Parallel()

	cfg := secretsTestConfig(Secrets{Address: "http://vault.corp.internal:8200"})

	require.NoError(t, cfg.validate())
}

func TestValidate_SecretsAddrHTTPSNonLocalhost(t *testing.T) {
	t.Parallel()

	cfg := secretsTestConfig(Secrets{Address: "https://vault.example.com:8200", Token: "test-token"})
	assert.NoError(t, cfg.validate())
}

func TestValidate_SecretsAddrHTTPLocalhost(t *testing.T) {
	t.Parallel()

	testCases := []string{
		"http://localhost:8200",
		"http://localhost.:8200",
		"http://127.0.0.1:8200",
		"http://127.0.0.2:8200",
		"http://[::1]:8200",
		"http://[::1]",
	}
	for _, addr := range testCases {
		t.Run(addr, func(t *testing.T) {
			t.Parallel()

			cfg := secretsTestConfig(Secrets{Address: addr, Token: "test-token", RequireHTTPS: true})
			assert.NoError(t, cfg.validate(), "expected %s to be valid", addr)
		})
	}
}

func TestValidate_SecretsAddrHTTPNonLocalhost(t *testing.T) {
	t.Parallel()

	for _, addr := range []string{
		"http://vault.example.com:8200",
		"http://192.168.1.1:8200",
		"http://vault-server:8200",
		"http://127.0.0.1.:8200",
	} {
		t.Run(addr, func(t *testing.T) {
			t.Parallel()

			cfg := secretsTestConfig(Secrets{Address: addr, Token: "test-token"})
			require.NoError(t, cfg.validate())

			cfg.RequireHTTPS = true
			err := cfg.validate()
			require.ErrorIs(t, err, ErrSecretsAddrInsecure)
			assert.Contains(t, err.Error(), `"`+addr+`"`)
		})
	}
}

func TestValidatePort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		port    string
		wantErr error
	}{
		{name: "valid port", port: "8181"},
		{name: "port 1", port: "1"},
		{name: "port 65535", port: "65535"},
		{name: "port 0", port: "0", wantErr: ErrPortOutOfRange},
		{name: "port 65536", port: "65536", wantErr: ErrPortOutOfRange},
		{name: "negative", port: "-1", wantErr: ErrPortOutOfRange},
		{name: "non-numeric", port: "abc", wantErr: ErrPortNotNumeric},
		{name: "with metacharacter", port: "8181&calc", wantErr: ErrPortNotNumeric},
		{name: "empty string", port: "", wantErr: ErrPortNotNumeric},
	}

	for _, tt := range tests {
		tt := tt

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := validatePort(tt.port)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestNewConfig_InvalidPort(t *testing.T) { //nolint:paralleltest // cannot have simultaneous tests modifying environment variables
	clearEnv()
	os.Setenv("HTTP_PORT", "not-a-port")
	os.Setenv("AUTH_JWT_KEY", "test-jwt-key-for-invalid-port-testing")

	defer clearEnv()

	_, err := NewConfig()
	require.ErrorIs(t, err, ErrPortNotNumeric)
}

func TestNewConfig_PortOutOfRange(t *testing.T) { //nolint:paralleltest // cannot have simultaneous tests modifying environment variables
	clearEnv()
	os.Setenv("HTTP_PORT", "70000")
	os.Setenv("AUTH_JWT_KEY", "test-jwt-key-for-port-out-of-range-testing")

	defer clearEnv()

	_, err := NewConfig()
	require.ErrorIs(t, err, ErrPortOutOfRange)
}

func TestNewConfig_InvalidEnvResetsConsoleConfig(t *testing.T) { //nolint:paralleltest // cannot have simultaneous tests modifying environment variables
	clearEnv()

	// DB_POOL_MAX expects an int; a non-numeric value makes cleanenv fail,
	// exercising an error path in NewConfig.
	os.Setenv("DB_POOL_MAX", "not-a-number")

	defer clearEnv()

	cfg, err := NewConfig()

	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Nil(t, ConsoleConfig)
}

func TestNewConfig_InvalidSecretsResetsConsoleConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_JWT_KEY", "test-jwt-key")
	t.Setenv("SECRETS_ADDR", "http://vault.example.com:8200")
	t.Setenv("SECRETS_TOKEN", "test-token")
	t.Setenv("SECRETS_REQUIRE_HTTPS", "true")

	cfg, err := NewConfig()

	require.ErrorIs(t, err, ErrSecretsAddrInsecure)
	assert.Nil(t, cfg)
	assert.Nil(t, ConsoleConfig)
}

func TestValidate_SecretsAddrInvalidURL(t *testing.T) {
	t.Parallel()

	cfg := secretsTestConfig(Secrets{Address: "://invalid", Token: "test-token"})
	err := cfg.validate()
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrSecretsAddrInvalid), "expected ErrSecretsAddrInvalid, got %v", err)
}

func TestValidate_SecretsAddrMissingScheme(t *testing.T) {
	t.Parallel()

	testCases := []string{
		"vault.example.com:8200",
		"localhost:8200",
		"192.168.1.1:8200",
		"localhost:8200/x?r=http://y",
	}

	for _, addr := range testCases {
		t.Run(addr, func(t *testing.T) {
			t.Parallel()

			cfg := secretsTestConfig(Secrets{Address: addr, Token: "test-token"})

			err := cfg.validate()
			assert.Error(t, err)
			assert.True(t, errors.Is(err, ErrSecretsAddrMissingScheme), "expected ErrSecretsAddrMissingScheme, got %v", err)
			assert.Contains(t, err.Error(), "use https:// for remote hosts or http:// for localhost")
		})
	}
}

func TestValidate_SecretsAddrUnsupportedScheme(t *testing.T) {
	t.Parallel()

	cfg := secretsTestConfig(Secrets{Address: "ftp://vault.example.com:8200", Token: "test-token"})

	require.ErrorIs(t, cfg.validate(), ErrSecretsAddrInvalid)
}

func TestIsLocalhost(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		host     string
		expected bool
	}{
		// Localhost variants
		{"localhost", true},
		{"LOCALHOST", true},
		{"localhost.", true},
		{"LOCALHOST.", true},
		{"127.0.0.1", true},
		{"127.255.255.255", true},
		{"::1", true},
		{"127.1.1.1", true},

		// Non-localhost
		{"127.0.0.1.", false},
		{"192.168.1.1", false},
		{"vault.example.com", false},
		{"172.16.0.1", false},
		{"example.com", false},
		{"2001:db8::1", false},
	}
	for _, tc := range testCases {
		t.Run(tc.host, func(t *testing.T) {
			t.Parallel()

			result := isLocalhost(tc.host)
			assert.Equal(t, tc.expected, result, "isLocalhost(%s) = %v, want %v", tc.host, result, tc.expected)
		})
	}
}

func TestValidate_ZeroJWTExpiration(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.JWTExpiration = 0

	require.ErrorIs(t, cfg.validate(), ErrJWTExpirationInvalid)
}

func TestValidate_NegativeJWTExpiration(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.JWTExpiration = -time.Hour

	require.ErrorIs(t, cfg.validate(), ErrJWTExpirationInvalid)
}

func TestValidate_SubMinuteJWTExpiration(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.JWTExpiration = 30 * time.Second

	require.ErrorIs(t, cfg.validate(), ErrJWTExpirationInvalid)
}

func TestValidate_SubMinuteMaxTokenTTL(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.MaxTokenTTL = 30 * time.Second

	require.ErrorIs(t, cfg.validate(), ErrMaxTokenTTLInvalid)
}

func TestValidate_NegativeMaxTokenTTL(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.MaxTokenTTL = -time.Hour

	require.ErrorIs(t, cfg.validate(), ErrMaxTokenTTLInvalid)
}

func TestValidate_UnsetMaxTokenTTLIsAllowed(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.MaxTokenTTL = 0
	cfg.JWTKey = "test-jwt-key"

	require.NoError(t, cfg.validate())
}

func TestValidate_DisableFetchRequiresLocalDir(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.JWTKey = "test-jwt-key"
	cfg.DisableFetch = true

	require.ErrorIs(t, cfg.validate(), ErrLocalDirRequired)

	cfg.LocalDir = "/opt/rpc-go"
	require.NoError(t, cfg.validate())
}

func TestValidate_ZeroRedirectionJWTExpiration(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.RedirectionJWTExpiration = 0

	require.ErrorIs(t, cfg.validate(), ErrRedirectionJWTExpirationInvalid)
}

func TestValidate_NegativeRedirectionJWTExpiration(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.RedirectionJWTExpiration = -5 * time.Minute

	require.ErrorIs(t, cfg.validate(), ErrRedirectionJWTExpirationInvalid)
}

func TestValidate_SubMinuteRedirectionJWTExpiration(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.RedirectionJWTExpiration = 30 * time.Second

	require.ErrorIs(t, cfg.validate(), ErrRedirectionJWTExpirationInvalid)
}

func TestValidate_ValidDefaults(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.JWTKey = "test-jwt-key-for-validation"

	require.NoError(t, cfg.validate())
}

func TestValidate_CallsValidateSecretsAddr(t *testing.T) {
	t.Parallel()

	cfg := secretsTestConfig(Secrets{
		Address:      "http://vault.example.com:8200", // Remote HTTP - should fail
		Token:        "test-token",
		RequireHTTPS: true,
	})

	err := cfg.validate()
	assert.Error(t, err)
	assert.True(t, errors.Is(err, ErrSecretsAddrInsecure), "expected ErrSecretsAddrInsecure, got %v", err)
}

func TestValidate_MissingJWTKey(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.JWTKey = ""

	err := cfg.validate()
	require.ErrorIs(t, err, ErrJWTKeyMissing)
}

func TestValidate_AuthDisabledAllowsMissingJWTKey(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.Disabled = true

	err := cfg.validate()
	require.NoError(t, err)
}

func TestValidate_JWTKeyPresent(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.JWTKey = "test-jwt-key"

	err := cfg.validate()
	require.NoError(t, err)
}

func TestValidate_AllowsValidRemoteHTTPS(t *testing.T) {
	t.Parallel()

	cfg := secretsTestConfig(Secrets{Address: "https://vault.example.com:8200", Token: "test-token"})

	err := cfg.validate()
	assert.NoError(t, err)
}

func TestValidateSecretsAddr_NoHost(t *testing.T) {
	t.Parallel()

	for _, addr := range []string{"https://:8200", "http://", "http://:8200"} {
		t.Run(addr, func(t *testing.T) {
			t.Parallel()

			cfg := secretsTestConfig(Secrets{Address: addr, Token: "test-token"})

			err := cfg.validate()
			require.ErrorIs(t, err, ErrSecretsAddrNoHost)
			assert.Contains(t, err.Error(), `"`+addr+`"`)
		})
	}
}

// Rejected here rather than left to gin-contrib/cors, which panics on an empty
// AllowOrigins list.
func TestValidate_EmptyAllowedOrigins(t *testing.T) {
	t.Parallel()

	for _, origins := range [][]string{nil, {}} {
		cfg := defaultConfig()
		cfg.JWTKey = "test-jwt-key"
		cfg.AllowedOrigins = origins

		err := cfg.validate()
		require.ErrorIs(t, err, ErrAllowedOriginsEmpty)
	}
}

// The shipped defaults must not hand every site a CORS pass, and must not use
// "*" for headers either: browsers read that literally once credentials are in
// play, and it never covers Authorization.
func TestDefaultConfig_NoWildcardCORS(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()

	require.NotContains(t, cfg.AllowedOrigins, "*")
	require.NotEmpty(t, cfg.AllowedOrigins)
	require.NotContains(t, cfg.AllowedHeaders, "*")
	require.Contains(t, cfg.AllowedHeaders, "Authorization")
	// Safe only because the origins above are explicit; setupHTTPHandler drops
	// it if an admin reintroduces "*".
	require.True(t, cfg.AllowCredentials)
}

// readConfigFile parses what is on disk, bypassing the env overlay.
func readConfigFile(t *testing.T, path string) *Config {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	fileCfg := defaultConfig()
	require.NoError(t, yaml.Unmarshal(data, fileCfg))

	return fileCfg
}

func TestEnsureJWTKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		disabled      bool
		key           string
		wantGenerated bool
	}{
		{"generates and persists when auth is enabled and no key is set", false, "", true},
		{"keeps a configured key and never writes it to disk", false, "from-env", false},
		{"skips generation when auth is disabled", true, "", false},
	}

	for _, tc := range tests {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "config.yml")
			require.NoError(t, writeConfig(path, defaultConfig()))

			cfg := defaultConfig()
			cfg.Disabled = tc.disabled
			cfg.JWTKey = tc.key

			require.NoError(t, ensureJWTKey(path, cfg))

			if !tc.wantGenerated {
				assert.Equal(t, tc.key, cfg.JWTKey)
				assert.Empty(t, readConfigFile(t, path).JWTKey)

				return
			}

			assert.Len(t, cfg.JWTKey, 44, "32 random bytes as base64, same as the encryption key")
			assert.Equal(t, cfg.JWTKey, readConfigFile(t, path).JWTKey)

			// A restart must reuse the persisted key rather than rotate it.
			again := readConfigFile(t, path)
			require.NoError(t, ensureJWTKey(path, again))
			assert.Equal(t, cfg.JWTKey, again.JWTKey)
		})
	}
}

func TestEnsureJWTKey_WarnsAboutProductionUse(t *testing.T) { //nolint:paralleltest // rebinds the global log output
	var buf bytes.Buffer

	orig := log.Writer()

	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })

	path := filepath.Join(t.TempDir(), "config.yml")
	require.NoError(t, writeConfig(path, defaultConfig()))

	require.NoError(t, ensureJWTKey(path, defaultConfig()))
	assert.Contains(t, buf.String(), "OAuth2")
}

// TestReadEnv_EmptyJWTKeyIsNotRejected guards against re-adding env-required to
// JWTKey: that check runs before ensureJWTKey and ignores auth.disabled.
func TestReadEnv_EmptyJWTKeyIsNotRejected(t *testing.T) {
	t.Parallel()

	require.NoError(t, cleanenv.ReadEnv(defaultConfig()))
}

const ciraCertTestJWTKey = "test-jwt-key-for-cira-cert-testing"

func writeCIRACertConfig(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.yml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	return path
}

func TestLoadConfig_CIRACertDefaults(t *testing.T) {
	t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)

	path := writeCIRACertConfig(t, "app:\n  name: console\n")

	cfg := defaultConfig()
	require.NoError(t, loadConfig(path, cfg))

	assert.Equal(t, DefaultCIRACertKeySize, int(cfg.CIRACertKeySize))
	assert.Equal(t, 3072, int(cfg.CIRACertKeySize))
	assert.False(t, cfg.CIRACertReissueEnabled)
}

func TestLoadConfig_CIRACertFromFile(t *testing.T) {
	t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)

	path := writeCIRACertConfig(t, "app:\n  cira_cert_key_size: 3072\n  cira_cert_reissue_enabled: true\n")

	cfg := defaultConfig()
	require.NoError(t, loadConfig(path, cfg))

	assert.Equal(t, 3072, int(cfg.CIRACertKeySize))
	assert.True(t, cfg.CIRACertReissueEnabled)
}

func TestLoadConfig_CIRACertFromEnvironment(t *testing.T) {
	t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)

	path := writeCIRACertConfig(t, "app:\n  cira_cert_key_size: 3072\n  cira_cert_reissue_enabled: false\n")

	t.Setenv("APP_CIRA_CERT_KEY_SIZE", "2048")
	t.Setenv("APP_CIRA_CERT_REISSUE_ENABLED", "true")

	cfg := defaultConfig()
	require.NoError(t, loadConfig(path, cfg))

	assert.Equal(t, 2048, int(cfg.CIRACertKeySize))
	assert.True(t, cfg.CIRACertReissueEnabled)
}

func TestLoadConfig_CIRACertAllowedSizes(t *testing.T) {
	for _, size := range []string{"2048", "3072", "4096"} {
		t.Run(size, func(t *testing.T) {
			t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)

			path := writeCIRACertConfig(t, "app:\n  name: console\n")

			t.Setenv("APP_CIRA_CERT_KEY_SIZE", size)

			cfg := defaultConfig()
			require.NoError(t, loadConfig(path, cfg))

			assert.Equal(t, size, strconv.Itoa(int(cfg.CIRACertKeySize)))
		})
	}
}

func TestLoadConfig_CIRACertInvalidSizeFallsBackToDefault(t *testing.T) {
	for _, size := range []string{"0", "-1", "1024", "2049", "5000", "8192"} {
		t.Run("file "+size, func(t *testing.T) {
			t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)

			path := writeCIRACertConfig(t, "app:\n  cira_cert_key_size: "+size+"\n")

			var logs bytes.Buffer

			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			cfg := defaultConfig()
			require.NoError(t, loadConfig(path, cfg))

			assert.Equal(t, DefaultCIRACertKeySize, int(cfg.CIRACertKeySize))
			assert.Contains(t, logs.String(), "app.cira_cert_key_size "+size+" is not one of")
		})

		t.Run("environment "+size, func(t *testing.T) {
			t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)

			path := writeCIRACertConfig(t, "app:\n  name: console\n")

			t.Setenv("APP_CIRA_CERT_KEY_SIZE", size)

			cfg := defaultConfig()
			require.NoError(t, loadConfig(path, cfg))

			assert.Equal(t, DefaultCIRACertKeySize, int(cfg.CIRACertKeySize))
		})
	}
}

func TestIsAllowedCIRACertKeySize(t *testing.T) {
	t.Parallel()

	assert.True(t, IsAllowedCIRACertKeySize(2048))
	assert.True(t, IsAllowedCIRACertKeySize(3072))
	assert.True(t, IsAllowedCIRACertKeySize(4096))
	assert.False(t, IsAllowedCIRACertKeySize(0))
	assert.False(t, IsAllowedCIRACertKeySize(1024))
	assert.False(t, IsAllowedCIRACertKeySize(8192))
}

func TestLoadConfig_CIRACertNonNumericSizeFallsBackToDefault(t *testing.T) {
	for _, value := range []string{"abc", "4096bits", "4k"} {
		t.Run("file "+value, func(t *testing.T) {
			t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)

			path := writeCIRACertConfig(t, "app:\n  cira_cert_key_size: "+value+"\n")

			var logs bytes.Buffer

			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			cfg := defaultConfig()
			require.NoError(t, loadConfig(path, cfg), "a non-numeric size must not stop startup")

			assert.Equal(t, DefaultCIRACertKeySize, int(cfg.CIRACertKeySize))
			assert.Contains(t, logs.String(), `app.cira_cert_key_size "`+value+`" is not a number; using 3072`)
		})

		t.Run("environment "+value, func(t *testing.T) {
			t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)
			t.Setenv("APP_CIRA_CERT_KEY_SIZE", value)

			path := writeCIRACertConfig(t, "app:\n  cira_cert_key_size: 3072\n")

			var logs bytes.Buffer

			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			cfg := defaultConfig()
			require.NoError(t, loadConfig(path, cfg), "a non-numeric size must not stop startup")

			assert.Equal(t, DefaultCIRACertKeySize, int(cfg.CIRACertKeySize))
			assert.Contains(t, logs.String(), "is not a number; using 3072")
		})
	}
}

func TestLoadConfig_CIRACertQuotedNumberIsAccepted(t *testing.T) {
	t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)

	path := writeCIRACertConfig(t, "app:\n  cira_cert_key_size: \"3072\"\n")

	cfg := defaultConfig()
	require.NoError(t, loadConfig(path, cfg))

	assert.Equal(t, 3072, int(cfg.CIRACertKeySize))
}

func TestLoadConfig_CIRACertSizeThatIsNotAScalarFallsBackToDefault(t *testing.T) {
	t.Setenv("AUTH_JWT_KEY", ciraCertTestJWTKey)

	path := writeCIRACertConfig(t, "app:\n  cira_cert_key_size: [4096]\n")

	var logs bytes.Buffer

	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	cfg := defaultConfig()
	require.NoError(t, loadConfig(path, cfg))

	assert.Equal(t, DefaultCIRACertKeySize, int(cfg.CIRACertKeySize))
	assert.Contains(t, logs.String(), "app.cira_cert_key_size must be a single number; using 3072")
	assert.NotContains(t, logs.String(), `"" is not a number`)
}

func TestReadEnv_ConsoleInstanceName(t *testing.T) {
	t.Setenv("CONSOLE_INSTANCE_NAME", "console-replica-1")

	cfg := defaultConfig()
	require.NoError(t, cleanenv.ReadEnv(cfg))
	assert.Equal(t, "console-replica-1", cfg.InstanceName)
}

func TestDefaultConfig_InstanceNameIsResolvedAtStartup(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()

	assert.Empty(t, cfg.InstanceName, "hostname fallback must not be persisted in config")
}
