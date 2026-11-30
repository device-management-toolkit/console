package certificates

import (
	"crypto/rsa"
	"crypto/x509"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertNoLeftovers(t *testing.T, certPath, keyPath string) {
	t.Helper()

	assert.NoFileExists(t, certPath+stagedSuffix)
	assert.NoFileExists(t, keyPath+stagedSuffix)
}

// assertLivePair checks that the live files are a matching pair holding want.
func assertLivePair(t *testing.T, certPath, keyPath string, want *x509.Certificate) {
	t.Helper()

	require.True(t, keyPairUsable(certPath, keyPath), "live certificate and key must match")

	got, _, err := LoadCertificateFromFile(certPath, keyPath)
	require.NoError(t, err)
	assert.Equal(t, want.Raw, got.Raw)
}

// assertOwnerOnly checks that a private key file is readable by its owner only. Windows file modes do not carry POSIX
// owner/group bits (Go reports every writable file as 0666 there), so the permission check is skipped on Windows.
func assertOwnerOnly(t *testing.T, path, msg string) {
	t.Helper()

	info, err := os.Stat(path)
	require.NoError(t, err)

	if runtime.GOOS == "windows" {
		return
	}

	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), msg)
}

func pemBytes(cert *x509.Certificate, key *rsa.PrivateKey) (certPEM, keyPEM []byte) {
	c, k := certAndKeyToPEM(cert, key)

	return []byte(c), []byte(k)
}

func TestWriteCertKeyPair_ReplacesTheLivePairAndLeavesNothingBehind(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	oldCert, oldKey := testLeaf(t, 2048)
	newCert, newKey := testLeaf(t, 3072)

	writeFiles(t, certPath, keyPath, oldCert, oldKey)

	certPEM, keyPEM := pemBytes(newCert, newKey)
	require.NoError(t, writeCertKeyPair(certPath, keyPath, certPEM, keyPEM))

	assertLivePair(t, certPath, keyPath, newCert)
	assertNoLeftovers(t, certPath, keyPath)

	assertOwnerOnly(t, keyPath, "the private key must stay owner-only")
}

func TestWriteCertKeyPair_FirstWrite(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	cert, key := testLeaf(t, 2048)

	certPEM, keyPEM := pemBytes(cert, key)
	require.NoError(t, writeCertKeyPair(certPath, keyPath, certPEM, keyPEM))

	assertLivePair(t, certPath, keyPath, cert)
	assertNoLeftovers(t, certPath, keyPath)
}

func TestWriteCertKeyPair_RejectsAMismatchedPairBeforeTouchingTheLiveOne(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	oldCert, oldKey := testLeaf(t, 2048)
	newCert, _ := testLeaf(t, 3072)

	writeFiles(t, certPath, keyPath, oldCert, oldKey)

	// The new certificate with the old key is not a pair.
	certPEM, keyPEM := pemBytes(newCert, oldKey)
	err := writeCertKeyPair(certPath, keyPath, certPEM, keyPEM)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a usable pair")
	assertLivePair(t, certPath, keyPath, oldCert)
	assertNoLeftovers(t, certPath, keyPath)
}

func TestWriteCertKeyPair_FailureStagingTheKeyLeavesTheLivePairWorking(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	oldCert, oldKey := testLeaf(t, 2048)
	newCert, newKey := testLeaf(t, 3072)

	writeFiles(t, certPath, keyPath, oldCert, oldKey)

	// A non-empty directory where the staged key goes makes the second write fail, after the certificate was staged.
	blocker := keyPath + stagedSuffix
	require.NoError(t, os.MkdirAll(filepath.Join(blocker, "x"), 0o700))

	certPEM, keyPEM := pemBytes(newCert, newKey)
	err := writeCertKeyPair(certPath, keyPath, certPEM, keyPEM)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "stage private key")
	assertLivePair(t, certPath, keyPath, oldCert)
	assert.NoFileExists(t, certPath+stagedSuffix, "the staged certificate must not be left behind")
}

func TestWriteCertKeyPair_LeavesOperatorBackupsAlone(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	oldCert, oldKey := testLeaf(t, 2048)
	newCert, newKey := testLeaf(t, 3072)

	writeFiles(t, certPath, keyPath, oldCert, oldKey)
	writeFiles(t, certPath+".bak", keyPath+".bak", oldCert, oldKey)
	writeFiles(t, certPath+".new", keyPath+".new", oldCert, oldKey)

	certPEM, keyPEM := pemBytes(newCert, newKey)
	require.NoError(t, writeCertKeyPair(certPath, keyPath, certPEM, keyPEM))

	_, _, err := loadLeaf(nil, testRoot(t), false, 3072)
	require.NoError(t, err)

	assertLivePair(t, certPath+".bak", keyPath+".bak", oldCert)
	assertLivePair(t, certPath+".new", keyPath+".new", oldCert)
}

// --- recovery on the next start ---

func TestRecovery_FinishesASwapCutBetweenTheKeyAndTheCertificate(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	certPath, keyPath := leafPaths()
	oldCert, _ := testLeaf(t, 2048)
	newCert, newKey := testLeaf(t, 3072)

	// The new key is live but the certificate is still the old one; the new certificate is staged.
	writeFiles(t, certPath, keyPath, oldCert, newKey)

	newCertPEM, _ := pemBytes(newCert, newKey)
	require.NoError(t, os.WriteFile(certPath+stagedSuffix, newCertPEM, 0o600))
	require.False(t, keyPairUsable(certPath, keyPath), "the interrupted state must really be a broken pair")

	logs := captureLog(t)

	cert, _, err := loadLeaf(nil, root, false, 3072)
	require.NoError(t, err)

	assert.Equal(t, newCert.Raw, cert.Raw)
	assertLivePair(t, certPath, keyPath, newCert)
	assertNoLeftovers(t, certPath, keyPath)
	assert.Contains(t, logs.String(), "Recovered")
}

// Only the certificate rename reached the disk, as can happen when the two renames are persisted out of order.
func TestRecovery_FinishesASwapWhoseCertificateRenamePersistedFirst(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	certPath, keyPath := leafPaths()
	_, oldKey := testLeaf(t, 2048)
	newCert, newKey := testLeaf(t, 3072)

	// The new certificate is live but the key is still the old one; the new key is staged.
	writeFiles(t, certPath, keyPath, newCert, oldKey)

	_, newKeyPEM := pemBytes(newCert, newKey)
	require.NoError(t, os.WriteFile(keyPath+stagedSuffix, newKeyPEM, 0o600))
	require.False(t, keyPairUsable(certPath, keyPath), "the interrupted state must really be a broken pair")

	logs := captureLog(t)

	cert, _, err := loadLeaf(nil, root, false, 3072)
	require.NoError(t, err)

	assert.Equal(t, newCert.Raw, cert.Raw)
	assertLivePair(t, certPath, keyPath, newCert)
	assertNoLeftovers(t, certPath, keyPath)
	assert.Contains(t, logs.String(), "Recovered")

	assertOwnerOnly(t, keyPath, "the recovered key must stay owner-only")
}

func TestRecovery_KeepsTheLivePairWhenTheNewOneWasNeverCommitted(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	certPath, keyPath := leafPaths()
	oldCert, oldKey := testLeaf(t, 2048)
	newCert, newKey := testLeaf(t, 3072)

	writeFiles(t, certPath, keyPath, oldCert, oldKey)
	writeFiles(t, certPath+stagedSuffix, keyPath+stagedSuffix, newCert, newKey)

	cert, _, err := loadLeaf(nil, root, false, 2048)
	require.NoError(t, err)

	assert.Equal(t, oldCert.Raw, cert.Raw)
	assertLivePair(t, certPath, keyPath, oldCert)
	assertNoLeftovers(t, certPath, keyPath)
}

func TestRecovery_CommitsAStagedPairWhenNothingWasCommittedYet(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	certPath, keyPath := leafPaths()
	staged, stagedKey := testLeaf(t, 2048)

	// A first start was cut after staging: no live files exist yet.
	writeFiles(t, certPath+stagedSuffix, keyPath+stagedSuffix, staged, stagedKey)

	cert, _, err := loadLeaf(nil, root, false, 2048)
	require.NoError(t, err)

	assert.Equal(t, staged.Raw, cert.Raw)
	assertLivePair(t, certPath, keyPath, staged)
	assertNoLeftovers(t, certPath, keyPath)
}

func TestRecovery_AlsoCoversTheRootFiles(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)

	// A first start cut after the root was staged but before it was committed.
	writeFiles(t, RootCertPath+stagedSuffix, RootKeyPath+stagedSuffix, root.Cert, root.Key)

	cert, _, err := LoadOrGenerateRootCertificateWithVault(nil, false, testCN, "US", "Org", true)
	require.NoError(t, err)

	assert.Equal(t, root.Cert.Raw, cert.Raw, "the staged root is adopted, not replaced by a new one")
	assertLivePair(t, RootCertPath, RootKeyPath, root.Cert)
	assertNoLeftovers(t, RootCertPath, RootKeyPath)
}

func TestRecovery_StopsStartupWhenNothingUsableRemains(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()

	for _, p := range []string{certPath, keyPath, certPath + stagedSuffix, keyPath + stagedSuffix} {
		require.NoError(t, os.WriteFile(p, []byte("garbage"), 0o600))
	}

	_, _, err := loadLeaf(nil, testRoot(t), false, 2048)

	require.ErrorIs(t, err, ErrStoredCertificateUnusable)
	assert.FileExists(t, certPath+stagedSuffix, "leftovers stay for the operator when nothing could be recovered")
}

func TestRecovery_UnusableLeftoversWithNoLiveFilesAreNotAFirstStart(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	tests := []struct {
		name  string
		files func(certPath, keyPath string) []string
	}{
		{"staged pair", func(c, k string) []string { return []string{c + stagedSuffix, k + stagedSuffix} }},
		{"a single staged file", func(c, _ string) []string { return []string{c + stagedSuffix} }},
	}

	for _, tc := range tests { //nolint:paralleltest // uses os.Chdir
		t.Run(tc.name, func(t *testing.T) {
			defer setupConfigDir(t)()

			leftovers := tc.files(RootCertPath, RootKeyPath)
			for _, p := range leftovers {
				require.NoError(t, os.WriteFile(p, []byte("garbage"), 0o600))
			}

			// Neither live file exists, so without the check this would look like an empty installation.
			cert, key, err := LoadOrGenerateRootCertificateWithVault(nil, false, testCN, "US", "Org", true)

			require.ErrorIs(t, err, ErrStoredCertificateUnusable)
			assert.Nil(t, cert)
			assert.Nil(t, key)
			assert.NoFileExists(t, RootCertPath, "a replacement root must not be generated")
			assert.NoFileExists(t, RootKeyPath, "a replacement root key must not be generated")

			for _, p := range leftovers {
				assert.FileExists(t, p, "leftovers stay for the operator")
			}
		})
	}
}

// --- local-only reissue cut short ---

func TestReissue_FailureBetweenWritesKeepsTheOldLeafAndTheNextStartSucceeds(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	root := testRoot(t)
	certPath, keyPath := leafPaths()
	oldCert, oldKey := testLeaf(t, 2048)

	writeFiles(t, certPath, keyPath, oldCert, oldKey)

	// The reissue stages the certificate and then fails writing the key.
	blocker := keyPath + stagedSuffix
	require.NoError(t, os.MkdirAll(filepath.Join(blocker, "x"), 0o700))

	_, _, err := loadLeaf(nil, root, true, 3072)
	require.Error(t, err)

	// The only working pair is intact, so CIRA is not left without a certificate.
	assertLivePair(t, certPath, keyPath, oldCert)

	// Once the cause is gone, the next start reissues normally.
	require.NoError(t, os.RemoveAll(blocker))

	cert, _, err := loadLeaf(nil, root, true, 3072)
	require.NoError(t, err)

	assert.Equal(t, 3072, KeySize(cert))
	assertLivePair(t, certPath, keyPath, cert)
	assertNoLeftovers(t, certPath, keyPath)
}

func TestFreshRootFilesAreWrittenAsAMatchingPairWithNoLeftovers(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	cert, _, err := GenerateRootCertificate(false, "test-root", "US", "TestOrg", false)
	require.NoError(t, err)

	assertLivePair(t, RootCertPath, RootKeyPath, cert)
	assertNoLeftovers(t, RootCertPath, RootKeyPath)
}

// blockPath puts a non-empty directory at path, so creating, replacing or renaming onto it fails.
func blockPath(t *testing.T, path string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Join(path, "x"), 0o700))
}

func TestWriteCertKeyPair_FailureStagingTheCertificateLeavesTheLivePairWorking(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	oldCert, oldKey := testLeaf(t, 2048)
	newCert, newKey := testLeaf(t, 3072)

	writeFiles(t, certPath, keyPath, oldCert, oldKey)
	blockPath(t, certPath+stagedSuffix)

	certPEM, keyPEM := pemBytes(newCert, newKey)
	err := writeCertKeyPair(certPath, keyPath, certPEM, keyPEM)

	require.ErrorContains(t, err, "stage certificate")
	assertLivePair(t, certPath, keyPath, oldCert)
}

func TestWriteCertKeyPair_FailureReplacingTheKeyLeavesTheLivePairWorking(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	newCert, newKey := testLeaf(t, 3072)

	// No live pair yet, and the key path cannot be replaced.
	blockPath(t, keyPath)

	certPEM, keyPEM := pemBytes(newCert, newKey)
	err := writeCertKeyPair(certPath, keyPath, certPEM, keyPEM)

	require.ErrorContains(t, err, "replace private key")
	assert.NoFileExists(t, certPath, "the certificate must not be installed without its key")
	assertNoLeftovers(t, certPath, keyPath)
}

func TestWriteCertKeyPair_FailureReplacingTheCertificateIsCompletedOnTheNextStart(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	newCert, newKey := testLeaf(t, 3072)

	// The key is replaced, then the certificate rename fails: the new key is live and its certificate is staged.
	blockPath(t, certPath)

	certPEM, keyPEM := pemBytes(newCert, newKey)
	err := writeCertKeyPair(certPath, keyPath, certPEM, keyPEM)

	require.ErrorContains(t, err, "replace certificate")
	assert.FileExists(t, certPath+stagedSuffix, "the staged certificate is kept for recovery")

	// Once the cause is gone, the next start finishes the pair.
	require.NoError(t, os.RemoveAll(certPath))

	cert, _, err := loadLeaf(nil, testRoot(t), false, 3072)
	require.NoError(t, err)

	assert.Equal(t, newCert.Raw, cert.Raw)
	assertLivePair(t, certPath, keyPath, newCert)
	assertNoLeftovers(t, certPath, keyPath)
}

func TestRecovery_StopsStartupWhenTheStagedCertificateCannotBeInstalled(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	defer setupConfigDir(t)()

	certPath, keyPath := leafPaths()
	newCert, newKey := testLeaf(t, 3072)

	// State between the two renames, but the live certificate path cannot be replaced.
	newCertPEM, newKeyPEM := pemBytes(newCert, newKey)
	require.NoError(t, os.WriteFile(certPath+stagedSuffix, newCertPEM, 0o600))
	require.NoError(t, os.WriteFile(keyPath, newKeyPEM, 0o600))
	blockPath(t, certPath)

	require.ErrorIs(t, recoverInterruptedWrite(certPath, keyPath), errUnrecoverableWrite)
	assert.FileExists(t, certPath+stagedSuffix, "leftovers stay for the operator")
}

func TestRecovery_StopsStartupWhenAStagedFirstWriteCannotBeInstalled(t *testing.T) { //nolint:paralleltest // uses os.Chdir
	cert, key := testLeaf(t, 2048)

	for _, blocked := range []string{"key", "certificate"} { //nolint:paralleltest // uses os.Chdir
		t.Run(blocked, func(t *testing.T) {
			defer setupConfigDir(t)()

			certPath, keyPath := leafPaths()
			writeFiles(t, certPath+stagedSuffix, keyPath+stagedSuffix, cert, key)

			if blocked == "key" {
				blockPath(t, keyPath)
			} else {
				blockPath(t, certPath)
			}

			require.ErrorIs(t, recoverInterruptedWrite(certPath, keyPath), errUnrecoverableWrite)
			assert.FileExists(t, certPath+stagedSuffix, "leftovers stay for the operator")
		})
	}
}

func TestSyncDir_ReportsAMissingDirectory(t *testing.T) {
	t.Parallel()

	require.NoError(t, syncDir(t.TempDir()))

	// syncDir is a no-op on Windows, so it never reports a missing directory there.
	if runtime.GOOS != "windows" {
		require.Error(t, syncDir(filepath.Join(t.TempDir(), "missing")))
	}
}
