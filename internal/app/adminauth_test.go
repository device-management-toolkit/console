package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/pkg/logger"
)

func TestNewAdminAuthOnlyForStandaloneKeyring(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		auth config.Auth
		want bool
	}{
		{"keyring", config.Auth{SecretBackend: "keyring"}, true},
		{"config backend", config.Auth{SecretBackend: "config"}, false},
		{"auth disabled", config.Auth{SecretBackend: "keyring", Disabled: true}, false},
		{"oidc", config.Auth{SecretBackend: "keyring", ClientID: "client"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := newAdminAuth(&config.Config{Auth: tt.auth}, logger.New("error"))
			require.Equal(t, tt.want, got != nil)
		})
	}
}
