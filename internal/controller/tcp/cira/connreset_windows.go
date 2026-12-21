//go:build windows

package cira

import (
	"errors"
	"syscall"
)

// wsaConnReset is WSAECONNRESET, the error Windows returns for a reset connection. On Windows syscall.ECONNRESET is a
// Go-only value that a real reset never matches.
const wsaConnReset syscall.Errno = 10054

// isConnReset reports whether err is a connection reset by the peer.
func isConnReset(err error) bool { return errors.Is(err, wsaConnReset) }
