package devices

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDescribeProbeFailure: the AMT UUID lookup error names the likely cause
// in one short sentence a user can act on, without the raw error.
func TestDescribeProbeFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  string
		want string
	}{
		{"refused means AMT is not listening", "Post \"http://10.0.0.5:16992/wsman\": dial tcp 10.0.0.5:16992: connectex: No connection could be made because the target machine actively refused it.", "Check Use TLS, AMT activation, and whether the device uses CIRA"},
		{"windows connection reset names CIRA as a possible cause", "Post \"https://10.0.0.5:16993/wsman\": read tcp 10.0.0.9:60284->10.0.0.5:16993: wsarecv: An existing connection was forcibly closed by the remote host.", "One possible cause is that the device is configured for CIRA"},
		{"connection reset names CIRA as a possible cause", "Post \"https://10.0.0.5:16993/wsman\": read tcp 10.0.0.9:40122->10.0.0.5:16993: read: connection reset by peer", "closed the connection before answering"},
		{"401 means bad credentials", "wsman: 401 Unauthorized", "rejected the AMT username or password"},
		{"tls failure points at the TLS settings", "tls: failed to verify certificate: x509: certificate signed by unknown authority", "Use TLS and Allow Self-Signed"},
		{"timeout means unreachable", "dial tcp 10.0.0.5:16992: i/o timeout", "could not be reached"},
		{"unknown host means unreachable", "dial tcp: lookup amt15.lab: no such host", "could not be reached"},
		{"windows connect timeout means unreachable", "dial tcp 10.0.0.5:16993: connectex: A connection attempt failed because the connected party did not properly respond after a period of time, or established connection failed because connected host has failed to respond.", "could not be reached"},
		{"anything else gets the generic guidance", "unexpected EOF", "could not read the AMT UUID from 10.0.0.5"},
	}

	for _, tt := range tests {
		tt := tt

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := describeProbeFailure("10.0.0.5", errors.New(tt.err))
			require.Contains(t, got, tt.want)
			require.NotContains(t, got, tt.err, "the raw error belongs in the log, not the message")
		})
	}
}
