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
	"path/filepath"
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
	getErr  error
	getErrs map[string]error
	setErr  error
	sets    []string
}

func newFakeStore() *fakeObjectStore {
	return &fakeObjectStore{objects: map[string]map[string]string{}}
}

func (*fakeObjectStore) GetKeyValue(string) (string, error) { return "", secrets.ErrKeyNotFound }
func (*fakeObjectStore) SetKeyValue(string, string) error   { return nil }
func (*fakeObjectStore) DeleteKeyValue(string) error        { return nil }

func (f *fakeObjectStore) GetObject(key string) (map[string]string, error) {
	if err, ok := f.getErrs[key]; ok {
		return nil, err
	}

	if f.getErr != nil {
		return nil, f.getErr
	}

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

// --- root ---

func TestRoot_FirstStartGeneratesFixedSizeSHA384Root(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	store := newFakeStore()

	cert, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)
	require.NoError(t, err)

	assert.Equal(t, 3072, KeySize(cert))
	assert.Equal(t, x509.SHA384WithRSA, cert.SignatureAlgorithm)
	assert.True(t, cert.IsCA)
	assert.Equal(t, []string{"certs/root", "certs/initialized"}, store.sets)
	assert.FileExists(t, RootCertPath)
	assert.FileExists(t, RootKeyPath)
	assert.FileExists(t, initializedMarkerPath)
	assert.Equal(t, cert.Raw, store.stored(t, "root").Raw)
}

func TestRoot_StoredRootIsReusedNeverRegenerated(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	store := newFakeStore()
	store.put("root", root.Cert, root.Key)

	cert, key, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)
	require.NoError(t, err)

	assert.Equal(t, root.Cert.Raw, cert.Raw)
	assert.True(t, root.Key.Equal(key))
	assert.Equal(t, []string{"certs/initialized"}, store.sets, "only the marker is added to an existing install")
	assert.FileExists(t, initializedMarkerPath)
	assert.NoFileExists(t, RootCertPath)
}

func TestRoot_UnusableStoredRootStopsStartup(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	root := testRoot(t)
	certPEM, keyPEM := certAndKeyToPEM(root.Cert, root.Key)

	tests := []struct {
		name  string
		setup func(*fakeObjectStore)
	}{
		{"corrupt certificate", func(s *fakeObjectStore) {
			s.objects["certs/root"] = map[string]string{"cert": "garbage", "key": keyPEM}
		}},
		{"corrupt key", func(s *fakeObjectStore) {
			s.objects["certs/root"] = map[string]string{"cert": certPEM, "key": "garbage"}
		}},
		{"missing key field", func(s *fakeObjectStore) {
			s.objects["certs/root"] = map[string]string{"cert": certPEM}
		}},
		{"read failure", func(s *fakeObjectStore) {
			s.getErr = errors.New("connection refused")
		}},
		{"soft-deleted secret", func(s *fakeObjectStore) {
			s.getErr = fmt.Errorf("%w at secret/data/console/certs/root", secrets.ErrUnexpectedDataFormat)
		}},
	}

	for _, tc := range tests { //nolint:paralleltest // uses os.Chdir
		t.Run(tc.name, func(t *testing.T) {
			defer setupConfigDir(t)()

			// Valid local files must not rescue a store that cannot be read.
			writeFiles(t, RootCertPath, RootKeyPath, root.Cert, root.Key)

			store := newFakeStore()
			tc.setup(store)

			cert, key, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)

			require.ErrorIs(t, err, ErrStoredCertificateUnusable)
			assert.Contains(t, err.Error(), "will not generate a replacement")
			assert.Nil(t, cert)
			assert.Nil(t, key)
			assert.Empty(t, store.sets)
		})
	}
}

func TestRoot_LocalFilesOnly(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	root := testRoot(t)

	t.Run("existing files are loaded", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		writeFiles(t, RootCertPath, RootKeyPath, root.Cert, root.Key)

		cert, _, err := LoadOrGenerateRootCertificateWithVault(nil, false, testCN, "US", "Org", true)
		require.NoError(t, err)
		assert.Equal(t, root.Cert.Raw, cert.Raw)
	})

	t.Run("corrupt files stop startup and are left untouched", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		require.NoError(t, os.WriteFile(RootCertPath, []byte("garbage"), 0o600))
		require.NoError(t, os.WriteFile(RootKeyPath, []byte("garbage"), 0o600))

		_, _, err := LoadOrGenerateRootCertificateWithVault(nil, false, testCN, "US", "Org", true)
		require.ErrorIs(t, err, ErrStoredCertificateUnusable)

		content, readErr := os.ReadFile(RootCertPath)
		require.NoError(t, readErr)
		assert.Equal(t, "garbage", string(content))
	})

	t.Run("only one of the two files stops startup", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		certPEM, _ := certAndKeyToPEM(root.Cert, root.Key)
		require.NoError(t, os.WriteFile(RootCertPath, []byte(certPEM), 0o600))

		_, _, err := LoadOrGenerateRootCertificateWithVault(nil, false, testCN, "US", "Org", true)
		require.ErrorIs(t, err, ErrStoredCertificateUnusable)
		assert.NoFileExists(t, RootKeyPath)
	})
}

func TestRoot_SecretAbsentAdoptsLocalFiles(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	root := testRoot(t)

	t.Run("valid files are adopted and synced", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		writeFiles(t, RootCertPath, RootKeyPath, root.Cert, root.Key)

		store := newFakeStore()

		cert, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)
		require.NoError(t, err)
		assert.Equal(t, root.Cert.Raw, cert.Raw)
		assert.Equal(t, []string{"certs/root", "certs/initialized"}, store.sets)
	})

	t.Run("corrupt files stop startup", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		require.NoError(t, os.WriteFile(RootCertPath, []byte("garbage"), 0o600))
		require.NoError(t, os.WriteFile(RootKeyPath, []byte("garbage"), 0o600))

		store := newFakeStore()

		_, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)
		require.ErrorIs(t, err, ErrStoredCertificateUnusable)
		assert.Empty(t, store.sets)
	})
}

// --- leaf ---

func TestLeaf_FreshStartIssuesLeafAtConfiguredSize(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	store := newFakeStore()

	cert, _, err := loadLeaf(store, root, false, 2048)
	require.NoError(t, err)

	assert.Equal(t, 2048, KeySize(cert))
	assert.Equal(t, x509.SHA384WithRSA, cert.SignatureAlgorithm)
	require.NoError(t, cert.CheckSignatureFrom(root.Cert))
	assert.Equal(t, []string{"certs/webserver-" + testCN}, store.sets)

	certPath, keyPath := leafPaths()
	assert.FileExists(t, certPath)
	assert.FileExists(t, keyPath)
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
	assert.Contains(t, logs.String(), "is 2048-bit but app.mps_cert_key_size is 3072-bit")
	assert.Contains(t, logs.String(), "not reissued")

	// The CIRA server reads the leaf from disk.
	certPath, keyPath := leafPaths()
	assert.FileExists(t, certPath)
	assert.FileExists(t, keyPath)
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

		require.ErrorIs(t, err, ErrStoredCertificateUnusable)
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
	assert.Contains(t, logs.String(), "served for this run only")
}

func TestLeaf_UnusableStoredLeafStopsStartup(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	root := testRoot(t)
	stored, key := testLeaf(t, 2048)
	_, keyPEM := certAndKeyToPEM(stored, key)

	tests := []struct {
		name  string
		setup func(*fakeObjectStore)
	}{
		{"corrupt certificate", func(s *fakeObjectStore) {
			s.objects["certs/webserver-"+testCN] = map[string]string{"cert": "garbage", "key": keyPEM}
		}},
		{"read failure", func(s *fakeObjectStore) {
			s.getErr = errors.New("permission denied")
		}},
	}

	for _, tc := range tests { //nolint:paralleltest // uses os.Chdir
		for _, reissue := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s reissue=%t", tc.name, reissue), func(t *testing.T) {
				defer setupConfigDir(t)()

				store := newFakeStore()
				tc.setup(store)

				_, _, err := loadLeaf(store, root, reissue, 3072)

				require.ErrorIs(t, err, ErrStoredCertificateUnusable)
				assert.Empty(t, store.sets)

				certPath, _ := leafPaths()
				assert.NoFileExists(t, certPath)
			})
		}
	}
}

func TestLeaf_CorruptLocalFilesStopStartup(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	require.NoError(t, os.WriteFile(certPath, []byte("garbage"), 0o600))
	require.NoError(t, os.WriteFile(keyPath, []byte("garbage"), 0o600))

	_, _, err := loadLeaf(nil, testRoot(t), true, 3072)
	require.ErrorIs(t, err, ErrStoredCertificateUnusable)

	content, readErr := os.ReadFile(certPath)
	require.NoError(t, readErr)
	assert.Equal(t, "garbage", string(content))
}

func TestLeaf_KeyNotMatchingCertificateStopsStartup(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	root := testRoot(t)
	stored, _ := testLeaf(t, 2048)
	_, otherKey := testLeaf(t, 3072)

	for _, reissue := range []bool{false, true} { //nolint:paralleltest // uses os.Chdir
		t.Run(fmt.Sprintf("secret store reissue=%t", reissue), func(t *testing.T) {
			defer setupConfigDir(t)()

			store := newFakeStore()
			store.put("webserver-"+testCN, stored, otherKey)

			_, _, err := loadLeaf(store, root, reissue, 3072)

			require.ErrorIs(t, err, ErrStoredCertificateUnusable)
			require.ErrorIs(t, err, errKeyMismatch)
			assert.Empty(t, store.sets)

			certPath, _ := leafPaths()
			assert.NoFileExists(t, certPath)
		})

		t.Run(fmt.Sprintf("local files reissue=%t", reissue), func(t *testing.T) {
			defer setupConfigDir(t)()

			certPath, keyPath := leafPaths()
			writeFiles(t, certPath, keyPath, stored, otherKey)

			before, readErr := os.ReadFile(certPath)
			require.NoError(t, readErr)

			store := newFakeStore()

			_, _, err := loadLeaf(store, root, reissue, 3072)

			require.ErrorIs(t, err, errKeyMismatch)
			assert.Empty(t, store.sets, "a mismatched pair must not be synced to the secret store")

			after, readErr := os.ReadFile(certPath)
			require.NoError(t, readErr)
			assert.Equal(t, before, after)
		})
	}
}

func TestRoot_KeyNotMatchingCertificateStopsStartup(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	_, otherKey := testLeaf(t, 3072)

	store := newFakeStore()
	store.put("root", root.Cert, otherKey)

	cert, key, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)

	require.ErrorIs(t, err, errKeyMismatch)
	assert.Nil(t, cert)
	assert.Nil(t, key)
	assert.Empty(t, store.sets)
}

func TestLeaf_UnsupportedConfiguredSize(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	_, _, err := loadLeaf(newFakeStore(), testRoot(t), true, 1024)
	require.ErrorIs(t, err, ErrUnsupportedKeySize)
}

// --- the root is never regenerated ---

func TestRoot_MissingRootWithAStoredLeafIsNotAFirstStart(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	leaf, key := testLeaf(t, 2048)

	t.Run("leaf in the secret store", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		store := newFakeStore()
		store.put("webserver-"+testCN, leaf, key)

		_, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)

		require.ErrorIs(t, err, ErrStoredCertificateUnusable)
		require.ErrorIs(t, err, errRootMissing)
		assert.Empty(t, store.sets, "no new root is stored")
		assert.NoFileExists(t, RootCertPath)
	})

	t.Run("leaf in local files", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		certPath, keyPath := leafPaths()
		writeFiles(t, certPath, keyPath, leaf, key)

		_, _, err := LoadOrGenerateRootCertificateWithVault(nil, false, testCN, "US", "Org", true)

		require.ErrorIs(t, err, errRootMissing)
		assert.NoFileExists(t, RootCertPath)
	})
}

func TestRoot_MissingRootWithTheMarkerIsNotAFirstStart(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	// The only leaf on record belongs to an earlier common name, so the leaf check alone cannot see it.
	leaf, key := testLeaf(t, 2048)

	t.Run("marker in the secret store", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		store := newFakeStore()
		store.put("webserver-10.0.0.1", leaf, key)
		store.objects["certs/"+initializedStoreName] = map[string]string{"root_created": "true"}

		_, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)

		require.ErrorIs(t, err, ErrStoredCertificateUnusable)
		require.ErrorIs(t, err, errRootMissing)
		assert.Empty(t, store.sets, "no new root is stored")
		assert.NoFileExists(t, RootCertPath)
	})

	t.Run("marker in a local file", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		require.NoError(t, os.WriteFile(initializedMarkerPath, []byte("root created\n"), 0o600))

		_, _, err := LoadOrGenerateRootCertificateWithVault(nil, false, testCN, "US", "Org", true)

		require.ErrorIs(t, err, errRootMissing)
		assert.NoFileExists(t, RootCertPath)
	})
}

func TestRoot_MarkerReadFailureStopsAFirstStart(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	store := newFakeStore()
	store.getErrs = map[string]error{
		"certs/" + initializedStoreName: fmt.Errorf("%w at secret/data/console/certs/initialized", secrets.ErrUnexpectedDataFormat),
	}

	_, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)

	require.ErrorIs(t, err, ErrStoredCertificateUnusable)
	assert.Empty(t, store.sets)
	assert.NoFileExists(t, RootCertPath, "no root is generated")
}

func TestRoot_MarkerWriteFailureIsAWarningOnly(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	store := newFakeStore()
	store.setErr = errors.New("vault is read-only")
	logs := captureLog(t)

	cert, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)
	require.NoError(t, err)

	assert.Equal(t, 3072, KeySize(cert))
	assert.Contains(t, logs.String(), "Failed to store the CIRA initialization marker in the secret store")
	assert.FileExists(t, initializedMarkerPath)
}

func TestRoot_UnusableStoredLeafStopsAFirstStart(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	require.NoError(t, os.WriteFile(certPath, []byte("garbage"), 0o600))
	require.NoError(t, os.WriteFile(keyPath, []byte("garbage"), 0o600))

	_, _, err := LoadOrGenerateRootCertificateWithVault(nil, false, testCN, "US", "Org", true)

	require.ErrorIs(t, err, ErrStoredCertificateUnusable)
	assert.NoFileExists(t, RootCertPath, "no root is generated")
}

func TestStoreWriteFailuresAreWarningsOnly(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	root := testRoot(t)

	t.Run("adopting local files", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		writeFiles(t, RootCertPath, RootKeyPath, root.Cert, root.Key)

		store := newFakeStore()
		store.setErr = errors.New("vault is read-only")
		logs := captureLog(t)

		cert, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)
		require.NoError(t, err)

		assert.Equal(t, root.Cert.Raw, cert.Raw)
		assert.Contains(t, logs.String(), "Failed to sync CIRA root certificate to the secret store")
	})

	t.Run("issuing the first leaf", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		store := newFakeStore()
		store.setErr = errors.New("vault is read-only")
		logs := captureLog(t)

		cert, _, err := loadLeaf(store, root, false, 2048)
		require.NoError(t, err)

		assert.Equal(t, 2048, KeySize(cert))
		assert.Contains(t, logs.String(), "Failed to store web server certificate in Vault")
	})
}

func TestLeaf_FromTheStoreFailsWhenTheLocalFilesCannotBeWritten(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	stored, key := testLeaf(t, 2048)
	store := newFakeStore()
	store.put("webserver-"+testCN, stored, key)

	certPath, _ := leafPaths()
	require.NoError(t, os.MkdirAll(filepath.Join(certPath+stagedSuffix, "x"), 0o700))

	_, _, err := loadLeaf(store, testRoot(t), false, 2048)

	require.ErrorContains(t, err, "write web server certificate files")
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
