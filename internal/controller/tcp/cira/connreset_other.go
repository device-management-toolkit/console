//go:build !windows

package cira

import (
	"errors"
	"syscall"
)

// isConnReset reports whether err is a connection reset by the peer.
func isConnReset(err error) bool { return errors.Is(err, syscall.ECONNRESET) }
