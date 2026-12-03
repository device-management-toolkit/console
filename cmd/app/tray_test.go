//go:build tray

package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/app"
	"github.com/device-management-toolkit/console/internal/authsetup"
)

func TestListenURLsBracketedIPv6(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		HTTP: config.HTTP{
			Host: "[::1]",
			Port: "8181",
			TLS:  config.TLS{Enabled: true},
		},
	}

	urls := listenURLs(cfg)
	if len(urls) != 1 {
		t.Fatalf("listenURLs returned %d URLs, want 1: %v", len(urls), urls)
	}

	if want := "https://[::1]:8181"; urls[0] != want {
		t.Errorf("listenURLs[0] = %q, want %q", urls[0], want)
	}
}

func TestIsVirtualInterfaceName(t *testing.T) {
	t.Parallel()

	virtual := []string{
		"docker0", "br-1234abcd", "veth0a1b2c",
		"tun0", "tap0", "utun3",
		"virbr0", "vmnet1", "vboxnet0",
		"awdl0", "llw0",
		"zt0", "wg0",
	}
	for _, name := range virtual {
		name := name
		t.Run("virtual/"+name, func(t *testing.T) {
			t.Parallel()

			if !isVirtualInterfaceName(name) {
				t.Errorf("isVirtualInterfaceName(%q) = false, want true", name)
			}
		})
	}

	physical := []string{
		"eth0", "eth1", "en0", "en1", "wlan0", "wlp3s0", "enp0s31f6",
	}
	for _, name := range physical {
		name := name
		t.Run("physical/"+name, func(t *testing.T) {
			t.Parallel()

			if isVirtualInterfaceName(name) {
				t.Errorf("isVirtualInterfaceName(%q) = true, want false", name)
			}
		})
	}
}

func TestSetupDialogMessage(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{}
	cfg.SetupAPIBase = "https://localhost:44283"

	require.Nil(t, setupDialogMessage(cfg, nil), "no token item unless setup is pending")

	manager, err := authsetup.NewManager(&mockCredentialStore{values: map[string]string{}})
	require.NoError(t, err)

	message := setupDialogMessage(cfg, &app.FirstRunSetup{Manager: manager})
	token := manager.SetupToken()

	require.Contains(t, message(), "https://localhost:44283/setup#"+token)
	require.Contains(t, message(), "Setup token: "+token)

	require.NoError(t, manager.Bootstrap(token, "admin", "Strong-pass-123!", "Strong-pass-123!"))
	require.False(t, strings.Contains(message(), token), "a completed setup shows no token")
	require.Contains(t, message(), "already complete")
}

func TestSetupCompleteDialogMessage(t *testing.T) {
	t.Parallel()

	require.Equal(t, "Administrator setup is complete. Sign in at https://localhost:8181.",
		setupCompleteDialogMessage("https://localhost:8181", false))
	require.Contains(t, setupCompleteDialogMessage("https://localhost:8181", true), "API is available")
}
