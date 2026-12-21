package packaging

import (
	"crypto/x509"
	"encoding/pem"
	"os"
)

// loadServedCert reads the cert chain Console serves from certFile, leaf first.
// It returns nil when certFile is empty (Console generates a self-signed cert)
// or cannot be read or parsed.
func loadServedCert(certFile string) []*x509.Certificate {
	if certFile == "" {
		return nil
	}

	data, err := os.ReadFile(certFile)
	if err != nil {
		return nil
	}

	var certs []*x509.Certificate

	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			continue
		}

		cert, parseErr := x509.ParseCertificate(block.Bytes)
		if parseErr != nil {
			return nil
		}

		certs = append(certs, cert)
	}

	return certs
}

// servedCertTrusted reports whether chain (leaf first) would pass rpc-go's TLS
// checks for host: it must chain to roots (nil means the system pool), be in
// date, and cover host. An empty chain never does.
func servedCertTrusted(chain []*x509.Certificate, host string, roots *x509.CertPool) bool {
	if len(chain) == 0 {
		return false
	}

	intermediates := x509.NewCertPool()
	for _, c := range chain[1:] {
		intermediates.AddCert(c)
	}

	_, err := chain[0].Verify(x509.VerifyOptions{
		DNSName:       host,
		Roots:         roots,
		Intermediates: intermediates,
	})

	return err == nil
}
