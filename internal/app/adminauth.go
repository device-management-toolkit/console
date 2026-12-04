package app

import (
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/usecase/adminauth"
	"github.com/device-management-toolkit/console/pkg/logger"
	"github.com/device-management-toolkit/console/pkg/secrets"
)

// newAdminAuth returns the keyring-backed administrator use case, or nil unless
// standalone auth uses AUTH_SECRET_BACKEND=keyring. Config, disabled-auth and
// OIDC deployments keep their existing behavior. cfg.AdminPassword holds the
// password hash read from the keyring at startup, or "" while setup is pending.
func newAdminAuth(cfg *config.Config, log logger.Interface) adminauth.Feature {
	if cfg.SecretBackend != "keyring" || cfg.Disabled || cfg.ClientID != "" {
		return nil
	}

	return adminauth.New(security.NewKeyRingStorage(secrets.KeyringServiceName), cfg.JWTKey, cfg.AdminPassword, log)
}
