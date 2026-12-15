//go:build !windows

package cira

import (
	"syscall"
	"testing"
)

func TestServer_logHandshakeFailure_ConnectionResetIsOnlyLoggedAtDebug(t *testing.T) {
	t.Parallel()

	assertResetIsOnlyLoggedAtDebug(t, syscall.ECONNRESET)
}
