package devices

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// post wraps cause the way the WSMAN client returns a failed request.
func post(target string, cause error) error {
	return &url.Error{Op: "Post", URL: target, Err: cause}
}

func dialError(cause error) error {
	return &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("10.0.0.5"), Port: 16992}, Err: cause}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// TestDescribeProbeFailure: the cause is read from the error's type, so digits
// and names in addresses cannot steer it.
func TestDescribeProbeFailure(t *testing.T) {
	t.Parallel()

	const (
		closed      = "closed the connection."
		refused     = "Check Use TLS, AMT activation, and whether the device uses CIRA"
		unreachable = "could not be reached"
		secure      = "Use TLS and Allow Self-Signed"
		credentials = "rejected the AMT username or password"
		generic     = "could not read the AMT UUID from 10.0.0.5"
	)

	status := func(line, body string) error {
		return fmt.Errorf("%w: %v\n%v", errors.New("wsman.Client post received"), line, body)
	}

	tests := []struct {
		name string
		err  error
		want string
	}{
		{"refused", post("http://10.0.0.5:16992/wsman", dialError(os.NewSyscallError("connect", syscall.ECONNREFUSED))), refused},
		{"refused on windows", post("http://10.0.0.5:16992/wsman", dialError(os.NewSyscallError("connectex", wsaeConnRefused))), refused},
		{"connection reset", post("https://10.0.0.5:16993/wsman", &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}), closed},
		{"connection reset on windows", post("https://10.0.0.5:16993/wsman", &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("wsarecv", wsaeConnReset)}), closed},
		{"401 means bad credentials", status("401 Unauthorized", "<html>Log on failed.</html>"), credentials},
		{"digest challenge not answered", fmt.Errorf("failed digest auth: %w", errors.New("missing nonce")), credentials},
		{"unknown certificate authority", post("https://10.0.0.5:16993/wsman", &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), secure},
		{"TLS asked of a device that answers in plain HTTP", post("https://10.0.0.5:16992/wsman", http.ErrSchemeMismatch), secure},
		{"plain HTTP asked of a device that answers in TLS", post("http://10.0.0.5:16993/wsman", tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), secure},
		{"timeout", post("http://10.0.0.5:16992/wsman", dialError(timeoutError{})), unreachable},
		{"lookup gave up waiting", context.DeadlineExceeded, unreachable},
		{"timeout on windows", post("http://10.0.0.5:16992/wsman", dialError(os.NewSyscallError("connectex", wsaeTimedOut))), unreachable},
		{"unknown host", post("http://amt15.lab:16992/wsman", &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "amt15.lab", IsNotFound: true}}), unreachable},
		{"no route to host", post("http://10.0.0.5:16992/wsman", dialError(os.NewSyscallError("connect", syscall.EHOSTUNREACH))), unreachable},
		// The cases a text match got wrong: 401 as digits of a port, and in a host name.
		{"timeout from a source port that contains 401", &net.OpError{Op: "read", Net: "tcp", Source: &net.TCPAddr{IP: net.ParseIP("10.0.0.9"), Port: 54012}, Addr: &net.TCPAddr{IP: net.ParseIP("10.0.0.5"), Port: 16992}, Err: timeoutError{}}, unreachable},
		{"unknown host whose name contains 401", post("http://amt-401.lab:16992/wsman", &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "amt-401.lab", IsNotFound: true}}), unreachable},
		{"another status whose body mentions 401", status("500 Internal Server Error", "see error 401 Unauthorized in the manual"), generic},
		{"anything else gets the generic guidance", errors.New("unexpected EOF"), generic},
	}

	for _, tt := range tests {
		tt := tt

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := describeProbeFailure("10.0.0.5", tt.err)
			require.Contains(t, got, tt.want)
			require.NotContains(t, got, tt.err.Error(), "the raw error belongs in the log, not the message")
		})
	}
}
