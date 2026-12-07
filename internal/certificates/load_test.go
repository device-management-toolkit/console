package certificates

import (
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	secrets "github.com/device-management-toolkit/console/pkg/secrets/vault"
)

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

// --- root ---

func TestRoot_FirstStartGeneratesAndStoresTheRoot(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	store := newFakeStore()

	cert, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)
	require.NoError(t, err)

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

// symlinkOrSkip links link to target, skipping the test where symlinks need privileges (Windows).
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()

	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func TestRoot_Symlinks(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	root := testRoot(t)

	t.Run("links to valid files are loaded", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		require.NoError(t, os.MkdirAll("mounted", 0o700))
		writeFiles(t, "mounted/root_cert.pem", "mounted/root_key.pem", root.Cert, root.Key)
		symlinkOrSkip(t, "../mounted/root_cert.pem", RootCertPath)
		symlinkOrSkip(t, "../mounted/root_key.pem", RootKeyPath)

		cert, _, err := LoadOrGenerateRootCertificateWithVault(nil, false, testCN, "US", "Org", true)
		require.NoError(t, err)
		assert.Equal(t, root.Cert.Raw, cert.Raw)
	})

	// The targets are gone, e.g. the volume they live on is not mounted: that is not a first start.
	t.Run("dangling links stop startup and no root is generated", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		symlinkOrSkip(t, "../mounted/root_cert.pem", RootCertPath)
		symlinkOrSkip(t, "../mounted/root_key.pem", RootKeyPath)

		store := newFakeStore()

		_, _, err := LoadOrGenerateRootCertificateWithVault(store, false, testCN, "US", "Org", true)

		require.ErrorIs(t, err, ErrStoredCertificateUnusable)
		assert.Empty(t, store.sets, "no new root is stored")
		assert.NoFileExists(t, "mounted/root_cert.pem", "no root is written through the links")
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

	assert.True(t, cert.IsCA)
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

// --- leaf ---

func TestLeaf_FirstStartIssuesAndStoresTheLeaf(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	store := newFakeStore()

	cert, _, err := loadLeaf(store, root)
	require.NoError(t, err)

	require.NoError(t, cert.CheckSignatureFrom(root.Cert))
	assert.Equal(t, []string{"certs/webserver-" + testCN}, store.sets)

	certPath, keyPath := leafPaths()
	assert.FileExists(t, certPath)
	assert.FileExists(t, keyPath)
}

func TestLeaf_StoredLeafIsServedAndWrittenToDisk(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	stored, key := testLeaf(t, 2048)
	store := newFakeStore()
	store.put("webserver-"+testCN, stored, key)

	cert, _, err := loadLeaf(store, root)
	require.NoError(t, err)

	assert.Equal(t, stored.Raw, cert.Raw)
	assert.Empty(t, store.sets)

	// The CIRA server reads the leaf from disk.
	certPath, keyPath := leafPaths()
	onDisk, _, loadErr := LoadCertificateFromFile(certPath, keyPath)
	require.NoError(t, loadErr)
	assert.Equal(t, stored.Raw, onDisk.Raw)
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
		t.Run(tc.name, func(t *testing.T) {
			defer setupConfigDir(t)()

			store := newFakeStore()
			tc.setup(store)

			_, _, err := loadLeaf(store, root)

			require.ErrorIs(t, err, ErrStoredCertificateUnusable)
			assert.Empty(t, store.sets)

			certPath, _ := leafPaths()
			assert.NoFileExists(t, certPath)
		})
	}
}

func TestLeaf_CorruptLocalFilesStopStartup(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	require.NoError(t, os.WriteFile(certPath, []byte("garbage"), 0o600))
	require.NoError(t, os.WriteFile(keyPath, []byte("garbage"), 0o600))

	_, _, err := loadLeaf(nil, testRoot(t))
	require.ErrorIs(t, err, ErrStoredCertificateUnusable)

	content, readErr := os.ReadFile(certPath)
	require.NoError(t, readErr)
	assert.Equal(t, "garbage", string(content))
}

func TestLeaf_KeyNotMatchingCertificateStopsStartup(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	root := testRoot(t)
	stored, _ := testLeaf(t, 2048)
	_, otherKey := testLeaf(t, 3072)

	t.Run("secret store", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		store := newFakeStore()
		store.put("webserver-"+testCN, stored, otherKey)

		_, _, err := loadLeaf(store, root)

		require.ErrorIs(t, err, ErrStoredCertificateUnusable)
		require.ErrorIs(t, err, errKeyMismatch)
		assert.Empty(t, store.sets)

		certPath, _ := leafPaths()
		assert.NoFileExists(t, certPath)
	})

	t.Run("local files", func(t *testing.T) { //nolint:paralleltest // uses os.Chdir
		defer setupConfigDir(t)()

		certPath, keyPath := leafPaths()
		writeFiles(t, certPath, keyPath, stored, otherKey)

		before, readErr := os.ReadFile(certPath)
		require.NoError(t, readErr)

		store := newFakeStore()

		_, _, err := loadLeaf(store, root)

		require.ErrorIs(t, err, errKeyMismatch)
		assert.Empty(t, store.sets, "a mismatched pair must not be synced to the secret store")

		after, readErr := os.ReadFile(certPath)
		require.NoError(t, readErr)
		assert.Equal(t, before, after)
	})
}

func TestLeaf_FromTheStoreFailsWhenTheLocalFilesCannotBeWritten(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	stored, key := testLeaf(t, 2048)
	store := newFakeStore()
	store.put("webserver-"+testCN, stored, key)

	// A non-empty directory where the certificate file goes makes writing it fail.
	certPath, _ := leafPaths()
	require.NoError(t, os.MkdirAll(filepath.Join(certPath, "x"), 0o700))

	_, _, err := loadLeaf(store, testRoot(t))

	require.ErrorContains(t, err, "write web server certificate files")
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

		_, _, err := loadLeaf(store, root)
		require.NoError(t, err)

		assert.Contains(t, logs.String(), "Failed to store web server certificate in Vault")
	})
}
