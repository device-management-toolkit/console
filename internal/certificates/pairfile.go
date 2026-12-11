package certificates

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
)

const (
	// A new pair is written next to the live one under this suffix and renamed into place only once both files are
	// valid. The name is distinctive so it never collides with an operator's own copies such as root_key.pem.bak.
	stagedSuffix = ".console-staged"

	certFilePerm os.FileMode = 0o644
)

var (
	errUnrecoverableWrite = errors.New("interrupted certificate write could not be recovered")
	errStagedPairUnusable = errors.New("staged certificate and key are not a usable pair")
)

// writeCertKeyPair replaces a certificate and key file pair so that an interruption at any point leaves a pair that
// recoverInterruptedWrite can rebuild:
//
//  1. Both files are staged, synced and checked to match. The live pair is untouched.
//  2. The key is renamed into place. The staged certificate and the live key are now the complete new pair.
//  3. The certificate is renamed into place.
func writeCertKeyPair(certPath, keyPath string, certPEM, keyPEM []byte) error {
	stagedCert, stagedKey := certPath+stagedSuffix, keyPath+stagedSuffix
	dir := filepath.Dir(certPath)

	// Leftovers from an earlier interrupted write may be the only copy of half of the live pair (e.g. the key was
	// replaced and its certificate is still staged). Staging over them would destroy it, so finish that write first,
	// and stop if it cannot be finished.
	if err := recoverInterruptedWrite(certPath, keyPath); err != nil {
		return err
	}

	if err := writeSynced(stagedCert, certPEM, certFilePerm); err != nil {
		discard(stagedCert)

		return fmt.Errorf("stage certificate: %w", err)
	}

	if err := writeSynced(stagedKey, keyPEM, keyFilePerm); err != nil {
		discard(stagedCert, stagedKey)

		return fmt.Errorf("stage private key: %w", err)
	}

	if !keyPairUsable(stagedCert, stagedKey) {
		discard(stagedCert, stagedKey)

		return fmt.Errorf("%w: %s", errStagedPairUnusable, certPath)
	}

	// The staged names must survive a power loss before the live files change.
	if err := syncDir(dir); err != nil {
		discard(stagedCert, stagedKey)

		return fmt.Errorf("sync %s: %w", dir, err)
	}

	if err := os.Rename(stagedKey, keyPath); err != nil {
		discard(stagedCert, stagedKey)

		return fmt.Errorf("replace private key: %w", err)
	}

	// Without this sync the two renames may reach the disk in either order. With it, a power loss can only leave
	// the states recoverInterruptedWrite expects; it still handles the reversed order, for files written without it.
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}

	// If this fails, the staged certificate stays and the next start completes the pair.
	if err := os.Rename(stagedCert, certPath); err != nil {
		return fmt.Errorf("replace certificate: %w", err)
	}

	return syncDir(dir)
}

// recoverInterruptedWrite completes or discards a writeCertKeyPair that was cut short (crash, power loss, full disk)
// before the files are read. It does nothing when no staged file exists. Unusable staged files with no live files are
// a first write cut while staging and are discarded. If live files exist but no usable pair can be rebuilt, it returns
// an error and leaves the files for the operator: that is stored material, not a first start.
func recoverInterruptedWrite(certPath, keyPath string) error {
	stagedCert, stagedKey := certPath+stagedSuffix, keyPath+stagedSuffix

	if !anyExists(stagedCert, stagedKey) {
		return nil
	}

	switch {
	case keyPairUsable(certPath, keyPath):
		// Cut before the key was renamed: the live pair is untouched and is kept.
	case keyPairUsable(stagedCert, keyPath):
		// Cut between the two renames: the new key is live and its certificate is still staged.
		if err := installStaged(stagedCert, certPath); err != nil {
			return fmt.Errorf("%w: %w", errUnrecoverableWrite, err)
		}

		log.Printf("Recovered %s after an interrupted write", certPath)
	case keyPairUsable(certPath, stagedKey):
		// The renames reached the disk in the reverse order: the new certificate is live and its key is still staged.
		if err := installStaged(stagedKey, keyPath); err != nil {
			return fmt.Errorf("%w: %w", errUnrecoverableWrite, err)
		}

		log.Printf("Recovered %s after an interrupted write", certPath)
	case keyPairUsable(stagedCert, stagedKey):
		// First write cut before either rename: there is no live pair, so the staged one is committed. The cut may have
		// come before the staged files were synced, so, as in writeCertKeyPair, both files and their directory entries
		// are made durable before anything is renamed; otherwise a power loss could leave a live key whose certificate
		// was lost.
		if err := commitStagedFirstWrite(stagedCert, stagedKey, certPath, keyPath); err != nil {
			return fmt.Errorf("%w: %w", errUnrecoverableWrite, err)
		}

		log.Printf("Recovered %s after an interrupted first write", certPath)
	case !anyExists(certPath, keyPath):
		// First write cut while staging: nothing was ever live, so nothing depends on the half-written files. They are
		// discarded and the caller writes a fresh pair.
		log.Printf("Discarded an incomplete first write of %s; a new pair will be written", certPath)
	default:
		return fmt.Errorf("%w: %s and %s hold no usable pair, and none could be rebuilt from the %s files left behind; "+
			"check the files and remove the %s files to start again",
			errUnrecoverableWrite, certPath, keyPath, stagedSuffix, stagedSuffix)
	}

	discard(stagedCert, stagedKey)

	return syncDir(filepath.Dir(certPath))
}

// commitStagedFirstWrite installs a staged pair when no live pair exists, in the order writeCertKeyPair uses.
func commitStagedFirstWrite(stagedCert, stagedKey, certPath, keyPath string) error {
	dir := filepath.Dir(certPath)

	for _, staged := range []string{stagedKey, stagedCert} {
		if err := syncFile(staged); err != nil {
			return fmt.Errorf("sync %s: %w", staged, err)
		}
	}

	if err := syncDir(dir); err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}

	if err := os.Rename(stagedKey, keyPath); err != nil {
		return err
	}

	if err := syncDir(dir); err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}

	return os.Rename(stagedCert, certPath)
}

// installStaged makes a staged file's contents durable and renames it into place. A staged file left by an interrupted
// write may still be only in the page cache: it reads back fine, but a power loss after the rename could empty it.
func installStaged(staged, live string) error {
	if err := syncFile(staged); err != nil {
		return fmt.Errorf("sync %s: %w", staged, err)
	}

	return os.Rename(staged, live)
}

// syncFile flushes a file's contents to disk. A variable so tests can make it fail.
var syncFile = func(path string) error {
	// Write access: Windows cannot flush a handle opened read-only.
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}

	syncErr := f.Sync()
	closeErr := f.Close()

	return errors.Join(syncErr, closeErr)
}

// keyPairUsable reports whether the files hold a parseable certificate and the key that belongs to it.
func keyPairUsable(certPath, keyPath string) bool {
	_, err := tls.LoadX509KeyPair(certPath, keyPath)

	return err == nil
}

// writeSynced writes data to a new file, replacing any leftover from an earlier interruption, and syncs it.
func writeSynced(path string, data []byte, perm os.FileMode) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}

	if _, err = f.Write(data); err != nil {
		_ = f.Close()

		return err
	}

	if err = f.Sync(); err != nil {
		_ = f.Close()

		return err
	}

	return f.Close()
}

// syncDir makes created, renamed and removed directory entries durable. Windows cannot sync a directory handle;
// NTFS journals the rename itself.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}

	d, err := os.Open(dir)
	if err != nil {
		return err
	}

	syncErr := d.Sync()
	closeErr := d.Close()

	return errors.Join(syncErr, closeErr)
}

func discard(paths ...string) {
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

func anyExists(paths ...string) bool {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}

	return false
}
