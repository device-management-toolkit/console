package cira

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingLogger keeps every message with its level so tests can assert what was logged and how loudly.
type recordingLogger struct {
	mu      sync.Mutex
	entries []string
}

// add mirrors pkg/logger: format arguments are appended, never interpolated into the message.
func (r *recordingLogger) add(level string, message interface{}, args []interface{}) {
	r.mu.Lock()
	defer r.mu.Unlock()

	text := fmt.Sprint(message)
	if len(args) > 0 {
		text += " " + fmt.Sprint(args...)
	}

	r.entries = append(r.entries, level+": "+text)
}

func (r *recordingLogger) Debug(message interface{}, args ...interface{}) {
	r.add("debug", message, args)
}
func (r *recordingLogger) Info(message string, args ...interface{}) { r.add("info", message, args) }
func (r *recordingLogger) Warn(message string, args ...interface{}) { r.add("warn", message, args) }
func (r *recordingLogger) Error(message interface{}, args ...interface{}) {
	r.add("error", message, args)
}

func (r *recordingLogger) Fatal(message interface{}, args ...interface{}) {
	r.add("fatal", message, args)
}

func (r *recordingLogger) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return strings.Join(r.entries, "\n")
}

func selfSignedRSA(t *testing.T) tls.Certificate {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "console.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"console.test"},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	// Leaf is set, as tls.LoadX509KeyPair does.
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func TestServer_keySizeLabel(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "3072-bit", (&Server{leafKeySize: 3072}).keySizeLabel())
	assert.Equal(t, "unknown", (&Server{}).keySizeLabel())
}

// handshakePair runs a real TLS handshake between the server under test and a client, over an in-memory pipe.
func handshakePair(t *testing.T, serverCert tls.Certificate, clientConfig *tls.Config, rec *recordingLogger) (ok bool, clientErr error) {
	t.Helper()

	serverConn, clientConn := net.Pipe()

	// Safety net so a handshake that never completes fails the test instead of hanging it. Generous because
	// an RSA handshake under -race on a busy CI runner can take many seconds.
	watchdog := time.AfterFunc(2*time.Minute, func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})
	defer watchdog.Stop()

	server := &Server{leafKeySize: leafKeySize(serverCert.Leaf), log: rec}
	tlsServer := tls.Server(serverConn, &tls.Config{Certificates: []tls.Certificate{serverCert}, MinVersion: tls.VersionTLS12})

	done := make(chan error, 1)

	go func() {
		defer clientConn.Close()

		done <- tls.Client(clientConn, clientConfig).Handshake()
	}()

	ok = server.handshake(tlsServer)

	_ = serverConn.Close()

	return ok, <-done
}

func TestServer_handshake_LogsServerKeySizeProtocolAndCipher(t *testing.T) {
	t.Parallel()

	rec := &recordingLogger{}

	ok, clientErr := handshakePair(t, selfSignedRSA(t), &tls.Config{InsecureSkipVerify: true}, rec)

	require.NoError(t, clientErr)
	require.True(t, ok)

	logs := rec.all()
	assert.Contains(t, logs, "info: CIRA TLS connection: device=pipe, server certificate=2048-bit, protocol=TLS 1.3, cipher=TLS_")
	assert.NotContains(t, logs, "warn")
}

func TestServer_handshake_WarnsWithTheAlertWhenTheDeviceRejectsTheCertificate(t *testing.T) {
	t.Parallel()

	rec := &recordingLogger{}

	// A client that verifies the chain and has no trust for it aborts with a TLS alert, as AMT does
	// when it refuses a server certificate (e.g. AMT 12 refusing a 3072-bit one).
	ok, clientErr := handshakePair(t, selfSignedRSA(t), &tls.Config{ServerName: "console.test", MinVersion: tls.VersionTLS12}, rec)

	require.Error(t, clientErr)
	require.False(t, ok)

	logs := rec.all()
	assert.Contains(t, logs, "warn: CIRA TLS handshake failed: device=pipe, server certificate=2048-bit")
	assert.Contains(t, logs, "alert=42 (bad certificate)")
	assert.Contains(t, logs, "remote error: tls: bad certificate")
}

func TestServer_handshake_BareDisconnectIsOnlyLoggedAtDebug(t *testing.T) {
	t.Parallel()

	rec := &recordingLogger{}

	// net.Pipe rejects SetDeadline once the peer has closed, which real TCP does not, so use loopback TCP.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	defer listener.Close()

	accepted := make(chan net.Conn, 1)

	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr == nil {
			accepted <- conn
		}
	}()

	// A port scan or load balancer health check connects and closes without sending a ClientHello.
	client, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	require.NoError(t, client.Close())

	serverConn := <-accepted

	defer serverConn.Close()

	server := &Server{leafKeySize: 3072, log: rec}
	tlsServer := tls.Server(serverConn, &tls.Config{Certificates: []tls.Certificate{selfSignedRSA(t)}})

	require.False(t, server.handshake(tlsServer))

	logs := rec.all()
	assert.Contains(t, logs, "debug: CIRA TLS handshake failed: device=127.0.0.1:")
	assert.Contains(t, logs, "server certificate=3072-bit")
	assert.NotContains(t, logs, "warn: ")
	assert.NotContains(t, logs, "error: ")
}

func TestRemoteAlert_IgnoresErrorsThatAreNotADeviceAlert(t *testing.T) {
	t.Parallel()

	for _, err := range []error{
		errors.New("tls: bad certificate"),
		&net.OpError{Op: "read", Err: errors.New("connection reset by peer")},
		&net.OpError{Op: "remote error", Err: errors.New("not an alert")},
		context.DeadlineExceeded,
	} {
		_, _, ok := remoteAlert(err)
		assert.False(t, ok, "%v", err)
	}
}

func TestNewServer_ReadsTheServedLeafSize(t *testing.T) {
	t.Parallel()

	cert := selfSignedRSA(t)
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")

	keyDER, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0o600))
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600))

	// NewServer starts a real listener on the CIRA port, so check the two steps it relies on instead of calling it.
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	require.NoError(t, err)
	require.NotNil(t, pair.Leaf, "tls.LoadX509KeyPair must set Leaf")

	server := &Server{leafKeySize: leafKeySize(pair.Leaf)}
	assert.Equal(t, "2048-bit", server.keySizeLabel())
}

// assertResetIsOnlyLoggedAtDebug checks that a handshake cut by a connection reset (reset is the platform's errno,
// see connreset_*_test.go) is logged at debug only, like a bare connect/close.
func assertResetIsOnlyLoggedAtDebug(t *testing.T, reset syscall.Errno) {
	t.Helper()

	rec := &recordingLogger{}
	serverConn, clientConn := net.Pipe()

	server := &Server{leafKeySize: 3072, log: rec}
	server.logHandshakeFailure(tls.Server(serverConn, &tls.Config{}), &net.OpError{Op: "read", Err: os.NewSyscallError("read", reset)})

	_ = serverConn.Close()
	_ = clientConn.Close()

	logs := rec.all()
	assert.Contains(t, logs, "debug: CIRA TLS handshake failed", "errno %d", int(reset))
	assert.NotContains(t, logs, "warn: ", "errno %d", int(reset))
}

func TestServer_handleConnection_ClosesWhenTheHandshakeFails(t *testing.T) {
	t.Parallel()

	rec := &recordingLogger{}
	server := &Server{leafKeySize: 2048, log: rec}
	serverConn, clientConn := net.Pipe()

	done := make(chan struct{})

	go func() {
		defer close(done)

		server.handleConnection(tls.Server(serverConn, &tls.Config{Certificates: []tls.Certificate{selfSignedRSA(t)}, MinVersion: tls.VersionTLS12}))
	}()

	// The device rejects the server certificate, so no CIRA session must start.
	_ = tls.Client(clientConn, &tls.Config{ServerName: "console.test", MinVersion: tls.VersionTLS12}).Handshake()
	_ = clientConn.Close()

	select {
	case <-done:
	case <-time.After(time.Minute):
		t.Fatal("handleConnection did not return after a failed handshake")
	}

	logs := rec.all()
	assert.Contains(t, logs, "CIRA TLS handshake failed")
	// pkg/logger does not interpolate, so the address must already be in the message, not a literal %s.
	assert.Contains(t, logs, "debug: New TLS connection from pipe")
	assert.NotContains(t, logs, "New TLS connection from %s")
}

func TestLeafKeySize(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, leafKeySize(nil))
	assert.Equal(t, 0, leafKeySize(&x509.Certificate{}))

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	assert.Equal(t, 2048, leafKeySize(&x509.Certificate{PublicKey: &key.PublicKey}))
}
