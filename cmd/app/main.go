package main

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"os"
	"strings"
	"time"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/app"
	"github.com/device-management-toolkit/console/internal/authsetup"
	"github.com/device-management-toolkit/console/internal/certificates"
	"github.com/device-management-toolkit/console/internal/controller/httpapi"
	"github.com/device-management-toolkit/console/pkg/logger"
	standaloneSecrets "github.com/device-management-toolkit/console/pkg/secrets"
	secrets "github.com/device-management-toolkit/console/pkg/secrets/vault"
)

// Sentinel errors for configuration.
var (
	ErrSecretStoreAddressNotConfigured = errors.New("secret store address not configured")
	ErrSecretStoreTokenNotConfigured   = errors.New("secret store token not configured")
	ErrPasswordLengthTooShort          = errors.New("requested password length is below the minimum")
)

// Startup wait for a configured secret store, which can still be starting in a container deployment.
var (
	secretStoreConnectAttempts = 10
	secretStoreRetryDelay      = 3 * time.Second
)

// adminPasswordLength is the length of generated admin passwords.
const adminPasswordLength = 16

// adminPasswordMinLength is the floor, in runes, for the warning and the generator.
const adminPasswordMinLength = standaloneSecrets.MinAdminPasswordLength

// Classes used to generate a password. Only @ and * survive being pasted verbatim:
// $ ! expand in sh, # truncates in make (-include .env), % ^ & break cmd.exe's set.
const (
	lowerChars      = "abcdefghijklmnopqrstuvwxyz"
	upperChars      = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	digitChars      = "0123456789"
	genSpecialChars = "@*"
)

var (
	genPasswordClasses = []string{lowerChars, upperChars, digitChars, genSpecialChars}
	allGenChars        = strings.Join(genPasswordClasses, "")
)

// Function pointers for better testability.
var (
	initializeConfigFunc = config.NewConfig
	initializeAppFunc    = app.Init
	runAppFunc           = func(cfg *config.Config, log logger.Interface, setup *app.FirstRunSetup) {
		app.Run(cfg, log, setup)
	}
	// Certificate loading functions for testability.
	loadOrGenerateRootCertFunc      = certificates.LoadOrGenerateRootCertificateWithVault
	loadOrGenerateWebServerCertFunc = certificates.LoadOrGenerateWebServerCertificateWithVault
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--health" || os.Args[1] == "-health") {
		runHealthCheck()
	}

	cfg, err := initializeConfigFunc()
	if err != nil {
		log.Fatalf("Config error: %s", err)
	}

	if err = initializeAppFunc(cfg); err != nil {
		log.Fatalf("App init error: %s", err)
	}

	// Initialize certificate store (Vault) for MPS and domain certificates
	secretsClient, secretsErr := handleSecretsConfig(cfg)
	if secretsErr == nil {
		app.CertStore = secretsClient
	} else if secretStoreRequired(cfg) {
		// A configured secret store that cannot be used must not silently turn into database-only storage.
		log.Fatalf("Secret store is configured (SECRETS_ADDR and SECRETS_TOKEN) but cannot be used: %s", secretsErr)
	}

	if err = setupCIRACertificates(cfg, secretsClient); err != nil {
		log.Fatalf("CIRA certificate setup error: %s", err)
	}

	l := logger.New(cfg.Level)

	handleEncryptionKey(cfg, secretsClient)
	setupManager := handleAdminCredentials(cfg)

	setup, err := prepareSetupListener(cfg, setupManager)
	if err != nil {
		log.Fatal(err)
	}

	// Run with system tray (if built with tray tag and --tray flag) or standard mode
	if config.TrayMode && !trayBuildEnabled {
		log.Fatal("--tray was specified but this binary was built without tray support. Rebuild with `make build-tray` (or `go build -tags=tray`).")
	}

	if trayBuildEnabled && config.TrayMode {
		runWithTray(cfg, l, setup)
	} else {
		logSetupURL(cfg.SetupAPIBase, setupToken(setup))
		handleDebugMode(cfg, l)
		runAppFunc(cfg, l, setup)
	}
}

// prepareSetupListener binds the loopback setup listener when first-run setup
// is pending. The token stays in the Manager; only the non-secret listener URL
// is put in cfg, for the UI.
func prepareSetupListener(cfg *config.Config, manager *authsetup.Manager) (*app.FirstRunSetup, error) {
	if manager == nil {
		return nil, nil
	}

	var listenConfig net.ListenConfig

	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start local setup listener: %w", err)
	}

	// A bound TCP listener's address always has a port.
	_, port, _ := net.SplitHostPort(listener.Addr().String())

	cfg.SetupAPIBase = "https://localhost:" + port

	return &app.FirstRunSetup{Manager: manager, Listener: listener}, nil
}

// setupToken returns the pending one-time setup token, or "".
func setupToken(setup *app.FirstRunSetup) string {
	if setup == nil {
		return ""
	}

	return setup.Manager.SetupToken()
}

// setupPageURL returns the token-free loopback setup page while first-run
// setup is pending. The page asks for the token printed on the terminal, so
// the token never appears in the launched browser's (or tray's) arguments.
func setupPageURL(cfg *config.Config) string {
	if cfg.SetupAPIBase == "" {
		return ""
	}

	return cfg.SetupAPIBase + authsetup.SetupPagePath
}

// logWriterIsTerminal reports whether log output goes to an interactive
// terminal rather than a file, pipe, or journal. Replaceable in tests.
var logWriterIsTerminal = func() bool {
	file, ok := log.Writer().(*os.File)
	if !ok {
		return false
	}

	info, err := file.Stat()

	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// logSetupURL prints the setup URL and token while first-run setup is pending,
// in every build: the browser and tray open the setup page without the token,
// and a host without a browser needs the URL too.
func logSetupURL(setupAPIBase, token string) {
	if setupAPIBase == "" || token == "" {
		return
	}

	// The token must never reach a file. When output is redirected (log file,
	// pipe, service journal), say where to get it instead.
	if !logWriterIsTerminal() {
		log.Print(setupTerminalRequiredMessage)

		return
	}

	log.Print(setupURLLogMessage(setupAPIBase, token, os.Getenv("NO_COLOR") == ""))
}

const setupTerminalRequiredMessage = "First-run administrator setup is pending. The one-time setup token is shown only " +
	"on an interactive terminal and is never written to logs; run Console from a terminal to complete setup."

func setupURLLogMessage(setupAPIBase, token string, color bool) string {
	if color {
		return fmt.Sprintf("\033[1;36mSetup URL\033[0m (one-time token expires in 10 minutes): \033[1;33m%s%s#%s\033[0m\n"+
			"If the setup page asks for a token, enter: \033[1;33m%s\033[0m", setupAPIBase, authsetup.SetupPagePath, token, token)
	}

	return fmt.Sprintf("Setup URL (one-time token expires in 10 minutes): %s%s#%s\n"+
		"If the setup page asks for a token, enter: %s", setupAPIBase, authsetup.SetupPagePath, token, token)
}

func setupCIRACertificates(cfg *config.Config, secretsClient security.Storager) error {
	if cfg.DisableCIRA {
		return nil
	}

	root, privateKey, err := loadOrGenerateRootCertFunc(secretsClient, true, cfg.CommonName, "US", "device-management-toolkit", true)
	if err != nil {
		return fmt.Errorf("loading or generating root certificate: %w", err)
	}

	leaf, _, err := loadOrGenerateWebServerCertFunc(
		secretsClient,
		certificates.CertAndKeyType{Cert: root, Key: privateKey},
		false, cfg.CommonName, "US", "device-management-toolkit",
		certificates.LeafOptions{KeySize: int(cfg.CIRACertKeySize), ReissueEnabled: cfg.CIRACertReissueEnabled},
	)
	if err != nil {
		return fmt.Errorf("loading or generating web server certificate: %w", err)
	}

	log.Printf("CIRA certificate key sizes at startup: leaf=%s, root=%s", keySizeLabel(leaf), keySizeLabel(root))

	return nil
}

// keySizeLabel formats a certificate's RSA size for the startup log.
func keySizeLabel(cert *x509.Certificate) string {
	if size := certificates.KeySize(cert); size > 0 {
		return fmt.Sprintf("%d-bit", size)
	}

	return "unknown"
}

func handleDebugMode(cfg *config.Config, l logger.Interface) {
	if !httpapi.HasUI() {
		l.Info("UI assets not embedded; skipping browser launch")

		return
	}

	if cfg.SetupAPIBase != "" || os.Getenv("GIN_MODE") != "debug" {
		go launchBrowser(cfg)
	}
}

// secretStoreRequired reports whether Vault is configured. The address alone is not enough:
// it defaults to localhost, so standalone runs have one and no token.
func secretStoreRequired(cfg *config.Config) bool {
	return cfg.Address != "" && cfg.Token != ""
}

func handleSecretsConfig(cfg *config.Config) (security.Storager, error) {
	if cfg.Address == "" {
		return nil, ErrSecretStoreAddressNotConfigured
	}

	if cfg.Token == "" {
		return nil, ErrSecretStoreTokenNotConfigured
	}

	secretsClient, err := secrets.NewClient(&cfg.Secrets)
	if err != nil {
		log.Printf("Failed to connect to secret store: %v", err)

		return nil, err
	}

	if err := waitForSecretStore(secretsClient.CheckConnection, secretStoreConnectAttempts, secretStoreRetryDelay); err != nil {
		log.Printf("Failed to connect to secret store: %v", err)

		return nil, err
	}

	log.Printf("Connected to secret store at: %s", cfg.Address)

	return secretsClient, nil
}

// waitForSecretStore retries check until it succeeds or the attempts run out.
func waitForSecretStore(check func() error, attempts int, delay time.Duration) error {
	var err error

	for attempt := 1; attempt <= attempts; attempt++ {
		if err = check(); err == nil {
			return nil
		}

		if attempt < attempts {
			time.Sleep(delay)
		}
	}

	return fmt.Errorf("secret store not reachable after %d attempts: %w", attempts, err)
}

func handleEncryptionKey(cfg *config.Config, remoteStorage security.Storager) {
	// If encryption key is already provided via config/env, use it and sync it to Vault
	if cfg.EncryptionKey != "" {
		log.Println("Encryption key loaded from environment")
		syncKeyToRemote(cfg.EncryptionKey, remoteStorage)

		return
	}

	toolkitCrypto := security.Crypto{}

	// Try remote storage first
	if done := tryRemoteStorage(cfg, remoteStorage); done {
		checkStoredEncryptionKey(cfg.EncryptionKey, "secret store")

		return
	}

	// Try local keyring storage
	localStorage := security.NewKeyRingStorage("device-management-toolkit")

	if done := tryLocalStorage(cfg, localStorage, remoteStorage); done {
		checkStoredEncryptionKey(cfg.EncryptionKey, "local keyring")

		return
	}

	// Key not found anywhere, generate a new one
	cfg.EncryptionKey = handleKeyNotFound(toolkitCrypto, remoteStorage, localStorage)

	if err := saveEncryptionKey(cfg.EncryptionKey, remoteStorage, localStorage); err != nil {
		log.Printf("Warning: Failed to save encryption key: %v", err)
	}
}

// checkStoredEncryptionKey validates a key that came out of the secret store or
// the local keyring. Keys supplied through config/env are already rejected by
// config.NewConfig, so a failure here means the store holds a key written by an
// older build that did not validate.
//
// A wrong-sized key can never encrypt anything (crypto/aes rejects it), so
// Console refuses to start. A weak but usable key only warns: existing device
// credentials are encrypted with it, and exiting would leave the operator unable
// to start Console and read their own data.
func checkStoredEncryptionKey(key, source string) {
	err := config.ValidateEncryptionKey(key)
	if err == nil {
		return
	}

	if errors.Is(err, config.ErrEncryptionKeyLength) {
		log.Fatalf(
			"Encryption key from the %s is unusable: %v.\n"+
				"Device credentials cannot be encrypted with it. Replace the stored "+
				"`default-security-key`, or set APP_ENCRYPTION_KEY to a 16, 24 or 32 "+
				"character key (note that credentials encrypted with a different key "+
				"become unreadable).",
			source, err,
		)
	}

	log.Printf(
		"Warning: encryption key from the %s is weak: %v. "+
			"Rotating it requires re-entering device credentials, so plan the change.",
		source, err,
	)
}

// tryRemoteStorage attempts to store/retrieve the encryption key from remote storage.
func tryRemoteStorage(cfg *config.Config, remoteStorage security.Storager) bool {
	if remoteStorage == nil {
		return false
	}

	if cfg.EncryptionKey != "" {
		// Store static key in secret store (not recommended)
		if err := remoteStorage.SetKeyValue("default-security-key", cfg.EncryptionKey); err == nil {
			log.Println("Encryption key stored in secret store")

			return true
		}
	} else {
		// Retrieve from secret store
		key, err := remoteStorage.GetKeyValue("default-security-key")
		if err == nil {
			cfg.EncryptionKey = key

			log.Println("Encryption key loaded from secret store")

			return true
		}
	}

	return false
}

// tryLocalStorage attempts to store/retrieve the encryption key from local keyring.
func tryLocalStorage(cfg *config.Config, localStorage, remoteStorage security.Storager) bool {
	var err error

	if cfg.EncryptionKey != "" {
		err = localStorage.SetKeyValue("default-security-key", cfg.EncryptionKey)
		if err == nil {
			log.Println("Encryption key stored in local keyring")

			return true
		}
	} else {
		cfg.EncryptionKey, err = localStorage.GetKeyValue("default-security-key")
		if err == nil {
			log.Println("Encryption key loaded from local keyring")
			syncKeyToRemote(cfg.EncryptionKey, remoteStorage)

			return true
		}
	}

	// Check for unexpected errors
	if err != nil && !errors.Is(err, security.ErrKeyNotFound) {
		log.Fatalf(
			"Local keyring unavailable (%v).\n"+
				"Set APP_ENCRYPTION_KEY in the environment (or encryption_key in config) "+
				"to provide the encryption key directly, or configure a remote secret store.",
			err,
		)
	}

	return false
}

// syncKeyToRemote writes key to remote storage. Nothing stored yet: write it. Same
// key already stored: no write needed. A different key already stored: warn and
// leave it as is - every password in the database is encrypted with that key, and
// overwriting it would make all of them permanently undecryptable.
func syncKeyToRemote(key string, remoteStorage security.Storager) {
	if remoteStorage == nil {
		return
	}

	stored, err := remoteStorage.GetKeyValue("default-security-key")
	if err == nil && stored == key {
		return
	}

	if err == nil && stored != key {
		log.Printf("Warning: encryption key in the secret store differs from the configured one.")

		return
	}

	if setErr := remoteStorage.SetKeyValue("default-security-key", key); setErr != nil {
		log.Printf("Warning: Failed to sync key to secret store: %v", setErr)
	} else {
		log.Println("Encryption key synced to secret store")
	}
}

func saveEncryptionKey(key string, remoteStorage, localStorage security.Storager) error {
	if remoteStorage != nil {
		err := remoteStorage.SetKeyValue("default-security-key", key)
		if err == nil {
			log.Println("Encryption key saved to secret store")

			return nil
		}

		return err
	}

	err := localStorage.SetKeyValue("default-security-key", key)
	if err == nil {
		log.Println("Encryption key saved to local keyring")

		return nil
	}

	return err
}

func handleKeyNotFound(toolkitCrypto security.Crypto, _, _ security.Storager) string {
	log.Print("\033[31mWarning: Key Not Found, Generate new key? -- This will prevent access to existing data? Y/N: \033[0m")

	var response string

	_, err := fmt.Scanln(&response)
	if err != nil {
		log.Fatal(err)

		return ""
	}

	if response != "Y" && response != "y" {
		log.Fatal("Exiting without generating a new key.")

		return ""
	}

	return toolkitCrypto.GenerateKey()
}

// generateRandomPassword returns a cryptographically secure password of exactly
// length characters that satisfies standaloneSecrets.IsStrongAdminPassword.
func generateRandomPassword(length int) (string, error) {
	if length < adminPasswordMinLength {
		return "", ErrPasswordLengthTooShort
	}

	password := make([]byte, 0, length)

	for _, class := range genPasswordClasses {
		char, err := randomChar(class)
		if err != nil {
			return "", err
		}

		password = append(password, char)
	}

	for len(password) < length {
		char, err := randomChar(allGenChars)
		if err != nil {
			return "", err
		}

		password = append(password, char)
	}

	if err := shufflePassword(password); err != nil {
		return "", err
	}

	return string(password), nil
}

// randomChar avoids the modulo bias of reducing a random byte.
func randomChar(set string) (byte, error) {
	index, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
	if err != nil {
		return 0, fmt.Errorf("randomChar: %w", err)
	}

	return set[index.Int64()], nil
}

// shufflePassword removes the fixed class ordering of the first characters.
func shufflePassword(password []byte) error {
	for i := len(password) - 1; i > 0; i-- {
		j, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return fmt.Errorf("shufflePassword: %w", err)
		}

		swap := j.Int64()
		password[i], password[swap] = password[swap], password[i]
	}

	return nil
}

// handleAdminPassword ensures cfg.AdminPassword is set, generating one and
// persisting it to config.yml on first run if nothing was provided via config
// or environment. When auth is disabled, LoginRoute.credentialsAccepted lets
// any credentials through, so there is no admin credential to generate.
func handleAdminPassword(cfg *config.Config) {
	if cfg.Disabled {
		return
	}

	if cfg.AdminPassword != "" {
		warnOnWeakAdminPassword(cfg.AdminPassword)

		return
	}

	password, err := generateRandomPassword(adminPasswordLength)
	if err != nil {
		log.Fatalf("Failed to generate admin password: %v", err)
	}

	cfg.AdminPassword = password

	if err := config.SaveAdminPassword(cfg.AdminPassword); err != nil {
		log.Fatalf(
			"Generated admin password but failed to persist it to config (%v).\n"+
				"Refusing to start with an unsaved credential that would vanish on restart.\n"+
				"Set AUTH_ADMIN_PASSWORD in the environment (or auth.adminPassword in config) "+
				"to provide the admin password directly.",
			err,
		)
	}

	log.Printf("Generated new admin password and persisted to config; see auth.adminPassword in config.yml.")
}

// warnOnWeakAdminPassword warns but does not stop startup: migrated MPS/RPS
// credentials predate this policy, and refusing to boot would lock operators out.
func warnOnWeakAdminPassword(password string) {
	if standaloneSecrets.IsStrongAdminPassword(password) {
		return
	}

	log.Printf(
		"WARNING: the configured admin password is weak. It should be at least %d characters and "+
			"contain a lowercase letter, an uppercase letter, a digit, and a symbol; longer is better. "+
			"Console is starting anyway, but set a stronger password in auth.adminPassword in "+
			"config.yml, or via AUTH_ADMIN_PASSWORD in the environment. In .env, single-quote the "+
			"value so docker compose does not expand $, and avoid # altogether: make reads .env too, "+
			"and it cuts the value at # regardless of quoting.",
		adminPasswordMinLength,
	)
}
