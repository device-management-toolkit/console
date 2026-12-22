//go:build windows

package cira

import "testing"

func TestServer_logHandshakeFailure_ConnectionResetIsOnlyLoggedAtDebug(t *testing.T) {
	t.Parallel()

	assertResetIsOnlyLoggedAtDebug(t, wsaConnReset)
}
