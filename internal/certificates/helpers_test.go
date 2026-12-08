package certificates

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"log"
	"math/big"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"
)

const testCN = "cira.test"

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()

	var buf bytes.Buffer

	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	return &buf
}

var (
	fixtureMu     sync.Mutex
	fixtureRoot   *CertAndKeyType
	fixtureLeaves = map[int]*x509.Certificate{}
	fixtureKeys   = map[int]*rsa.PrivateKey{}
)

// testRoot returns a 3072-bit, SHA-384 root shared by every test, since generating one is slow.
func testRoot(t *testing.T) CertAndKeyType {
	t.Helper()

	fixtureMu.Lock()
	defer fixtureMu.Unlock()

	if fixtureRoot != nil {
		return *fixtureRoot
	}

	key, err := rsa.GenerateKey(rand.Reader, 3072)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SignatureAlgorithm:    x509.SHA384WithRSA,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	fixtureRoot = &CertAndKeyType{Cert: cert, Key: key}

	return *fixtureRoot
}

// testLeaf returns a leaf of the given size issued under the shared root, cached per size.
func testLeaf(t *testing.T, size int) (*x509.Certificate, *rsa.PrivateKey) {
	t.Helper()

	root := testRoot(t)

	fixtureMu.Lock()
	defer fixtureMu.Unlock()

	if cert, ok := fixtureLeaves[size]; ok {
		return cert, fixtureKeys[size]
	}

	key, err := rsa.GenerateKey(rand.Reader, size)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:       big.NewInt(2),
		Subject:            pkix.Name{CommonName: testCN},
		NotBefore:          time.Now().Add(-time.Hour),
		NotAfter:           time.Now().Add(24 * time.Hour),
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm: x509.SHA384WithRSA,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, root.Cert, &key.PublicKey, root.Key)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	fixtureLeaves[size], fixtureKeys[size] = cert, key

	return cert, key
}

func writeFiles(t *testing.T, certPath, keyPath string, cert *x509.Certificate, key *rsa.PrivateKey) {
	t.Helper()

	certPEM, keyPEM := certAndKeyToPEM(cert, key)
	require.NoError(t, os.WriteFile(certPath, []byte(certPEM), 0o600))
	require.NoError(t, os.WriteFile(keyPath, []byte(keyPEM), 0o600))
}

func leafPaths() (certPath, keyPath string) {
	return "config/" + testCN + "_cert.pem", "config/" + testCN + "_key.pem"
}

// loadLeaf loads or issues the CIRA server certificate for testCN under root, at the given size.
func loadLeaf(store security.Storager, root CertAndKeyType, reissue bool, size int) (*x509.Certificate, *rsa.PrivateKey, error) {
	return LoadOrGenerateWebServerCertificateWithVault(store, root, false, testCN, "US", "Org", LeafOptions{KeySize: size, ReissueEnabled: reissue})
}
