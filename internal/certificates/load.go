package certificates

import (
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	secrets "github.com/device-management-toolkit/console/pkg/secrets/vault"
)

const (
	rootCertName        = "root"
	webServerNamePrefix = "webserver-"
)

var (
	errIncompleteFiles = errors.New("the certificate or key file is missing")
	errRootMissing     = errors.New("the root is missing but a server certificate exists")
	errKeyMismatch     = errors.New("the private key does not belong to the certificate")
)

// certSource records where a stored certificate pair was read from.
type certSource int

const (
	sourceNone certSource = iota
	sourceStore
	sourceFiles
)

// storedCert locates one certificate pair in the secret store and on disk.
type storedCert struct {
	label    string
	name     string
	certPath string
	keyPath  string
}

func webServerStoredCert(commonName string) storedCert {
	return storedCert{
		label:    "CIRA server certificate",
		name:     webServerNamePrefix + commonName,
		certPath: "config/" + commonName + "_cert.pem",
		keyPath:  "config/" + commonName + "_key.pem",
	}
}

func rootStoredCert() storedCert {
	return storedCert{label: "CIRA root certificate", name: rootCertName, certPath: RootCertPath, keyPath: RootKeyPath}
}

// Remediation hints appended to an unusable error. The right action depends on the cause: restoring from backup
// fixes damaged or missing data, but would be the wrong step (and could overwrite a good store) when the store or
// the files merely cannot be reached.
const (
	hintRestore     = "Restore the certificate from backup"
	hintStoreAccess = "Fix the secret store connection, or restore the certificate from backup if it is lost"
	hintFileAccess  = "Fix access to the certificate files, or restore them from backup if they are lost"
)

// unusable reports why startup stops. No replacement is generated because provisioned devices trust the stored
// root: a new one would orphan them. hint tells the operator what to do for this particular cause.
func (s storedCert) unusable(err error, hint string) error {
	return fmt.Errorf(
		"%w: %s: %w. Console will not generate a replacement. %s",
		ErrStoredCertificateUnusable, s.label, err, hint,
	)
}

func keyBelongsToCert(cert *x509.Certificate, key *rsa.PrivateKey) bool {
	pub, ok := cert.PublicKey.(*rsa.PublicKey)

	return ok && key.PublicKey.Equal(pub)
}

// loadStored returns the stored pair, or sourceNone when nothing has been stored yet (a first start).
// A pair that exists but cannot be read or parsed, or whose key does not belong to its certificate, is an error,
// never a reason to generate a new one.
// Local files are consulted only when the secret store has no entry, to adopt an existing local install.
func loadStored(store security.Storager, sc storedCert) (*x509.Certificate, *rsa.PrivateKey, certSource, error) {
	if store != nil {
		cert, key, err := LoadCertificateFromStore(store, sc.name)

		switch {
		case err == nil:
			if !keyBelongsToCert(cert, key) {
				return nil, nil, sourceNone, sc.unusable(errKeyMismatch, hintRestore)
			}

			log.Printf("%s loaded from the secret store", sc.label)

			return cert, key, sourceStore, nil
		case errors.Is(err, secrets.ErrSecretNotFound), errors.Is(err, ErrStoreNotObjectStorage):
			// Not stored there: fall through to local files.
		default:
			return nil, nil, sourceNone, sc.unusable(fmt.Errorf("reading from the secret store: %w", err), hintStoreAccess)
		}
	}

	return loadStoredFiles(store, sc)
}

func loadStoredFiles(store security.Storager, sc storedCert) (*x509.Certificate, *rsa.PrivateKey, certSource, error) {
	certExists, err := fileExists(sc.certPath)
	if err != nil {
		return nil, nil, sourceNone, sc.unusable(err, hintFileAccess)
	}

	keyExists, err := fileExists(sc.keyPath)
	if err != nil {
		return nil, nil, sourceNone, sc.unusable(err, hintFileAccess)
	}

	if !certExists && !keyExists {
		return nil, nil, sourceNone, nil
	}

	if certExists != keyExists {
		return nil, nil, sourceNone, sc.unusable(errIncompleteFiles, hintRestore)
	}

	cert, key, err := LoadCertificateFromFile(sc.certPath, sc.keyPath)
	if err != nil {
		// A filesystem error (e.g. permission denied) means the files could not be read, not that they are damaged.
		hint := hintRestore

		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			hint = hintFileAccess
		}

		return nil, nil, sourceNone, sc.unusable(err, hint)
	}

	if !keyBelongsToCert(cert, key) {
		return nil, nil, sourceNone, sc.unusable(errKeyMismatch, hintRestore)
	}

	log.Printf("%s loaded from local files", sc.label)

	syncToStore(store, sc, cert, key)

	return cert, key, sourceFiles, nil
}

// fileExists reports whether path exists. It does not follow symlinks: a link whose target is gone (e.g. an unmounted
// volume) counts as existing, so reading it fails and startup stops instead of treating it as a first start.
func fileExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}

	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	return false, err
}

// syncToStore copies a pair adopted from local files into the secret store for future starts.
func syncToStore(store security.Storager, sc storedCert, cert *x509.Certificate, key *rsa.PrivateKey) {
	if store == nil {
		return
	}

	if err := SaveCertificateToStore(store, sc.name, cert, key); err != nil {
		log.Printf("Warning: Failed to sync %s to the secret store: %v", sc.label, err)

		return
	}

	log.Printf("%s synced to the secret store", sc.label)
}

// LoadOrGenerateRootCertificateWithVault loads the stored CIRA root certificate, or generates one on a first start.
// Every provisioned device trusts the root, so it is never replaced: if a stored root exists but cannot be read or
// parsed, it returns an error instead of generating a new one. A stored CIRA server certificate for commonName with
// no root means the root was lost, not that this is a first start, so it also returns an error.
// The pair is stored at {basePath}/certs/root and in the local config directory.
func LoadOrGenerateRootCertificateWithVault(store security.Storager, addThumbPrintToName bool, commonName, country, organization string, strong bool) (*x509.Certificate, *rsa.PrivateKey, error) {
	sc := rootStoredCert()

	cert, key, source, err := loadStored(store, sc)
	if err != nil {
		return nil, nil, err
	}

	if source != sourceNone {
		return cert, key, nil
	}

	// The root and the leaf are created together. A leaf without a root means the root was lost (e.g. permanently
	// deleted): a new root would not be trusted by any provisioned device, so stop instead.
	_, _, leafSource, err := loadStored(store, webServerStoredCert(commonName))
	if err != nil {
		return nil, nil, err
	}

	if leafSource != sourceNone {
		return nil, nil, sc.unusable(errRootMissing, hintRestore)
	}

	return generateAndStoreRootCert(store, rootCertName, addThumbPrintToName, commonName, country, organization, strong)
}

// LoadOrGenerateWebServerCertificateWithVault loads the stored CIRA server (leaf) certificate, or issues one under
// rootCert on a first start. A stored leaf that cannot be read or parsed is an error, never replaced.
// The pair is stored at {basePath}/certs/webserver-{commonName} and in the local config directory, which is where
// the CIRA server reads it.
func LoadOrGenerateWebServerCertificateWithVault(store security.Storager, rootCert CertAndKeyType, addThumbPrintToName bool, commonName, country, organization string, strong bool) (*x509.Certificate, *rsa.PrivateKey, error) {
	sc := webServerStoredCert(commonName)

	cert, key, source, err := loadStored(store, sc)
	if err != nil {
		return nil, nil, err
	}

	if source == sourceNone {
		return generateAndStoreWebServerCert(store, rootCert, sc.name, addThumbPrintToName, commonName, country, organization, strong)
	}

	if source == sourceStore {
		// The CIRA server reads the cert/key from disk; make sure local files exist.
		if saveErr := saveCertAndKeyToFiles(commonName, cert.Raw, key); saveErr != nil {
			return nil, nil, fmt.Errorf("write web server certificate files: %w", saveErr)
		}
	}

	return cert, key, nil
}

// generateAndStoreWebServerCert issues a first CIRA server certificate and stores it.
func generateAndStoreWebServerCert(store security.Storager, rootCert CertAndKeyType, certName string, addThumbPrintToName bool, commonName, country, organization string, strong bool) (*x509.Certificate, *rsa.PrivateKey, error) {
	cert, key, err := IssueWebServerCertificate(rootCert, addThumbPrintToName, commonName, country, organization, strong)
	if err != nil {
		return nil, nil, err
	}

	log.Println("New web server certificate generated")

	if store != nil {
		if storeErr := SaveCertificateToStore(store, certName, cert, key); storeErr != nil {
			log.Printf("Warning: Failed to store web server certificate in Vault: %v", storeErr)
		} else {
			log.Println("Web server certificate stored in Vault")
		}
	}

	// IssueWebServerCertificate already wrote the cert/key files to disk.
	return cert, key, nil
}
