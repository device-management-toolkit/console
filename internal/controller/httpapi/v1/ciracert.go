package v1

import (
	"encoding/pem"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/certificates"
	"github.com/device-management-toolkit/console/pkg/logger"
)

// CertReader defines the interface for reading certificate files.
type CertReader interface {
	ReadCert() ([]byte, error)
}

// FileCertReader reads certificates from the filesystem.
type FileCertReader struct {
	Path string
}

// ReadCert reads the certificate from the configured file path.
func (f *FileCertReader) ReadCert() ([]byte, error) {
	return os.ReadFile(f.Path)
}

// StoreCertReader reads the root certificate from the secret store, where Console keeps its CIRA
// certificates when one is configured.
type StoreCertReader struct {
	Store security.Storager
}

// ReadCert loads the root certificate from the store and returns it PEM encoded.
func (s *StoreCertReader) ReadCert() ([]byte, error) {
	cert, _, err := certificates.LoadCertificateFromStore(s.Store, certificates.RootCertName)
	if err != nil {
		return nil, err
	}

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), nil
}

// newRootCertReader picks the source of the root certificate the same way startup does: the secret
// store when it can hold certificates, config/root_cert.pem otherwise.
func newRootCertReader(store security.Storager) CertReader {
	if _, ok := store.(certificates.ObjectStorager); ok {
		return &StoreCertReader{Store: store}
	}

	return &FileCertReader{Path: certificates.RootCertPath}
}

type ciraCertRoutes struct {
	l          logger.Interface
	certReader CertReader
}

// NewCIRACertRoutes serves the CIRA root certificate. store is the secret store Console keeps its
// CIRA certificates in, or nil when it runs without one.
func NewCIRACertRoutes(handler *gin.RouterGroup, l logger.Interface, cfg *config.Config, store security.Storager) {
	NewCIRACertRoutesWithReader(handler, l, newRootCertReader(store), cfg)
}

// NewCIRACertRoutesWithReader creates routes with a custom cert reader (for testing).
func NewCIRACertRoutesWithReader(handler *gin.RouterGroup, l logger.Interface, certReader CertReader, cfg *config.Config) {
	r := &ciraCertRoutes{
		l:          l,
		certReader: certReader,
	}

	h := handler.Group("/ciracert")
	h.Use(ciraDisabledMiddleware(cfg.DisableCIRA))
	{
		h.GET("", r.getCIRACert)
	}
}

func (r *ciraCertRoutes) getCIRACert(c *gin.Context) {
	// Read the root certificate
	certData, err := r.certReader.ReadCert()
	if err != nil {
		r.l.Error(err, "http - CIRA cert - v1 - getCIRACert - failed to read certificate")
		c.String(http.StatusInternalServerError, "Failed to read certificate")

		return
	}

	// Decode the PEM block
	block, _ := pem.Decode(certData)
	if block == nil {
		r.l.Error(nil, "http - CIRA cert - v1 - getCIRACert - failed to decode PEM")
		c.String(http.StatusInternalServerError, "Failed to decode certificate")

		return
	}

	// Extract just the base64-encoded certificate data (strip PEM headers/footers)
	pemString := string(certData)
	lines := strings.Split(pemString, "\n")

	var certContent strings.Builder

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		// Skip empty lines and PEM headers/footers
		if trimmed == "" || strings.HasPrefix(trimmed, "-----") {
			continue
		}

		certContent.WriteString(trimmed)
	}

	// Return as plain text
	c.String(http.StatusOK, certContent.String())
}
