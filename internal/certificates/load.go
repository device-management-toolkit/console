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
	errIncompleteFiles = errors.New("only one of the certificate and key files exists")
	errRootMissing     = errors.New("no root is stored, but this installation already created one, so this is not a first start")
	errKeyMismatch     = errors.New("the private key does not belong to the certificate")
	errLeafNotFromRoot = errors.New("the stored CIRA server certificate was not issued by the loaded root; " +
		"restore the root that issued it before reissuing")
)

// LeafOptions controls the size of the CIRA server (leaf) certificate and whether a stored one is replaced.
type LeafOptions struct {
	// KeySize is the RSA size to issue: 2048, 3072 or 4096.
	KeySize int
	// ReissueEnabled replaces a stored leaf of a different size, under the existing root. The root is never touched.
	ReissueEnabled bool
}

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

// unusable explains why startup stops: replacing a stored certificate would orphan the devices that trust it.
func (s storedCert) unusable(err error) error {
	return fmt.Errorf(
		"%w: %s: %w. Console will not start and will not generate a replacement, "+
			"because provisioned devices trust the stored root. Restore it from backup",
		ErrStoredCertificateUnusable, s.label, err,
	)
}

// KeySize returns the RSA modulus size of cert in bits, or 0 if cert is missing or is not an RSA certificate.
func KeySize(cert *x509.Certificate) int {
	if cert == nil {
		return 0
	}

	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok || pub == nil || pub.N == nil {
		return 0
	}

	return pub.N.BitLen()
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
				return nil, nil, sourceNone, sc.unusable(errKeyMismatch)
			}

			log.Printf("%s loaded from the secret store", sc.label)

			return cert, key, sourceStore, nil
		case errors.Is(err, secrets.ErrSecretNotFound), errors.Is(err, ErrStoreNotObjectStorage):
			// Not stored there: fall through to local files.
		default:
			return nil, nil, sourceNone, sc.unusable(fmt.Errorf("reading from the secret store: %w", err))
		}
	}

	return loadStoredFiles(store, sc)
}

func loadStoredFiles(store security.Storager, sc storedCert) (*x509.Certificate, *rsa.PrivateKey, certSource, error) {
	// Leftovers from an interrupted write are stored material: failing to rebuild a pair from them is not a first start.
	if err := recoverInterruptedWrite(sc.certPath, sc.keyPath); err != nil {
		return nil, nil, sourceNone, sc.unusable(err)
	}

	certExists, err := fileExists(sc.certPath)
	if err != nil {
		return nil, nil, sourceNone, sc.unusable(err)
	}

	keyExists, err := fileExists(sc.keyPath)
	if err != nil {
		return nil, nil, sourceNone, sc.unusable(err)
	}

	if !certExists && !keyExists {
		return nil, nil, sourceNone, nil
	}

	if certExists != keyExists {
		return nil, nil, sourceNone, sc.unusable(errIncompleteFiles)
	}

	cert, key, err := LoadCertificateFromFile(sc.certPath, sc.keyPath)
	if err != nil {
		return nil, nil, sourceNone, sc.unusable(err)
	}

	if !keyBelongsToCert(cert, key) {
		return nil, nil, sourceNone, sc.unusable(errKeyMismatch)
	}

	log.Printf("%s loaded from local files", sc.label)

	syncToStore(store, sc, cert, key)

	return cert, key, sourceFiles, nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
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
// The root is created once and never regenerated or resized: every provisioned device trusts it. If a stored root
// exists but cannot be read or parsed, it returns an error instead of generating a replacement. A root is generated
// only on a real first start: if the initialization marker or a CIRA server certificate for commonName is stored,
// the root is missing, not new. The marker does not depend on commonName, which changes with the host IP.
// The pair is stored at {basePath}/certs/root and in the local config directory.
func LoadOrGenerateRootCertificateWithVault(store security.Storager, addThumbPrintToName bool, commonName, country, organization string, strong bool) (*x509.Certificate, *rsa.PrivateKey, error) {
	sc := rootStoredCert()

	cert, key, source, err := loadStored(store, sc)
	if err != nil {
		return nil, nil, err
	}

	if source != sourceNone {
		// Installs from before the marker existed gain it here.
		recordInitialized(store)

		return cert, key, nil
	}

	initialized, err := installInitialized(store)
	if err != nil {
		return nil, nil, sc.unusable(err)
	}

	if initialized {
		return nil, nil, sc.unusable(errRootMissing)
	}

	// The root and the leaf are created together. A leaf without a root means the root was lost (e.g. permanently
	// deleted): a new root would not be trusted by any provisioned device, so stop instead.
	_, _, leafSource, err := loadStored(store, webServerStoredCert(commonName))
	if err != nil {
		return nil, nil, err
	}

	if leafSource != sourceNone {
		return nil, nil, sc.unusable(errRootMissing)
	}

	cert, key, err = generateAndStoreRootCert(store, rootCertName, addThumbPrintToName, commonName, country, organization, strong)
	if err != nil {
		return nil, nil, err
	}

	recordInitialized(store)

	return cert, key, nil
}

// LoadOrGenerateWebServerCertificateWithVault loads the stored CIRA server (leaf) certificate, or issues one under rootCert.
// If the stored leaf's key size differs from opts.KeySize it is replaced only when opts.ReissueEnabled is set;
// otherwise it is served unchanged and a warning names both sizes. A stored leaf that cannot be read or parsed
// is an error, never replaced. The pair is stored at {basePath}/certs/webserver-{commonName} and in the local
// config directory, which is where the CIRA server reads it.
func LoadOrGenerateWebServerCertificateWithVault(store security.Storager, rootCert CertAndKeyType, addThumbPrintToName bool, commonName, country, organization string, opts LeafOptions) (*x509.Certificate, *rsa.PrivateKey, error) {
	sc := webServerStoredCert(commonName)

	cert, key, source, err := loadStored(store, sc)
	if err != nil {
		return nil, nil, err
	}

	if source == sourceNone {
		return generateAndStoreWebServerCert(store, rootCert, sc.name, addThumbPrintToName, commonName, country, organization, opts.KeySize)
	}

	if current := KeySize(cert); current != opts.KeySize {
		if opts.ReissueEnabled {
			return reissueWebServerCert(store, rootCert, sc, cert, addThumbPrintToName, commonName, country, organization, current, opts.KeySize)
		}

		log.Printf(
			"Warning: the stored %s is %d-bit but app.mps_cert_key_size is %d-bit. It was not reissued because "+
				"app.mps_cert_reissue_enabled is false; set it to true to reissue only the server certificate under the existing root",
			sc.label, current, opts.KeySize,
		)
	}

	if source == sourceStore {
		// The CIRA server reads the cert/key from disk; make sure local files exist.
		if saveErr := saveCertAndKeyToFiles(commonName, cert.Raw, key); saveErr != nil {
			return nil, nil, fmt.Errorf("write web server certificate files: %w", saveErr)
		}
	}

	return cert, key, nil
}

// reissueWebServerCert replaces the stored leaf under the existing root; the root and its key are untouched.
func reissueWebServerCert(store security.Storager, rootCert CertAndKeyType, sc storedCert, stored *x509.Certificate, addThumbPrintToName bool, commonName, country, organization string, currentSize, keySize int) (*x509.Certificate, *rsa.PrivateKey, error) {
	// A valid but different root key (e.g. after a partial restore) would sign a leaf the stored root cannot verify.
	if err := verifyRootKey(rootCert); err != nil {
		return nil, nil, err
	}

	// After a partial restore the root pair can be self-consistent while the working leaf came from another root,
	// the one provisioned devices trust. A leaf issued under the loaded root would not be trusted, so keep the stored one.
	if err := stored.CheckSignatureFrom(rootCert.Cert); err != nil {
		return nil, nil, sc.unusable(fmt.Errorf("%w: %w", errLeafNotFromRoot, err))
	}

	log.Printf("Reissuing the CIRA server certificate under the existing root: %d-bit -> %d-bit", currentSize, keySize)

	// IssueWebServerCertificate also writes the cert/key files the CIRA server reads.
	cert, key, err := IssueWebServerCertificate(rootCert, addThumbPrintToName, commonName, country, organization, keySize)
	if err != nil {
		return nil, nil, err
	}

	if store != nil {
		if storeErr := SaveCertificateToStore(store, sc.name, cert, key); storeErr != nil {
			log.Printf("Warning: the reissued CIRA server certificate could not be stored in the secret store, "+
				"so it is served for this run only and will be reissued again on the next start: %v", storeErr)
		} else {
			log.Println("Reissued CIRA server certificate stored in the secret store")
		}
	}

	return cert, key, nil
}

func verifyRootKey(root CertAndKeyType) error {
	if root.Cert == nil || root.Key == nil {
		return fmt.Errorf("%w: root certificate or key is missing", ErrRootKeyMismatch)
	}

	if !keyBelongsToCert(root.Cert, root.Key) {
		return ErrRootKeyMismatch
	}

	return nil
}

// generateAndStoreWebServerCert issues a first CIRA server certificate and stores it.
func generateAndStoreWebServerCert(store security.Storager, rootCert CertAndKeyType, certName string, addThumbPrintToName bool, commonName, country, organization string, keySize int) (*x509.Certificate, *rsa.PrivateKey, error) {
	cert, key, err := IssueWebServerCertificate(rootCert, addThumbPrintToName, commonName, country, organization, keySize)
	if err != nil {
		return nil, nil, err
	}

	log.Printf("New CIRA server certificate generated (%d-bit)", keySize)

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
