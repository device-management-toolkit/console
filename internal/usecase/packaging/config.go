package packaging

import (
	"fmt"
	"net/url"

	"gopkg.in/yaml.v2"

	dto "github.com/device-management-toolkit/console/internal/entity/dto/v1"
)

const (
	exportPathFmt     = "%s/api/v1/admin/profiles/export/%s"
	authModeToken     = "token"
	authModeUserPass  = "userpass"
	commandActivate   = "activate"
	commandDeactivate = "deactivate"
	commandDiscovery  = "discovery"
	commandHealth     = "healthcheck"
	defaultLMSAddress = "localhost"
	defaultLMSPort    = "16992"
	defaultLogLevel   = "info"
)

// configFile mirrors the full rpc-go config.yaml structure.
// The configure subtree (amtfeatures/wired/wireless/tls/etc.) is omitted for v1;
// rpc-go ignores unused sections, so this is safe — only populate what you use.
type configFile struct {
	LogLevel      string `yaml:"log-level"`
	JSON          bool   `yaml:"json"`
	Verbose       bool   `yaml:"verbose"`
	SkipCertCheck bool   `yaml:"skip-cert-check"`
	// Skips verifying AMT's own TLS certificate; the operator's choice.
	SkipAMTCertCheck bool   `yaml:"skip-amt-cert-check"`
	LMSAddress       string `yaml:"lmsaddress"`
	LMSPort          string `yaml:"lmsport"`
	// rpc-go resolves config keys by flag name: --tenantid and --password.
	TenantID    string `yaml:"tenantid"`
	AMTPassword string `yaml:"password"`
	// Omitted when empty: rpc-go reads config after env, so an empty key would
	// override AUTH_TOKEN / AUTH_USERNAME / AUTH_PASSWORD set on the device.
	AuthToken    string `yaml:"auth-token,omitempty"`
	AuthUsername string `yaml:"auth-username,omitempty"`
	AuthPassword string `yaml:"auth-password,omitempty"`
	// Omitted for health check (see renderConfig).
	AuthEndpoint    string           `yaml:"auth-endpoint,omitempty"`
	DevicesEndpoint string           `yaml:"devices-endpoint,omitempty"`
	AMTInfo         amtInfoConfig    `yaml:"amtinfo"`
	Activate        activateConfig   `yaml:"activate"`
	Deactivate      deactivateConfig `yaml:"deactivate"`
	Status          statusConfig     `yaml:"status"`
}

// amtInfoConfig maps the amtinfo sub-section of rpc-go config.yaml.
type amtInfoConfig struct {
	Ver              bool   `yaml:"ver"`
	All              bool   `yaml:"all"`
	SKU              bool   `yaml:"sku"`
	UUID             bool   `yaml:"uuid"`
	Mode             bool   `yaml:"mode"`
	DNS              bool   `yaml:"dns"`
	Hostname         bool   `yaml:"hostname"`
	LAN              bool   `yaml:"lan"`
	RAS              bool   `yaml:"ras"`
	OperationalState bool   `yaml:"operationalState"`
	UserCert         bool   `yaml:"userCert"`
	Build            bool   `yaml:"bld"`
	Sync             bool   `yaml:"sync"`
	URL              string `yaml:"url"`
}

// activateConfig maps the activate sub-section of rpc-go config.yaml.
type activateConfig struct {
	Local               bool   `yaml:"local"`
	URL                 string `yaml:"url"`
	Profile             string `yaml:"profile"`
	Proxy               string `yaml:"proxy"`
	CCM                 bool   `yaml:"ccm"`
	ACM                 bool   `yaml:"acm"`
	Key                 string `yaml:"key"`
	DNS                 string `yaml:"dns"`
	Hostname            string `yaml:"hostname"`
	Name                string `yaml:"name"`
	UUID                string `yaml:"uuid"`
	StopConfig          bool   `yaml:"stopConfig"`
	SkipIPRenew         bool   `yaml:"skipIPRenew"`
	ProvisioningCert    string `yaml:"provisioningCert"`
	ProvisioningCertPwd string `yaml:"provisioningCertPwd"`
}

// deactivateConfig maps the deactivate sub-section of rpc-go config.yaml.
type deactivateConfig struct {
	URL     string `yaml:"url"`
	Profile string `yaml:"profile"`
	Proxy   string `yaml:"proxy"`
}

// statusConfig maps the status (health check) sub-section of rpc-go config.yaml.
type statusConfig struct {
	Host string `yaml:"host"` // Console address probed when AMT is in direct (LAN) mode
}

// defaultConfigFile returns a configFile pre-filled with rpc-go sample defaults.
func defaultConfigFile() configFile {
	return configFile{
		LogLevel:   defaultLogLevel,
		LMSAddress: defaultLMSAddress,
		LMSPort:    defaultLMSPort,
	}
}

// configInputs carries caller-resolved values (e.g. pre-minted auth token)
// so that renderConfig remains a pure function.
type configInputs struct {
	AuthEndpoint    string
	DevicesEndpoint string
	ExportBase      string // server base URL: activate profile export, health check probe
	AuthToken       string // non-empty when auth mode == token
	TenantID        string // tenant the package is scoped to; empty is the default tenant
	SkipCertCheck   bool   // Console's cert would fail rpc-go's TLS checks
	AuthDisabled    bool   // Console auth is off, so there is nothing to log in to
}

// renderConfig builds a complete rpc-go config.yaml from a PackageRequest and
// resolved configInputs. It starts from defaults and applies only the
// request-driven fields; everything else keeps zero/default values.
func renderConfig(req dto.PackageRequest, in configInputs) ([]byte, error) {
	cfg := defaultConfigFile()

	cfg.AuthEndpoint = in.AuthEndpoint
	cfg.DevicesEndpoint = in.DevicesEndpoint
	cfg.TenantID = in.TenantID
	cfg.SkipCertCheck = in.SkipCertCheck
	cfg.SkipAMTCertCheck = req.SkipAMTCertCheck

	// Mode "none" writes no credentials; the operator supplies them on the device.
	switch req.Auth.Mode {
	case authModeToken:
		cfg.AuthToken = in.AuthToken
	case authModeUserPass:
		cfg.AuthUsername = req.Auth.Username
		cfg.AuthPassword = req.Auth.Password
	}

	switch req.Command {
	case commandActivate:
		cfg.Activate.URL = fmt.Sprintf(exportPathFmt, in.ExportBase, url.PathEscape(req.Profile))
		if req.Domain != "" {
			cfg.Activate.URL += "?domainName=" + url.QueryEscape(req.Domain)
		}
	case commandDeactivate:
		// Remote deactivate targets the server's devices API; the shared auth block carries credentials.
		cfg.Deactivate.URL = in.DevicesEndpoint
	case commandDiscovery:
		// amtinfo --sync posts the device's discovery info to the devices API.
		cfg.AMTInfo.URL = in.DevicesEndpoint
		cfg.AMTInfo.Sync = true

		// rpc-go refuses an auth-endpoint without credentials and, given credentials,
		// fails on the empty token an auth-disabled Console returns.
		if in.AuthDisabled {
			cfg.AuthEndpoint = ""
			cfg.AuthToken, cfg.AuthUsername, cfg.AuthPassword = "", "", ""
		}
	case commandHealth:
		// A local health check needs no credentials, and rpc-go refuses an
		// auth-endpoint without them, so every server auth key is dropped.
		cfg.AuthEndpoint, cfg.DevicesEndpoint = "", ""
		cfg.AuthToken, cfg.AuthUsername, cfg.AuthPassword = "", "", ""
		cfg.Status.Host = in.ExportBase
	}

	out, err := yaml.Marshal(cfg) //nolint:gosec // G117: config intentionally serializes credential fields (password, auth-token, etc.) — the caller is responsible for protecting the resulting bytes
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}

	return out, nil
}
