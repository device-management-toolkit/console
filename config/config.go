package config

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ilyakaznacheev/cleanenv"
	"gopkg.in/yaml.v2"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"
)

var ConsoleConfig *Config

// TrayMode indicates whether to run with system tray UI.
var TrayMode bool

// Validation errors for configuration.
var (
	ErrSecretsAddrInsecure             = errors.New("SECRETS_ADDR must use HTTPS for non-localhost addresses")
	ErrSecretsAddrInvalid              = errors.New("invalid SECRETS_ADDR")
	ErrSecretsAddrMissingScheme        = errors.New("SECRETS_ADDR missing scheme (use https:// for remote hosts or http:// for localhost)")
	ErrSecretsAddrNoHost               = errors.New("SECRETS_ADDR contains no host")
	ErrJWTExpirationInvalid            = errors.New("config: auth.jwtExpiration must be at least 1 minute (e.g. 24h) — very short expirations render tokens unusable")
	ErrRedirectionJWTExpirationInvalid = errors.New("config: auth.redirectionJWTExpiration must be at least 1 minute (e.g. 5m) — very short expirations render redirection tokens unusable")
	ErrAllowedOriginsEmpty             = errors.New("config: http.allowed_origins must list at least one origin (e.g. https://localhost:8181) — an empty list disables CORS outright and aborts startup")
	ErrMaxTokenTTLInvalid              = errors.New("config: package.max_token_ttl must be at least 1 minute (e.g. 24h), or 0 to use the default")
	ErrLocalDirRequired                = errors.New("config: package.local_dir is required when package.disable_fetch is true — set RPC_LOCAL_DIR or local_dir in config.yml")
	ErrJWTKeyMissing                   = errors.New("config: auth.jwtKey is required — set AUTH_JWT_KEY environment variable or jwtKey in config.yml to a strong secret")
	ErrAuthSecretBackendInvalid        = errors.New("config: auth.secretBackend must be config or keyring")
)

const (
	defaultHost         = "localhost"
	secretBackendConfig = "config"
)

// DefaultCIRACertKeySize is the CIRA server (leaf) certificate size when app.cira_cert_key_size is
// missing or unsupported. It is the size Console has always issued, so existing deployments are unchanged.
// 4096 is the one size accepted by every AMT generation from 12 to 22; 3072 is not accepted by AMT 12.
const DefaultCIRACertKeySize = 3072

// allowedCIRACertKeySizes are the CIRA server certificate sizes Console can issue.
var allowedCIRACertKeySizes = []int{2048, 3072, 4096}

// IsAllowedCIRACertKeySize reports whether size is a supported CIRA server certificate size.
func IsAllowedCIRACertKeySize(size int) bool {
	return slices.Contains(allowedCIRACertKeySizes, size)
}

// CertKeySize is app.cira_cert_key_size. Parsing it never fails: a value that is not a number falls back to
// DefaultCIRACertKeySize with a warning, like any other unsupported value, instead of stopping startup.
type CertKeySize int

// SetValue parses APP_CIRA_CERT_KEY_SIZE (cleanenv.Setter).
func (s *CertKeySize) SetValue(raw string) error {
	s.parse(raw)

	return nil
}

// UnmarshalYAML parses cira_cert_key_size from the config file.
func (s *CertKeySize) UnmarshalYAML(unmarshal func(any) error) error {
	var raw string
	if err := unmarshal(&raw); err != nil {
		log.Printf("Warning: app.cira_cert_key_size must be a single number; using %d", DefaultCIRACertKeySize)

		*s = CertKeySize(DefaultCIRACertKeySize)

		return nil
	}

	s.parse(raw)

	return nil
}

func (s *CertKeySize) parse(raw string) {
	size, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		log.Printf("Warning: app.cira_cert_key_size %q is not a number; using %d", raw, DefaultCIRACertKeySize)

		size = DefaultCIRACertKeySize
	}

	*s = CertKeySize(size)
}

// DefaultSessionCookieName names the HttpOnly cookie holding the session JWT.
const DefaultSessionCookieName = "console_session"

// File modes for the config directory and file (owner-only for the file since
// it can carry sensitive settings).
const (
	configFilePerm os.FileMode = 0o600
	configDirPerm  os.FileMode = 0o700

	goosWindows = "windows"
)

type (
	// Config -.
	Config struct {
		App     `yaml:"app"`
		HTTP    `yaml:"http"`
		Log     `yaml:"logger"`
		Secrets `yaml:"secrets"`
		DB      `yaml:"postgres"`
		EA      `yaml:"ea"`
		Auth    `yaml:"auth"`
		UI      `yaml:"ui"`
		Package `yaml:"package"`
	}

	// App -.
	App struct {
		Name                 string `env-required:"true" yaml:"name" env:"APP_NAME"`
		Repo                 string `env-required:"true" yaml:"repo" env:"APP_REPO"`
		Version              string `env-required:"true"`
		CommonName           string `env-required:"true" yaml:"common_name" env:"APP_COMMON_NAME"`
		EncryptionKey        string `yaml:"encryption_key" env:"APP_ENCRYPTION_KEY"`
		AllowInsecureCiphers bool   `yaml:"allow_insecure_ciphers" env:"APP_ALLOW_INSECURE_CIPHERS"`
		DisableCIRA          bool   `yaml:"disable_cira" env:"APP_DISABLE_CIRA"`
		// CIRACertKeySize is the RSA size of the CIRA server (leaf) certificate: 2048, 3072 or 4096.
		// The root is always 3072 and is never resized.
		CIRACertKeySize CertKeySize `yaml:"cira_cert_key_size" env:"APP_CIRA_CERT_KEY_SIZE"`
		// CIRACertReissueEnabled lets Console replace a stored leaf whose size differs from
		// CIRACertKeySize at startup, under the existing root. Off by default.
		CIRACertReissueEnabled bool `yaml:"cira_cert_reissue_enabled" env:"APP_CIRA_CERT_REISSUE_ENABLED"`
		// SoftDeleteDevices keeps a deleted device's row, flagged, so adding the
		// same GUID again restores it. Off by default: delete removes the row.
		SoftDeleteDevices bool `yaml:"soft_delete_devices" env:"APP_SOFT_DELETE_DEVICES"`
	}

	// HTTP -.
	HTTP struct {
		Host           string   `yaml:"host" env:"HTTP_HOST"`
		Port           string   `env-required:"true" yaml:"port" env:"HTTP_PORT"`
		AllowedOrigins []string `env-required:"true" yaml:"allowed_origins" env:"HTTP_ALLOWED_ORIGINS"`
		AllowedHeaders []string `env-required:"true" yaml:"allowed_headers" env:"HTTP_ALLOWED_HEADERS"`
		// TrustedProxies lists the reverse proxy/gateway IPs or CIDRs allowed to
		// set X-Forwarded-For/X-Real-IP for c.ClientIP() (used by login rate
		// limiting and audit logs). Empty (the default) trusts none, so
		// ClientIP() always reads the direct connection's RemoteAddr: headers
		// cannot be spoofed, but when a reverse proxy is in front of the server,
		// all clients share that proxy's address. Listing the proxy here makes
		// ClientIP() read the real client address from the forwarded headers.
		TrustedProxies   []string `yaml:"trusted_proxies" env:"HTTP_TRUSTED_PROXIES"`
		AllowCredentials bool     `yaml:"allow_credentials" env:"HTTP_ALLOW_CREDENTIALS"`
		WSCompression    bool     `yaml:"ws_compression" env:"WS_COMPRESSION"`
		TLS              TLS      `yaml:"tls"`
	}

	// TLS -.
	TLS struct {
		Enabled  bool   `yaml:"enabled" env:"HTTP_TLS_ENABLED"`
		CertFile string `yaml:"certFile" env:"HTTP_TLS_CERT_FILE"`
		KeyFile  string `yaml:"keyFile" env:"HTTP_TLS_KEY_FILE"`
	}

	// Log -.
	Log struct {
		Level string `env-required:"true" yaml:"log_level"   env:"LOG_LEVEL"`
	}

	// Secrets -.
	Secrets struct {
		Address      string `yaml:"address" env:"SECRETS_ADDR"`
		Token        string `yaml:"token" env:"SECRETS_TOKEN"`
		Path         string `yaml:"path" env:"SECRETS_PATH"`
		RequireHTTPS bool   `yaml:"require_https" env:"SECRETS_REQUIRE_HTTPS"`
	}

	// DB -.
	//
	// Provider selects the backend: "postgres", "sqlite" (default), or "mongo".
	// See internal/app/repos.go for the per-provider rules around DB_URL.
	DB struct {
		Provider string `yaml:"provider" env:"DB_PROVIDER"`
		PoolMax  int    `env-required:"true" yaml:"pool_max" env:"DB_POOL_MAX"`
		URL      string `env:"DB_URL"`
	}

	// EA -.
	EA struct {
		URL      string `yaml:"url" env:"EA_URL"`
		Username string `yaml:"username" env:"EA_USERNAME"`
		Password string `yaml:"password" env:"EA_PASSWORD"`
	}

	// Auth -.
	//
	// The Cookie* fields govern the HttpOnly session cookie the browser uses in
	// place of Web Storage. Additive only: /authorize still returns the token in
	// the body and the Authorization header still wins, so REST clients are
	// unaffected.
	Auth struct {
		Disabled                 bool          `yaml:"disabled" env:"AUTH_DISABLED"`
		AdminUsername            string        `yaml:"adminUsername" env:"-"`
		AdminPassword            string        `yaml:"adminPassword" env:"-"`
		SecretBackend            string        `yaml:"secretBackend" env:"AUTH_SECRET_BACKEND"`
		JWTKey                   string        `yaml:"jwtKey" env:"AUTH_JWT_KEY"`
		JWTExpiration            time.Duration `yaml:"jwtExpiration" env:"AUTH_JWT_EXPIRATION"`
		RedirectionJWTExpiration time.Duration `yaml:"redirectionJWTExpiration" env:"AUTH_REDIRECTION_JWT_EXPIRATION"`
		ClientID                 string        `yaml:"clientId" env:"AUTH_CLIENT_ID"`
		Issuer                   string        `yaml:"issuer" env:"AUTH_ISSUER"`
		TLSSkipVerify            bool          `yaml:"tlsSkipVerify" env:"AUTH_TLS_SKIP_VERIFY"`
		CookieEnabled            bool          `yaml:"cookieEnabled" env:"AUTH_COOKIE_ENABLED"`
		CookieName               string        `yaml:"cookieName" env:"AUTH_COOKIE_NAME"`
		CookieSecure             bool          `yaml:"cookieSecure" env:"AUTH_COOKIE_SECURE"`
		CookieSameSite           string        `yaml:"cookieSameSite" env:"AUTH_COOKIE_SAME_SITE"`
		UI                       UIAuthConfig  `yaml:"ui"`
		SetupAPIBase             string        `yaml:"-" env:"-"`
	}

	// UIAuthConfig -.
	UIAuthConfig struct {
		ClientID                          string `yaml:"clientId" env:"AUTH_UI_CLIENT_ID"`
		Issuer                            string `yaml:"issuer" env:"AUTH_UI_ISSUER"`
		RedirectURI                       string `yaml:"redirectUri" env:"AUTH_UI_REDIRECT_URI"`
		Scope                             string `yaml:"scope" env:"AUTH_UI_SCOPE"`
		ResponseType                      string `yaml:"responseType" env:"AUTH_UI_RESPONSE_TYPE"`
		RequireHTTPS                      bool   `yaml:"requireHttps" env:"AUTH_UI_REQUIRE_HTTPS"`
		StrictDiscoveryDocumentValidation bool   `yaml:"strictDiscoveryDocumentValidation" env:"AUTH_UI_STRICT_DISCOVERY"`
	}

	// UI -.
	UI struct {
		ExternalURL string `yaml:"externalUrl" env:"UI_EXTERNAL_URL"`
	}

	// Package -. Settings for the Download RPC packaging endpoints.
	Package struct {
		RPCRepo  string `yaml:"rpc_repo" env:"RPC_REPO"`
		LocalDir string `yaml:"local_dir" env:"RPC_LOCAL_DIR"`
		// DisableFetch serves rpc-go builds from LocalDir only, never contacting GitHub.
		DisableFetch bool `yaml:"disable_fetch" env:"RPC_DISABLE_FETCH"`
		// MaxTokenTTL caps the auth-token lifetime a package request may ask for.
		MaxTokenTTL time.Duration `yaml:"max_token_ttl" env:"RPC_MAX_TOKEN_TTL"`
	}
)

// CookieAuthEnabled reports whether the HttpOnly session cookie is in use. Off
// under OIDC, where the IdP owns the token. Read by the middleware and the spec.
func (a Auth) CookieAuthEnabled() bool {
	return a.CookieEnabled && a.ClientID == ""
}

// getPreferredIPAddress detects the most likely candidate IP address for this machine.
// It prefers non-loopback IPv4 addresses and excludes link-local addresses.
func getPreferredIPAddress() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return defaultHost
	}

	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() {
			if ipNet.IP.To4() != nil {
				// Exclude link-local addresses (169.254.x.x)
				if !ipNet.IP.IsLinkLocalUnicast() {
					return ipNet.IP.String()
				}
			}
		}
	}

	return defaultHost
}

// defaultConfig constructs the in-memory default configuration.
func defaultConfig() *Config {
	return &Config{
		App: App{
			Name:                 "console",
			Repo:                 "device-management-toolkit/console",
			Version:              "DEVELOPMENT",
			CommonName:           getPreferredIPAddress(),
			EncryptionKey:        "",
			AllowInsecureCiphers: false,
			DisableCIRA:          true,
			CIRACertKeySize:      DefaultCIRACertKeySize,
			SoftDeleteDevices:    false,
		},
		HTTP: HTTP{
			Host: "",
			Port: "8181",
			AllowedOrigins: []string{
				"http://localhost:8181",
				"http://localhost:4200",
				"http://127.0.0.1:8181",
				"http://127.0.0.1:4200",
				"https://localhost:8181",
				"https://localhost:4200",
				"https://127.0.0.1:8181",
				"https://127.0.0.1:4200",
			},
			// Explicit rather than "*": Access-Control-Allow-Headers: * is taken
			// literally by browsers once credentials are in play, and never
			// covers Authorization even without them.
			AllowedHeaders: []string{
				"Origin",
				"Accept",
				"Content-Type",
				"Content-Length",
				"Authorization",
				"If-Match",
			},
			// Safe alongside the explicit AllowedOrigins above: setupHTTPHandler
			// forces this off whenever the allowlist contains "*", so cookie
			// auth is only ever granted to enumerated origins.
			AllowCredentials: true,
			WSCompression:    true,
			TLS: TLS{
				Enabled:  true,
				CertFile: "",
				KeyFile:  "",
			},
		},
		Log: Log{
			Level: "info",
		},
		Secrets: Secrets{
			Address:      "http://localhost:8200",
			Token:        "",
			Path:         "secret/data/console",
			RequireHTTPS: false,
		},
		DB: DB{
			Provider: "sqlite",
			PoolMax:  2,
			URL:      "",
		},
		EA: EA{
			URL:      "http://localhost:8000",
			Username: "",
			Password: "",
		},
		Auth: Auth{
			AdminUsername:            "standalone",
			AdminPassword:            "", // Generated and stored in config on first run if not provided
			SecretBackend:            secretBackendConfig,
			JWTKey:                   "",
			JWTExpiration:            24 * time.Hour,
			RedirectionJWTExpiration: 5 * time.Minute,
			CookieEnabled:            true,
			CookieName:               DefaultSessionCookieName,
			CookieSecure:             true,
			CookieSameSite:           "strict",
			// OAUTH CONFIG, if provided will not use basic auth
			ClientID: "",
			Issuer:   "",
			UI: UIAuthConfig{
				ClientID:                          "",
				Issuer:                            "",
				RedirectURI:                       "",
				Scope:                             "",
				ResponseType:                      "",
				RequireHTTPS:                      false,
				StrictDiscoveryDocumentValidation: true,
			},
		},
		UI: UI{
			ExternalURL: "",
		},
		Package: Package{
			RPCRepo:     "device-management-toolkit/rpc-go",
			MaxTokenTTL: 24 * time.Hour,
		},
	}
}

// resolveConfigPath determines the effective config file path based on a flag value or default location.
func resolveConfigPath(configPathFlag string) (string, error) {
	if configPathFlag != "" {
		return configPathFlag, nil
	}

	if TrayMode {
		if perUser, err := perUserConfigPath(); err == nil {
			return perUser, nil
		}
	}

	machine, err := machineConfigPath()
	if err != nil {
		return "", err
	}

	if _, statErr := os.Stat(machine); statErr == nil {
		return machine, nil
	}

	return besideBinaryConfigPath()
}

func perUserConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, "device-management-toolkit", "config", "config.yml"), nil
}

func besideBinaryConfigPath() (string, error) {
	ex, err := os.Executable()
	if err != nil {
		return "", err
	}

	// Resolve symlinks so invocation via a wrapper symlink (e.g. /usr/local/bin/dmt-console
	// → /usr/local/device-management-toolkit/console) anchors config beside the real binary
	// rather than beside the symlink.
	if resolved, evalErr := filepath.EvalSymlinks(ex); evalErr == nil {
		ex = resolved
	}

	return filepath.Join(filepath.Dir(ex), "config", "config.yml"), nil
}

func machineConfigPath() (string, error) {
	switch runtime.GOOS {
	case goosWindows:
		if dir := os.Getenv("ProgramData"); dir != "" {
			return filepath.Join(dir, "device-management-toolkit", "config.yml"), nil
		}
	case "darwin":
		return "/Library/Application Support/device-management-toolkit/config.yml", nil
	case "linux":
		return "/etc/dmt-console/config/config.yml", nil
	}

	return besideBinaryConfigPath()
}

func seedConfig(src, dst string) error {
	_, err := os.Stat(dst)
	if err == nil {
		return nil
	}

	if !os.IsNotExist(err) {
		return err
	}

	data, err := os.ReadFile(src)
	if err != nil {
		return nil //nolint:nilerr // no installer config to migrate (e.g. dev run); init proceeds normally
	}

	if mkErr := os.MkdirAll(filepath.Dir(dst), configDirPerm); mkErr != nil {
		return mkErr
	}

	// #nosec G703 -- dst derives from resolveConfigPath, not external input.
	return os.WriteFile(dst, data, configFilePerm)
}

// readOrInitConfig attempts to read the config file; if it doesn't exist, writes the provided cfg to disk.
func readOrInitConfig(configPath string, cfg *Config) error {
	err := cleanenv.ReadConfig(configPath, cfg)
	if err == nil {
		return nil
	}

	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return writeConfig(configPath, cfg)
	}

	return err
}

// writeConfig serializes cfg to configPath, creating the parent directory if needed.
func writeConfig(configPath string, cfg *Config) error {
	configDir := filepath.Dir(configPath)
	if mkErr := os.MkdirAll(configDir, configDirPerm); mkErr != nil {
		return mkErr
	}

	file, err := os.OpenFile(configPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, configFilePerm)
	if err != nil {
		return err
	}
	defer file.Close()

	// Tighten pre-existing files too; OpenFile's mode only applies at creation.
	if err := os.Chmod(configPath, configFilePerm); err != nil {
		return err
	}

	encoder := yaml.NewEncoder(file)
	defer encoder.Close()

	return encoder.Encode(cfg)
}

// SaveAdminPassword persists adminPassword to auth.adminPassword in config.yml
// without touching any other field. It re-reads the file directly (bypassing the
// env-var overlay applied by cleanenv) so env-only secrets like APP_ENCRYPTION_KEY,
// SECRETS_TOKEN, DB_URL, EA_PASSWORD, and AUTH_JWT_KEY cannot leak to disk.
func SaveAdminPassword(adminPassword string) error {
	var configPathFlag string
	if f := flag.Lookup("config"); f != nil {
		configPathFlag = f.Value.String()
	}

	configPath, err := resolveConfigPath(configPathFlag)
	if err != nil {
		return err
	}

	return updateConfigFile(configPath, func(c *Config) { c.AdminPassword = adminPassword })
}

// updateConfigFile applies mutate to the file's own contents, never to the env-overlaid Config.
func updateConfigFile(configPath string, mutate func(*Config)) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}

	fileCfg := defaultConfig()
	if err := yaml.Unmarshal(data, fileCfg); err != nil {
		return err
	}

	mutate(fileCfg)

	return writeConfig(configPath, fileCfg)
}

// ensureJWTKey mirrors the admin-password flow: a key from config or env is
// used as-is, disabled auth needs none, and otherwise a random key is generated
// and persisted so every restart signs tokens with the same secret.
func ensureJWTKey(configPath string, cfg *Config) error {
	if cfg.Disabled || cfg.JWTKey != "" {
		return nil
	}

	key := security.Crypto{}.GenerateKey()

	if err := updateConfigFile(configPath, func(c *Config) { c.JWTKey = key }); err != nil {
		return fmt.Errorf("config: persisting generated auth.jwtKey to %s (set AUTH_JWT_KEY to provide one instead): %w", configPath, err)
	}

	cfg.JWTKey = key

	log.Printf(
		"WARNING: no auth.jwtKey was configured, so a random one was generated and saved to %s. "+
			"Local basic auth is meant for single-user deployments; for production, configure your own "+
			"OAuth2/OIDC provider via auth.clientId and auth.issuer instead.",
		configPath,
	)

	return nil
}

// loadConfig layers the file (created with defaults on first run) and the
// environment onto cfg, then generates auth.jwtKey when nothing supplied one.
func loadConfig(configPath string, cfg *Config) error {
	if err := readOrInitConfig(configPath, cfg); err != nil {
		return err
	}

	if err := cleanenv.ReadEnv(cfg); err != nil {
		return err
	}

	cfg.normalizeCIRACertKeySize()

	if strings.TrimSpace(cfg.ClientID) == "" && cfg.SecretBackend == secretBackendConfig {
		if value, ok := os.LookupEnv("AUTH_ADMIN_USERNAME"); ok {
			cfg.AdminUsername = value
		}

		if value, ok := os.LookupEnv("AUTH_ADMIN_PASSWORD"); ok {
			cfg.AdminPassword = value
		}
	} else {
		cfg.AdminUsername = ""
		cfg.AdminPassword = ""
	}

	if err := ensureJWTKey(configPath, cfg); err != nil {
		return err
	}

	return cfg.validate()
}

// normalizeCIRACertKeySize replaces an unsupported app.cira_cert_key_size with the default rather than
// failing startup, so a typo cannot stop Console from presenting its existing certificate.
func (c *Config) normalizeCIRACertKeySize() {
	if IsAllowedCIRACertKeySize(int(c.CIRACertKeySize)) {
		return
	}

	log.Printf(
		"Warning: app.cira_cert_key_size %d is not one of %v; using %d",
		c.CIRACertKeySize, allowedCIRACertKeySizes, DefaultCIRACertKeySize,
	)

	c.CIRACertKeySize = DefaultCIRACertKeySize
}

// validate checks that all Config values are sane.
// It returns an error for any setting that would cause a runtime failure or
// deny all service to legitimate users (e.g. zero/negative JWT expiration).
func (c *Config) validate() error {
	if err := c.validateAuthBackend(); err != nil {
		return err
	}

	if c.JWTExpiration < time.Minute {
		return ErrJWTExpirationInvalid
	}

	if c.RedirectionJWTExpiration < time.Minute {
		return ErrRedirectionJWTExpirationInvalid
	}

	if c.MaxTokenTTL != 0 && c.MaxTokenTTL < time.Minute {
		return ErrMaxTokenTTLInvalid
	}

	if c.DisableFetch && c.LocalDir == "" {
		return ErrLocalDirRequired
	}

	if !c.Disabled && c.JWTKey == "" {
		return ErrJWTKeyMissing
	}

	// Caught here rather than left to gin-contrib/cors, which panics with an
	// opaque "conflict settings: all origins disabled" on an empty list.
	if len(c.AllowedOrigins) == 0 {
		return ErrAllowedOriginsEmpty
	}

	if c.Address != "" && c.Token != "" {
		if err := c.validateSecretsAddr(); err != nil {
			return err
		}
	}

	return nil
}

func (c *Config) validateAuthBackend() error {
	if strings.TrimSpace(c.ClientID) == "" && c.SecretBackend != secretBackendConfig && c.SecretBackend != "keyring" {
		return ErrAuthSecretBackendInvalid
	}

	return nil
}

// NewConfig returns app config.
func NewConfig() (*Config, error) {
	// set defaults
	ConsoleConfig = defaultConfig()

	// Define a command line flag for the config path
	var configPathFlag string
	if flag.Lookup("config") == nil {
		flag.StringVar(&configPathFlag, "config", "", "path to config file")
	}

	if flag.Lookup("tray") == nil {
		flag.BoolVar(&TrayMode, "tray", false, "run with system tray icon")
	}

	if !flag.Parsed() {
		flag.Parse()
	}

	// Determine the config path
	configPath, err := resolveConfigPath(configPathFlag)
	if err != nil {
		ConsoleConfig = nil

		return nil, err
	}

	if TrayMode && configPathFlag == "" {
		if src, srcErr := machineConfigPath(); srcErr == nil {
			if seedErr := seedConfig(src, configPath); seedErr != nil {
				return nil, seedErr
			}
		}
	}

	if err := loadConfig(configPath, ConsoleConfig); err != nil {
		ConsoleConfig = nil

		return nil, err
	}

	if err := validatePort(ConsoleConfig.Port); err != nil {
		return nil, err
	}

	if err := validateAndSetEncryptionKey(ConsoleConfig.EncryptionKey); err != nil {
		return nil, err
	}

	return ConsoleConfig, nil
}

// validateSecretsAddr validates the Vault address and warns about remote HTTP.
func (c *Config) validateSecretsAddr() error {
	addr := c.Address

	schemeDelimiter := strings.Index(addr, "://")
	if schemeDelimiter < 0 || strings.IndexAny(addr, "/?#") < schemeDelimiter {
		return fmt.Errorf("%w: %q", ErrSecretsAddrMissingScheme, addr)
	}

	parsed, err := url.Parse(addr)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSecretsAddrInvalid, err)
	}

	// Check for valid scheme (must be http or https)
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("%w: unsupported scheme %q in %q", ErrSecretsAddrInvalid, parsed.Scheme, addr)
	}

	// Check host is present before checking HTTPS requirement
	hostname := parsed.Hostname()
	if hostname == "" {
		return fmt.Errorf("%w: %q", ErrSecretsAddrNoHost, addr)
	}

	if parsed.Scheme == "http" && !isLocalhost(hostname) {
		if c.RequireHTTPS {
			return fmt.Errorf("%w: %q", ErrSecretsAddrInsecure, addr)
		}

		log.Print("WARNING: SECRETS_ADDR uses HTTP for a non-localhost Vault; traffic including the Vault token is unencrypted. Set SECRETS_REQUIRE_HTTPS=true to enforce HTTPS.")
	}

	return nil
}

// Sentinel errors for port validation.
var (
	ErrPortNotNumeric = errors.New("HTTP port (HTTP_PORT) must be a decimal integer")
	ErrPortOutOfRange = errors.New("HTTP port (HTTP_PORT) must be in range 1-65535")
)

// validatePort returns an error if port is not a decimal integer in the range 1–65535.
func validatePort(port string) error {
	n, err := strconv.Atoi(port)
	if err != nil {
		return ErrPortNotNumeric
	}

	if n < 1 || n > 65535 {
		return ErrPortOutOfRange
	}

	return nil
}

func isLocalhost(host string) bool {
	if strings.EqualFold(strings.TrimSuffix(host, "."), defaultHost) {
		return true
	}

	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}

	return false
}

func validateAndSetEncryptionKey(encryptionKey string) error {
	if encryptionKey != "" {
		if err := ValidateEncryptionKey(encryptionKey); err != nil {
			return fmt.Errorf(
				"invalid APP_ENCRYPTION_KEY (app.encryption_key in config.yml): %w.\n"+
					"Generate one with `openssl rand -base64 24` (32 characters), "+
					"or leave it unset and let Console generate and store a key for you",
				err,
			)
		}
	}

	return nil
}
