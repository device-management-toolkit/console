package certificates

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"log"
	"maps"
	"math/big"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	secrets "github.com/device-management-toolkit/console/pkg/secrets/vault"
)

const testCN = "cira.test"

// fakeObjectStore is an in-memory secret store that records what was written.
type fakeObjectStore struct {
	objects map[string]map[string]string
	setErr  error
	sets    []string
	// createOnly rejects writes to a key that already exists, like a store policy that allows create but not update.
	createOnly bool
}

var errUpdateDenied = errors.New("permission denied: update not allowed")

func newFakeStore() *fakeObjectStore {
	return &fakeObjectStore{objects: map[string]map[string]string{}}
}

func (*fakeObjectStore) GetKeyValue(string) (string, error) { return "", secrets.ErrKeyNotFound }
func (*fakeObjectStore) SetKeyValue(string, string) error   { return nil }
func (*fakeObjectStore) DeleteKeyValue(string) error        { return nil }

func (f *fakeObjectStore) GetObject(key string) (map[string]string, error) {
	object, ok := f.objects[key]
	if !ok {
		return nil, fmt.Errorf("%w at path: %s", secrets.ErrSecretNotFound, key)
	}

	return maps.Clone(object), nil
}

func (f *fakeObjectStore) SetObject(key string, data map[string]string) error {
	if f.setErr != nil {
		return f.setErr
	}

	if _, exists := f.objects[key]; exists && f.createOnly {
		return errUpdateDenied
	}

	f.sets = append(f.sets, key)
	f.objects[key] = maps.Clone(data)

	return nil
}

func (f *fakeObjectStore) put(name string, cert *x509.Certificate, key *rsa.PrivateKey) {
	certPEM, keyPEM := certAndKeyToPEM(cert, key)
	f.objects["certs/"+name] = map[string]string{"cert": certPEM, "key": keyPEM}
}

func (f *fakeObjectStore) stored(t *testing.T, name string) *x509.Certificate {
	t.Helper()

	object, ok := f.objects["certs/"+name]
	require.True(t, ok, "nothing stored at certs/%s", name)

	cert, _, err := ParseCertificateFromPEM(object["cert"], object["key"])
	require.NoError(t, err)

	return cert
}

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

func TestKeySize(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, KeySize(nil))
	assert.Equal(t, 0, KeySize(&x509.Certificate{}))

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	assert.Equal(t, 0, KeySize(&x509.Certificate{PublicKey: &ecKey.PublicKey}))

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	assert.Equal(t, 2048, KeySize(&x509.Certificate{PublicKey: &rsaKey.PublicKey}))
}

func TestGenerateRootCertificate_SizeAndSignature(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	cert, _, err := GenerateRootCertificate(false, testCN, "US", "Org", true)
	require.NoError(t, err)

	assert.Equal(t, 3072, KeySize(cert), "the root size is fixed")
	assert.Equal(t, x509.SHA384WithRSA, cert.SignatureAlgorithm)
}

func TestIssueWebServerCertificate_SizesAndSignature(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)

	for _, size := range []int{2048, 3072} {
		cert, _, err := IssueWebServerCertificate(root, false, testCN, "US", "Org", size)
		require.NoError(t, err)

		assert.Equal(t, size, KeySize(cert))
		assert.Equal(t, x509.SHA384WithRSA, cert.SignatureAlgorithm)
		require.NoError(t, cert.CheckSignatureFrom(root.Cert))
	}
}

func TestIssueWebServerCertificate_UnsupportedSize(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	for _, size := range []int{0, 1024, 2049, 8192} {
		_, _, err := IssueWebServerCertificate(testRoot(t), false, testCN, "US", "Org", size)
		require.ErrorIs(t, err, ErrUnsupportedKeySize)
	}
}

func TestLeaf_FirstStartIssuesAtTheConfiguredSize(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	store := newFakeStore()

	cert, _, err := loadLeaf(store, root, false, 2048)
	require.NoError(t, err)

	assert.Equal(t, 2048, KeySize(cert), "issued at the configured size")
	assert.Equal(t, x509.SHA384WithRSA, cert.SignatureAlgorithm)
	require.NoError(t, cert.CheckSignatureFrom(root.Cert))
	assert.Equal(t, []string{"certs/webserver-" + testCN}, store.sets)
}

func TestLeaf_ReissueDisabledServesStoredLeafAndWarns(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	stored, key := testLeaf(t, 2048)
	store := newFakeStore()
	store.put("webserver-"+testCN, stored, key)

	logs := captureLog(t)

	cert, _, err := loadLeaf(store, root, false, 3072)
	require.NoError(t, err)

	assert.Equal(t, stored.Raw, cert.Raw)
	assert.Empty(t, store.sets)
	assert.Contains(t, logs.String(), "is 2048-bit but app.cira_cert_key_size is 3072-bit")
	assert.Contains(t, logs.String(), "not reissued")

	// The CIRA server reads the leaf from disk.
	certPath, keyPath := leafPaths()
	assert.FileExists(t, certPath)
	assert.FileExists(t, keyPath)
}

// A stored leaf whose size cannot be read (not RSA) is reported as "unknown size", not "0-bit".
func TestNeedsReissue_WarnsWithUnknownSizeForNonRSALeaf(t *testing.T) { //nolint:paralleltest // captures the global logger
	logs := captureLog(t)

	assert.False(t, needsReissue(&x509.Certificate{}, LeafOptions{KeySize: 3072}))
	assert.Contains(t, logs.String(), "the stored web server certificate is unknown size but app.cira_cert_key_size is 3072-bit")
	assert.NotContains(t, logs.String(), "0-bit")
}

func TestLeaf_MatchingSizeIsServedWithoutWarningOrReissue(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	stored, key := testLeaf(t, 2048)
	store := newFakeStore()
	store.put("webserver-"+testCN, stored, key)

	logs := captureLog(t)

	for _, reissue := range []bool{false, true} {
		cert, _, err := loadLeaf(store, root, reissue, 2048)
		require.NoError(t, err)
		assert.Equal(t, stored.Raw, cert.Raw)
	}

	assert.Empty(t, store.sets)
	assert.NotContains(t, logs.String(), "Warning")
	assert.NotContains(t, logs.String(), "Reissuing")
}

func TestLeaf_ReissueEnabledReplacesOnlyTheLeaf(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	tests := []struct{ from, to int }{
		{2048, 3072}, // up, for AMT 22
		{3072, 2048}, // and back down, for AMT generations that refuse 3072 or larger
	}

	for _, tc := range tests { //nolint:paralleltest // uses os.Chdir
		t.Run(fmt.Sprintf("%d to %d", tc.from, tc.to), func(t *testing.T) {
			defer setupConfigDir(t)()

			root := testRoot(t)
			stored, key := testLeaf(t, tc.from)
			store := newFakeStore()
			store.put("root", root.Cert, root.Key)
			store.put("webserver-"+testCN, stored, key)

			logs := captureLog(t)

			cert, _, err := loadLeaf(store, root, true, tc.to)
			require.NoError(t, err)

			assert.Equal(t, tc.to, KeySize(cert))
			assert.NotEqual(t, stored.Raw, cert.Raw)
			assert.Equal(t, x509.SHA384WithRSA, cert.SignatureAlgorithm)
			assert.Contains(t, logs.String(), fmt.Sprintf("%d-bit -> %d-bit", tc.from, tc.to))

			// Same root: the new leaf verifies under it and the stored root is not rewritten.
			require.NoError(t, cert.CheckSignatureFrom(root.Cert))
			assert.Equal(t, []string{"certs/webserver-" + testCN}, store.sets)
			assert.Equal(t, root.Cert.Raw, store.stored(t, "root").Raw)
			assert.Equal(t, cert.Raw, store.stored(t, "webserver-"+testCN).Raw)

			// The CIRA server reads the leaf from disk, so the files carry the new one.
			certPath, keyPath := leafPaths()
			onDisk, _, loadErr := LoadCertificateFromFile(certPath, keyPath)
			require.NoError(t, loadErr)
			assert.Equal(t, cert.Raw, onDisk.Raw)
		})
	}
}

func TestLeaf_ReissueToLargest(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	stored, key := testLeaf(t, 2048)
	store := newFakeStore()
	store.put("webserver-"+testCN, stored, key)

	cert, _, err := loadLeaf(store, root, true, 4096)
	require.NoError(t, err)

	assert.Equal(t, 4096, KeySize(cert))
	require.NoError(t, cert.CheckSignatureFrom(root.Cert))
}

func TestLeaf_ReissueFromLocalFilesOnly(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	stored, key := testLeaf(t, 2048)
	certPath, keyPath := leafPaths()
	writeFiles(t, certPath, keyPath, stored, key)

	cert, _, err := loadLeaf(nil, root, true, 3072)
	require.NoError(t, err)

	assert.Equal(t, 3072, KeySize(cert))

	onDisk, _, loadErr := LoadCertificateFromFile(certPath, keyPath)
	require.NoError(t, loadErr)
	assert.Equal(t, cert.Raw, onDisk.Raw)
}

func TestLeaf_ReissueNeedsTheMatchingRootKey(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	stored, key := testLeaf(t, 2048)
	store := newFakeStore()
	store.put("webserver-"+testCN, stored, key)

	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	_, _, err = loadLeaf(store, CertAndKeyType{Cert: root.Cert, Key: otherKey}, true, 3072)

	require.ErrorIs(t, err, ErrRootKeyMismatch)
	assert.Empty(t, store.sets)
}

// After a partial restore the loaded root pair is self-consistent but did not issue the stored leaf.
func TestLeaf_ReissueNeedsTheRootThatIssuedTheStoredLeaf(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	stored, key := testLeaf(t, 2048)

	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(3),
		Subject:               pkix.Name{CommonName: "other-root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &otherKey.PublicKey, otherKey)
	require.NoError(t, err)

	otherCert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	otherRoot := CertAndKeyType{Cert: otherCert, Key: otherKey}

	t.Run("secret store", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		store := newFakeStore()
		store.put("webserver-"+testCN, stored, key)

		_, _, err := loadLeaf(store, otherRoot, true, 3072)

		require.ErrorIs(t, err, errLeafNotFromRoot)
		assert.Empty(t, store.sets)

		certPath, _ := leafPaths()
		assert.NoFileExists(t, certPath)
	})

	t.Run("local files", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		certPath, keyPath := leafPaths()
		writeFiles(t, certPath, keyPath, stored, key)

		_, _, err := loadLeaf(nil, otherRoot, true, 3072)

		require.ErrorIs(t, err, errLeafNotFromRoot)

		onDisk, _, loadErr := LoadCertificateFromFile(certPath, keyPath)
		require.NoError(t, loadErr)
		assert.Equal(t, stored.Raw, onDisk.Raw)
	})
}

func TestLeaf_ReissueStillServesWhenTheStoreCannotBeWritten(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	// The previous leaf is in the secret store, which is read first: the next start loads it and reissues again.
	t.Run("previous leaf in the secret store", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		root := testRoot(t)
		stored, key := testLeaf(t, 2048)
		store := newFakeStore()
		store.put("webserver-"+testCN, stored, key)
		store.setErr = errors.New("vault is read-only")

		logs := captureLog(t)

		cert, _, err := loadLeaf(store, root, true, 3072)
		require.NoError(t, err)

		assert.Equal(t, 3072, KeySize(cert))
		assert.Contains(t, logs.String(), "secret store still holds the previous certificate")
		assert.Contains(t, logs.String(), "reissued again on each start")

		logs.Reset()

		next, _, err := loadLeaf(store, root, true, 3072)
		require.NoError(t, err)

		assert.Equal(t, 3072, KeySize(next))
		assert.NotEqual(t, cert.Raw, next.Raw)
		assert.Contains(t, logs.String(), "Reissuing")
	})

	// The previous leaf came from the local files, which now hold the reissued one: the next start reuses it.
	t.Run("previous leaf in the local files", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		root := testRoot(t)
		stored, key := testLeaf(t, 2048)
		certPath, keyPath := leafPaths()
		writeFiles(t, certPath, keyPath, stored, key)

		store := newFakeStore()
		store.setErr = errors.New("vault is read-only")

		logs := captureLog(t)

		cert, _, err := loadLeaf(store, root, true, 3072)
		require.NoError(t, err)

		assert.Equal(t, 3072, KeySize(cert))
		assert.Contains(t, logs.String(), "loaded from there on the next start")
		assert.NotContains(t, logs.String(), "reissued again")

		logs.Reset()

		next, _, err := loadLeaf(store, root, true, 3072)
		require.NoError(t, err)

		assert.Equal(t, cert.Raw, next.Raw)
		assert.NotContains(t, logs.String(), "Reissuing")
	})
}

// The leaf on disk must not be synced to the secret store before the reissue decision: a store that allows create
// but not update would keep the old leaf, and the store is read first on the next start.
func TestLeaf_ReissueFromLocalFilesDoesNotSyncTheOldLeafFirst(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	stored, key := testLeaf(t, 2048)
	certPath, keyPath := leafPaths()
	writeFiles(t, certPath, keyPath, stored, key)

	store := newFakeStore()
	store.createOnly = true

	cert, _, err := loadLeaf(store, root, true, 3072)
	require.NoError(t, err)

	assert.Equal(t, 3072, KeySize(cert))
	assert.Equal(t, []string{"certs/webserver-" + testCN}, store.sets)
	assert.Equal(t, cert.Raw, store.stored(t, "webserver-"+testCN).Raw)

	logs := captureLog(t)

	next, _, err := loadLeaf(store, root, true, 3072)
	require.NoError(t, err)

	assert.Equal(t, cert.Raw, next.Raw)
	assert.NotContains(t, logs.String(), "Reissuing")
}

// Without a reissue, a leaf loaded from the local files is still synced to the secret store.
func TestLeaf_LocalFilesLeafIsSyncedWhenNotReissued(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	stored, key := testLeaf(t, 3072)
	certPath, keyPath := leafPaths()
	writeFiles(t, certPath, keyPath, stored, key)

	store := newFakeStore()

	cert, _, err := loadLeaf(store, root, true, 3072)
	require.NoError(t, err)

	assert.Equal(t, stored.Raw, cert.Raw)
	assert.Equal(t, stored.Raw, store.stored(t, "webserver-"+testCN).Raw)
}

func TestLeaf_UnsupportedConfiguredSize(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	_, _, err := loadLeaf(newFakeStore(), testRoot(t), true, 1024)
	require.ErrorIs(t, err, ErrUnsupportedKeySize)
}

func TestLeaf_ReissueNeedsARoot(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	stored, key := testLeaf(t, 2048)
	store := newFakeStore()
	store.put("webserver-"+testCN, stored, key)

	_, _, err := loadLeaf(store, CertAndKeyType{}, true, 3072)

	require.ErrorIs(t, err, ErrRootKeyMismatch)
	assert.Empty(t, store.sets)
}
