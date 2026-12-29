package certificates

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/url"
	"os"
	"time"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/config"
)

// Certificate file path constants.
const (
	RootCertPath = "config/root_cert.pem"
	RootKeyPath  = "config/root_key.pem"

	// keyFilePerm limits generated private key files to owner read/write.
	keyFilePerm os.FileMode = 0o600
)

// PEM block type constants.
const (
	pemTypeCertificate = "CERTIFICATE"
	pemTypeRSAKey      = "RSA PRIVATE KEY"

	// Map keys for certificate storage.
	certField = "cert"
	keyField  = "key"
)

// Sentinel errors for certificate operations.
var (
	ErrCertFieldNotFound     = errors.New("cert field not found in secret")
	ErrKeyFieldNotFound      = errors.New("key field not found in secret")
	ErrStoreNotObjectStorage = errors.New("store does not support object storage")
	ErrDecodeCertificatePEM  = errors.New("failed to decode certificate PEM")
	ErrDecodePrivateKeyPEM   = errors.New("failed to decode private key PEM")
	ErrCertFilesNotFound     = errors.New("certificate files not found")

	// ErrUnsupportedKeySize means a requested CIRA server certificate size is not 2048, 3072 or 4096.
	ErrUnsupportedKeySize = errors.New("unsupported web server certificate key size")
	// ErrRootKeyMismatch means the stored root key does not belong to the stored root certificate.
	ErrRootKeyMismatch = errors.New("root key does not match the root certificate")
)

// ObjectStorager extends security.Storager with object storage capabilities.
type ObjectStorager interface {
	security.Storager
	GetObject(key string) (map[string]string, error)
	SetObject(key string, data map[string]string) error
}

// LoadCertificateFromStore loads a certificate and private key from a security.Storager.
// If the store implements ObjectStorager, certificates are stored as {cert, key} fields.
// Path: certs/{name}.
func LoadCertificateFromStore(store security.Storager, name string) (*x509.Certificate, *rsa.PrivateKey, error) {
	// Try object storage first (stores cert/key as proper fields)
	if objStore, ok := store.(ObjectStorager); ok {
		data, err := objStore.GetObject("certs/" + name)
		if err != nil {
			return nil, nil, err
		}

		certPEM, ok := data[certField]
		if !ok {
			return nil, nil, ErrCertFieldNotFound
		}

		keyPEM, ok := data[keyField]
		if !ok {
			return nil, nil, ErrKeyFieldNotFound
		}

		return ParseCertificateFromPEM(certPEM, keyPEM)
	}

	// Fallback: not supported for non-object stores
	return nil, nil, ErrStoreNotObjectStorage
}

// SaveCertificateToStore saves a certificate and private key to a security.Storager.
// If the store implements ObjectStorager, certificates are stored as {cert, key} fields.
// Path: certs/{name}.
func SaveCertificateToStore(store security.Storager, name string, cert *x509.Certificate, key *rsa.PrivateKey) error {
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: cert.Raw}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: pemTypeRSAKey, Bytes: x509.MarshalPKCS1PrivateKey(key)}))

	// Try object storage first (stores cert/key as proper fields)
	if objStore, ok := store.(ObjectStorager); ok {
		return objStore.SetObject("certs/"+name, map[string]string{
			certField: certPEM,
			keyField:  keyPEM,
		})
	}

	// Fallback: not supported for non-object stores
	return ErrStoreNotObjectStorage
}

// ParseCertificateFromPEM parses PEM-encoded certificate and key strings.
func ParseCertificateFromPEM(certPEM, keyPEM string) (*x509.Certificate, *rsa.PrivateKey, error) {
	// Decode certificate PEM
	certBlock, _ := pem.Decode([]byte(certPEM))
	if certBlock == nil {
		return nil, nil, ErrDecodeCertificatePEM
	}

	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse certificate: %w", err)
	}

	// Decode private key PEM
	keyBlock, _ := pem.Decode([]byte(keyPEM))
	if keyBlock == nil {
		return nil, nil, ErrDecodePrivateKeyPEM
	}

	privateKey, err := x509.ParsePKCS1PrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse private key: %w", err)
	}

	return cert, privateKey, nil
}

// LoadCertificateFromFile loads a certificate and private key from PEM files.
func LoadCertificateFromFile(certPath, keyPath string) (*x509.Certificate, *rsa.PrivateKey, error) {
	// Read certificate file
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read certificate file: %w", err)
	}

	// Decode PEM block
	certBlock, _ := pem.Decode(certPEM)
	if certBlock == nil {
		return nil, nil, ErrDecodeCertificatePEM
	}

	// Parse certificate
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse certificate: %w", err)
	}

	// Read private key file
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read private key file: %w", err)
	}

	// Decode PEM block
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		return nil, nil, ErrDecodePrivateKeyPEM
	}

	// Parse private key
	privateKey, err := x509.ParsePKCS1PrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse private key: %w", err)
	}

	return cert, privateKey, nil
}

// CheckAndLoadOrGenerateRootCertificate checks if root certificate files exist,
// loads them if they do, or generates new ones if they don't.
func CheckAndLoadOrGenerateRootCertificate(addThumbPrintToName bool, commonName, country, organization string, strong bool) (*x509.Certificate, *rsa.PrivateKey, error) {
	// Check if both files exist
	_, certErr := os.Stat(RootCertPath)
	_, keyErr := os.Stat(RootKeyPath)

	if certErr == nil && keyErr == nil {
		// Files exist, try to load them
		cert, key, err := LoadCertificateFromFile(RootCertPath, RootKeyPath)
		if err == nil {
			return cert, key, nil
		}
		// If loading fails, fall through to generation
		log.Printf("Warning: Failed to load existing certificates: %v. Generating new ones...", err)
	}

	// Files don't exist or loading failed, generate new certificates
	return GenerateRootCertificate(addThumbPrintToName, commonName, country, organization, strong)
}

// LoadOrGenerateRootCertificateWithVault attempts to load the root certificate from Vault first,
// falls back to local files, and generates new certificates if neither exists.
// When a new certificate is generated, it is stored in Vault (if available) and locally.
// Certificate is stored at: {basePath}/certs/root.
func LoadOrGenerateRootCertificateWithVault(store security.Storager, addThumbPrintToName bool, commonName, country, organization string, strong bool) (*x509.Certificate, *rsa.PrivateKey, error) {
	const certName = "root"

	// Try Vault first (primary store for high-value certs)
	if store != nil {
		cert, key, err := LoadCertificateFromStore(store, certName)
		if err == nil {
			log.Println("Root certificate loaded from Vault")

			if writeErr := saveCertAndKeyToFiles("root", cert.Raw, key); writeErr != nil {
				return nil, nil, fmt.Errorf("write root certificate files: %w", writeErr)
			}

			return cert, key, nil
		}

		log.Printf("Could not load root certificate from Vault: %v. Checking local files...", err)
	}

	// Try local files as fallback
	cert, key, err := tryLoadRootCertFromFiles(store, certName)
	if err == nil {
		return cert, key, nil
	}

	// Generate new certificates
	return generateAndStoreRootCert(store, certName, addThumbPrintToName, commonName, country, organization, strong)
}

// tryLoadRootCertFromFiles attempts to load root certificate from local files and sync to vault.
func tryLoadRootCertFromFiles(store security.Storager, certName string) (*x509.Certificate, *rsa.PrivateKey, error) {
	_, certErr := os.Stat(RootCertPath)
	_, keyErr := os.Stat(RootKeyPath)

	if certErr != nil || keyErr != nil {
		return nil, nil, ErrCertFilesNotFound
	}

	cert, key, err := LoadCertificateFromFile(RootCertPath, RootKeyPath)
	if err != nil {
		log.Printf("Warning: Failed to load existing certificates: %v. Generating new ones...", err)

		return nil, nil, err
	}

	log.Println("Root certificate loaded from local files")

	// Sync to Vault for future use
	if store != nil {
		if syncErr := SaveCertificateToStore(store, certName, cert, key); syncErr != nil {
			log.Printf("Warning: Failed to sync root certificate to Vault: %v", syncErr)
		} else {
			log.Println("Root certificate synced to Vault")
		}
	}

	return cert, key, nil
}

// generateAndStoreRootCert generates a new root certificate and stores it.
func generateAndStoreRootCert(store security.Storager, certName string, addThumbPrintToName bool, commonName, country, organization string, strong bool) (*x509.Certificate, *rsa.PrivateKey, error) {
	cert, key, err := GenerateRootCertificate(addThumbPrintToName, commonName, country, organization, strong)
	if err != nil {
		return nil, nil, err
	}

	log.Println("New root certificate generated")

	// Store in Vault (primary)
	if store != nil {
		if storeErr := SaveCertificateToStore(store, certName, cert, key); storeErr != nil {
			log.Printf("Warning: Failed to store root certificate in Vault: %v", storeErr)
		} else {
			log.Println("Root certificate stored in Vault")
		}
	}

	return cert, key, nil
}

// CheckAndLoadOrGenerateWebServerCertificate checks if web server certificate files exist,
// loads them if they do, or generates new ones if they don't.
func CheckAndLoadOrGenerateWebServerCertificate(rootCert CertAndKeyType, addThumbPrintToName bool, commonName, country, organization string, strong bool) (*x509.Certificate, *rsa.PrivateKey, error) {
	certPath := "config/" + commonName + "_cert.pem"
	keyPath := "config/" + commonName + "_key.pem"

	// Check if both files exist
	_, certErr := os.Stat(certPath)
	_, keyErr := os.Stat(keyPath)

	if certErr == nil && keyErr == nil {
		// Files exist, try to load them
		cert, key, err := LoadCertificateFromFile(certPath, keyPath)
		if err == nil {
			return cert, key, nil
		}
		// If loading fails, fall through to generation
		log.Printf("Warning: Failed to load existing certificates: %v. Generating new ones...", err)
	}

	// Files don't exist or loading failed, generate new certificates
	keySize := 2048
	if strong {
		keySize = 3072
	}

	return IssueWebServerCertificate(rootCert, addThumbPrintToName, commonName, country, organization, keySize)
}

// LeafOptions controls the size of the CIRA server (leaf) certificate and whether a stored one is replaced.
type LeafOptions struct {
	// KeySize is the RSA size to issue: 2048, 3072 or 4096.
	KeySize int
	// ReissueEnabled replaces a stored leaf of a different size, under the existing root. The root is never touched.
	ReissueEnabled bool
}

// errLeafNotFromRoot means the stored leaf was not issued by the loaded root, so a reissue would not be trusted.
var errLeafNotFromRoot = errors.New("the stored web server certificate was not issued by the loaded root; " +
	"restore the root that issued it before reissuing")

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

// LoadOrGenerateWebServerCertificateWithVault attempts to load the web server certificate from Vault first,
// falls back to local files, and generates new certificates if neither exists.
// If the stored leaf's key size differs from opts.KeySize it is replaced only when opts.ReissueEnabled is set;
// otherwise it is served unchanged and a warning names both sizes.
// When a new certificate is generated, it is stored in Vault (if available) and locally.
// Certificate is stored at: {basePath}/certs/webserver-{commonName}.
func LoadOrGenerateWebServerCertificateWithVault(store security.Storager, rootCert CertAndKeyType, addThumbPrintToName bool, commonName, country, organization string, opts LeafOptions) (*x509.Certificate, *rsa.PrivateKey, error) {
	certName := "webserver-" + commonName
	certPath := "config/" + commonName + "_cert.pem"
	keyPath := "config/" + commonName + "_key.pem"

	// Try Vault first (primary store for high-value certs)
	if store != nil {
		cert, key, err := LoadCertificateFromStore(store, certName)
		if err == nil {
			log.Println("Web server certificate loaded from Vault")

			if needsReissue(cert, opts) {
				return reissueWebServerCert(store, true, rootCert, certName, cert, addThumbPrintToName, commonName, country, organization, opts.KeySize)
			}

			return writeStoredWebServerCertToFiles(commonName, cert, key)
		}

		log.Printf("Could not load web server certificate from Vault: %v. Checking local files...", err)
	}

	// Try local files as fallback
	cert, key, err := tryLoadWebServerCertFromFiles(certPath, keyPath)
	if err == nil {
		// Decide on reissue before syncing: uploading the old leaf first could leave it in a store that allows
		// creates but not updates, and the store is read first on the next start.
		if needsReissue(cert, opts) {
			return reissueWebServerCert(store, false, rootCert, certName, cert, addThumbPrintToName, commonName, country, organization, opts.KeySize)
		}

		syncWebServerCertToStore(store, certName, cert, key)

		return cert, key, nil
	}

	// Generate new certificates
	return generateAndStoreWebServerCert(store, rootCert, certName, addThumbPrintToName, commonName, country, organization, opts.KeySize)
}

// writeStoredWebServerCertToFiles writes a leaf loaded from Vault to disk, since CIRA reads the cert/key from there.
func writeStoredWebServerCertToFiles(commonName string, cert *x509.Certificate, key *rsa.PrivateKey) (*x509.Certificate, *rsa.PrivateKey, error) {
	if err := saveCertAndKeyToFiles(commonName, cert.Raw, key); err != nil {
		return nil, nil, fmt.Errorf("write web server certificate files: %w", err)
	}

	return cert, key, nil
}

// needsReissue reports whether a stored leaf of the wrong size should be reissued. When the size differs but
// reissue is disabled, it logs a warning naming both sizes and the stored leaf is served unchanged.
func needsReissue(cert *x509.Certificate, opts LeafOptions) bool {
	current := KeySize(cert)
	if current == opts.KeySize {
		return false
	}

	if opts.ReissueEnabled {
		return true
	}

	stored := "unknown size"
	if current > 0 {
		stored = fmt.Sprintf("%d-bit", current)
	}

	log.Printf(
		"Warning: the stored web server certificate is %s but app.cira_cert_key_size is %d-bit. It was not reissued because "+
			"app.cira_cert_reissue_enabled is false; set it to true to reissue only the server certificate under the existing root",
		stored, opts.KeySize,
	)

	return false
}

// reissueWebServerCert replaces the stored leaf under the existing root; the root and its key are untouched.
// fromStore reports whether the stored leaf was loaded from the secret store rather than the local files.
func reissueWebServerCert(store security.Storager, fromStore bool, rootCert CertAndKeyType, certName string, stored *x509.Certificate, addThumbPrintToName bool, commonName, country, organization string, keySize int) (*x509.Certificate, *rsa.PrivateKey, error) {
	// A valid but different root key (e.g. after a partial restore) would sign a leaf the stored root cannot verify.
	if err := verifyRootKey(rootCert); err != nil {
		return nil, nil, err
	}

	// After a partial restore the root pair can be self-consistent while the working leaf came from another root,
	// the one provisioned devices trust. A leaf issued under the loaded root would not be trusted, so stop.
	if err := stored.CheckSignatureFrom(rootCert.Cert); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errLeafNotFromRoot, err)
	}

	log.Printf("Reissuing the web server certificate under the existing root: %d-bit -> %d-bit", KeySize(stored), keySize)

	// IssueWebServerCertificate also writes the cert/key files the CIRA server reads.
	cert, key, err := IssueWebServerCertificate(rootCert, addThumbPrintToName, commonName, country, organization, keySize)
	if err != nil {
		return nil, nil, err
	}

	if store != nil {
		if storeErr := SaveCertificateToStore(store, certName, cert, key); storeErr != nil {
			logReissueStoreFailure(fromStore, storeErr)
		} else {
			log.Println("Reissued web server certificate stored in the secret store")
		}
	}

	return cert, key, nil
}

// logReissueStoreFailure warns that the reissued leaf was saved to the local files only. The secret store is read
// before the local files, so if the previous leaf came from there it is loaded again and reissued on every start.
func logReissueStoreFailure(fromStore bool, storeErr error) {
	if fromStore {
		log.Printf("Warning: the reissued web server certificate could not be stored in the secret store: %v. "+
			"It is saved in the local files, but the secret store still holds the previous certificate and is read first, "+
			"so the server certificate will be reissued again on each start until the secret store can be written", storeErr)

		return
	}

	log.Printf("Warning: the reissued web server certificate could not be stored in the secret store: %v. "+
		"It is saved in the local files and will be loaded from there on the next start", storeErr)
}

func verifyRootKey(root CertAndKeyType) error {
	if root.Cert == nil || root.Key == nil {
		return fmt.Errorf("%w: root certificate or key is missing", ErrRootKeyMismatch)
	}

	pub, ok := root.Cert.PublicKey.(*rsa.PublicKey)
	if !ok || pub == nil || !pub.Equal(&root.Key.PublicKey) {
		return ErrRootKeyMismatch
	}

	return nil
}

// tryLoadWebServerCertFromFiles attempts to load the web server certificate from local files.
func tryLoadWebServerCertFromFiles(certPath, keyPath string) (*x509.Certificate, *rsa.PrivateKey, error) {
	_, certErr := os.Stat(certPath)
	_, keyErr := os.Stat(keyPath)

	if certErr != nil || keyErr != nil {
		return nil, nil, ErrCertFilesNotFound
	}

	cert, key, err := LoadCertificateFromFile(certPath, keyPath)
	if err != nil {
		log.Printf("Warning: Failed to load existing certificates: %v. Generating new ones...", err)

		return nil, nil, err
	}

	log.Println("Web server certificate loaded from local files")

	return cert, key, nil
}

// syncWebServerCertToStore copies a web server certificate loaded from local files to Vault for future use.
func syncWebServerCertToStore(store security.Storager, certName string, cert *x509.Certificate, key *rsa.PrivateKey) {
	if store == nil {
		return
	}

	if syncErr := SaveCertificateToStore(store, certName, cert, key); syncErr != nil {
		log.Printf("Warning: Failed to sync web server certificate to Vault: %v", syncErr)
	} else {
		log.Println("Web server certificate synced to Vault")
	}
}

// generateAndStoreWebServerCert generates a new web server certificate and stores it.
func generateAndStoreWebServerCert(store security.Storager, rootCert CertAndKeyType, certName string, addThumbPrintToName bool, commonName, country, organization string, keySize int) (*x509.Certificate, *rsa.PrivateKey, error) {
	cert, key, err := IssueWebServerCertificate(rootCert, addThumbPrintToName, commonName, country, organization, keySize)
	if err != nil {
		return nil, nil, err
	}

	log.Printf("New web server certificate generated (%d-bit)", keySize)

	// Store in Vault (primary)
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

func GenerateRootCertificate(addThumbPrintToName bool, commonName, country, organization string, strong bool) (*x509.Certificate, *rsa.PrivateKey, error) {
	keyLength := 2048
	if strong {
		keyLength = 3072
	}

	// Generate RSA keys
	privateKey, err := rsa.GenerateKey(rand.Reader, keyLength)
	if err != nil {
		return nil, nil, err
	}

	// Preparing the certificate
	var maxValue uint = 128

	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), maxValue))
	if err != nil {
		return nil, nil, err
	}

	thirtyYears := 30

	if addThumbPrintToName {
		hash := sha256.New()
		hash.Write(privateKey.N.Bytes()) // Simplified approach to get a thumbprint-like result
		commonName += "-" + fmt.Sprintf("%x", hash.Sum(nil)[:3])
	}

	if country == "" {
		country = "unknown country"
	}

	if organization == "" {
		organization = "unknown organization"
	}

	template := x509.Certificate{
		SerialNumber: serialNumber,
		Subject: pkix.Name{
			CommonName:   commonName,
			Organization: []string{organization},
			Country:      []string{country},
		},
		NotBefore: time.Now().AddDate(-1, 0, 0),
		NotAfter:  time.Now().AddDate(thirtyYears, 0, 0),

		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		// Root and leaf are signed with SHA-384.
		SignatureAlgorithm: x509.SHA384WithRSA,
	}

	// Create a self-signed certificate
	certBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return nil, nil, err
	}

	// Encoding certificate to PEM format
	certPEM := pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: certBytes})

	// Save to files (optional)
	certOut, err := os.Create("config/root_cert.pem")
	if err != nil {
		return nil, nil, err
	}

	_, err = certOut.Write(certPEM)
	if err != nil {
		return nil, nil, err
	}

	certOut.Close()

	keyOut, err := os.OpenFile("config/root_key.pem", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, keyFilePerm)
	if err != nil {
		return nil, nil, err
	}

	err = pem.Encode(keyOut, &pem.Block{Type: pemTypeRSAKey, Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
	if err != nil {
		return nil, nil, err
	}

	keyOut.Close()

	parsedCert, err := x509.ParseCertificate(certBytes)
	if err != nil {
		return nil, nil, err
	}

	return parsedCert, privateKey, nil
}

type CertAndKeyType struct {
	Cert *x509.Certificate
	Key  *rsa.PrivateKey
}

// IssueWebServerCertificate issues the CIRA server (leaf) certificate under rootCert, signed with SHA-384.
// keySize must be 2048, 3072 or 4096.
func IssueWebServerCertificate(rootCert CertAndKeyType, addThumbPrintToName bool, commonName, country, organization string, keySize int) (*x509.Certificate, *rsa.PrivateKey, error) {
	if !config.IsAllowedCIRACertKeySize(keySize) {
		return nil, nil, fmt.Errorf("%w: %d", ErrUnsupportedKeySize, keySize)
	}

	// Generate RSA keys
	keys, err := rsa.GenerateKey(rand.Reader, keySize)
	if err != nil {
		return nil, nil, err
	}

	var maxValue uint = 128

	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), maxValue))
	if err != nil {
		return nil, nil, err
	}

	thirtyYears := 30
	notBefore := time.Now().AddDate(-1, 0, 0)
	notAfter := time.Now().AddDate(thirtyYears, 0, 0)

	subject := pkix.Name{
		CommonName: commonName,
	}

	if country != "" {
		subject.Country = []string{country}
	}

	if organization != "" {
		subject.Organization = []string{organization}
	}

	if addThumbPrintToName {
		hash := sha256.New()
		hash.Write(keys.N.Bytes()) // Simplified approach to get a thumbprint-like result
		subject.CommonName += "-" + string(hash.Sum(nil)[:3])
	}

	hash := sha256.Sum256(keys.N.Bytes())

	template := x509.Certificate{
		SerialNumber:          serialNumber,
		Subject:               subject,
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign | x509.KeyUsageDataEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		SubjectKeyId:          hash[:],
		// Root and leaf are signed with SHA-384.
		SignatureAlgorithm: x509.SHA384WithRSA,
	}

	// Subject Alternative Name
	uri, _ := url.Parse("http://" + commonName + "/")
	template.DNSNames = []string{commonName, "localhost"}
	template.URIs = []*url.URL{uri}

	// Sign the certificate with root certificate private key
	certBytes, err := x509.CreateCertificate(rand.Reader, &template, rootCert.Cert, &keys.PublicKey, rootCert.Key)
	if err != nil {
		return nil, nil, err
	}

	// Save certificate and key to files
	if err := saveCertAndKeyToFiles(commonName, certBytes, keys); err != nil {
		return nil, nil, err
	}

	parsedCert, err := x509.ParseCertificate(certBytes)
	if err != nil {
		return nil, nil, err
	}

	return parsedCert, keys, nil
}

// saveCertAndKeyToFiles saves a certificate and private key to PEM files.
func saveCertAndKeyToFiles(commonName string, certBytes []byte, keys *rsa.PrivateKey) error {
	certPEM := pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: certBytes})

	certOut, err := os.Create("config/" + commonName + "_cert.pem")
	if err != nil {
		return err
	}
	defer certOut.Close()

	if _, err = certOut.Write(certPEM); err != nil {
		return err
	}

	keyOut, err := os.OpenFile("config/"+commonName+"_key.pem", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, keyFilePerm)
	if err != nil {
		return err
	}
	defer keyOut.Close()

	return pem.Encode(keyOut, &pem.Block{Type: pemTypeRSAKey, Bytes: x509.MarshalPKCS1PrivateKey(keys)})
}
