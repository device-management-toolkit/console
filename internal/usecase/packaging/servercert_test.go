package packaging

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	dto "github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/pkg/logger"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func newTestCA(t *testing.T) testCA {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}

	pool := x509.NewCertPool()
	pool.AddCert(cert)

	return testCA{cert: cert, key: key, pool: pool}
}

// writeLeaf writes a PEM server cert for host to a temp file. A nil ca makes it
// self-signed; notAfter in the past makes it expired.
func writeLeaf(t *testing.T, ca *testCA, host string, notAfter time.Time) string {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    time.Now().Add(-48 * time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	parent, signer := tmpl, key
	if ca != nil {
		parent, signer = ca.cert, ca.key
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "server.crt")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestServedCertTrusted(t *testing.T) {
	t.Parallel()

	ca := newTestCA(t)
	valid := time.Now().Add(12 * time.Hour)

	tests := []struct {
		name     string
		certFile string
		host     string
		want     bool
	}{
		{"CA-signed cert for the host", writeLeaf(t, &ca, "console.example", valid), "console.example", true},
		{"CA-signed cert for another host", writeLeaf(t, &ca, "other.example", valid), "console.example", false},
		{"expired CA-signed cert", writeLeaf(t, &ca, "console.example", time.Now().Add(-time.Hour)), "console.example", false},
		{"self-signed cert", writeLeaf(t, nil, "console.example", valid), "console.example", false},
		{"no cert file (generated self-signed)", "", "console.example", false},
		{"unreadable cert file", filepath.Join(t.TempDir(), "missing.crt"), "console.example", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := servedCertTrusted(loadServedCert(tt.certFile), tt.host, ca.pool); got != tt.want {
				t.Errorf("servedCertTrusted = %v, want %v", got, tt.want)
			}
		})
	}
}

// skip-cert-check follows whether Console's own cert would pass rpc-go's checks
// for the URL the package points at.
func TestBuildConfigInputsSkipCertCheck(t *testing.T) {
	t.Parallel()

	ca := newTestCA(t)
	valid := time.Now().Add(12 * time.Hour)

	tests := []struct {
		name       string
		tlsEnabled bool
		certFile   string
		serverURL  string
		want       bool
	}{
		{"TLS off", false, "", "http://console.example:8181", false},
		{"generated self-signed cert", true, "", "https://console.example:8181", true},
		{"trusted cert for the URL host", true, writeLeaf(t, &ca, "console.example", valid), "https://console.example:8181", false},
		{"trusted cert, URL uses another host", true, writeLeaf(t, &ca, "console.example", valid), "https://10.0.0.5:8181", true},
		{"configured self-signed cert", true, writeLeaf(t, nil, "console.example", valid), "https://console.example:8181", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := newTestConfig("")
			cfg.TLS.Enabled = tt.tlsEnabled
			cfg.TLS.CertFile = tt.certFile

			svc := New(cfg, logger.New("error"))
			svc.certRoots = ca.pool

			in, err := svc.buildConfigInputs(dto.PackageRequest{
				Command:   "deactivate",
				Auth:      dto.PackageAuth{Mode: "none"},
				ServerURL: tt.serverURL,
			}, "")
			if err != nil {
				t.Fatal(err)
			}

			if in.SkipCertCheck != tt.want {
				t.Errorf("SkipCertCheck = %v, want %v", in.SkipCertCheck, tt.want)
			}
		})
	}
}

// Console loads its cert once at startup, so the check must follow the cert the
// listener serves, not a file replaced on disk without a restart.
func TestBuildConfigInputsUsesCertLoadedAtStartup(t *testing.T) {
	t.Parallel()

	ca := newTestCA(t)
	valid := time.Now().Add(12 * time.Hour)
	certFile := writeLeaf(t, &ca, "console.example", valid)

	cfg := newTestConfig("")
	cfg.TLS.Enabled = true
	cfg.TLS.CertFile = certFile

	svc := New(cfg, logger.New("error"))
	svc.certRoots = ca.pool

	selfSigned, err := os.ReadFile(writeLeaf(t, nil, "console.example", valid))
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(certFile, selfSigned, 0o600); err != nil {
		t.Fatal(err)
	}

	in, err := svc.buildConfigInputs(dto.PackageRequest{
		Command:   "deactivate",
		Auth:      dto.PackageAuth{Mode: "none"},
		ServerURL: "https://console.example:8181",
	}, "")
	if err != nil {
		t.Fatal(err)
	}

	if in.SkipCertCheck {
		t.Error("SkipCertCheck = true after the file changed on disk; want the cert loaded at startup")
	}
}
