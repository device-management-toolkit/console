package v1

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/certificates"
	"github.com/device-management-toolkit/console/pkg/logger"
)

var errStoreDown = errors.New("store unreachable")

// plainStore is a secret store without object support, like the keyring.
type plainStore struct{}

func (plainStore) GetKeyValue(string) (string, error) { return "", nil }
func (plainStore) SetKeyValue(string, string) error   { return nil }
func (plainStore) DeleteKeyValue(string) error        { return nil }

// objectStore is an in-memory secret store with object support, like Vault.
type objectStore struct {
	plainStore
	objects map[string]map[string]string
	err     error
}

func (o *objectStore) GetObject(key string) (map[string]string, error) {
	if o.err != nil {
		return nil, o.err
	}

	data, ok := o.objects[key]
	if !ok {
		return nil, errors.New("not found")
	}

	return data, nil
}

func (o *objectStore) SetObject(key string, data map[string]string) error {
	o.objects[key] = data

	return nil
}

func newRootInStore(t *testing.T, store *objectStore) *x509.Certificate {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "root-from-the-store"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IsCA:         true,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	require.NoError(t, certificates.SaveCertificateToStore(store, certificates.RootCertName, cert, key))

	return cert
}

func TestStoreCertReader(t *testing.T) {
	t.Parallel()

	t.Run("returns the root certificate held in the store", func(t *testing.T) {
		t.Parallel()

		store := &objectStore{objects: map[string]map[string]string{}}
		cert := newRootInStore(t, store)

		pemBytes, err := (&StoreCertReader{Store: store}).ReadCert()
		require.NoError(t, err)
		require.Contains(t, string(pemBytes), base64.StdEncoding.EncodeToString(cert.Raw)[:40])
	})

	t.Run("fails when the root is not in the store", func(t *testing.T) {
		t.Parallel()

		_, err := (&StoreCertReader{Store: &objectStore{objects: map[string]map[string]string{}}}).ReadCert()
		require.Error(t, err)
	})

	t.Run("fails when the store cannot be reached", func(t *testing.T) {
		t.Parallel()

		_, err := (&StoreCertReader{Store: &objectStore{err: errStoreDown}}).ReadCert()
		require.ErrorIs(t, err, errStoreDown)
	})
}

func TestNewRootCertReader(t *testing.T) {
	t.Parallel()

	require.IsType(t, &FileCertReader{}, newRootCertReader(nil), "no store")
	require.IsType(t, &FileCertReader{}, newRootCertReader(plainStore{}), "a store without object support")
	require.IsType(t, &StoreCertReader{}, newRootCertReader(&objectStore{}), "a store with object support")

	file, ok := newRootCertReader(nil).(*FileCertReader)
	require.True(t, ok)
	require.Equal(t, certificates.RootCertPath, file.Path)
}

func TestCIRACertRoutesWithStore(t *testing.T) {
	t.Parallel()

	serve := func(t *testing.T, store *objectStore) *httptest.ResponseRecorder {
		t.Helper()

		engine := gin.New()
		NewCIRACertRoutes(engine.Group("/api/v1"), logger.New("error"), &config.Config{}, store)

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/ciracert", http.NoBody))

		return w
	}

	t.Run("serves the root from the store, as base64 without PEM headers", func(t *testing.T) {
		t.Parallel()

		store := &objectStore{objects: map[string]map[string]string{}}
		cert := newRootInStore(t, store)

		w := serve(t, store)
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, base64.StdEncoding.EncodeToString(cert.Raw), w.Body.String())
	})

	t.Run("reports a store failure instead of falling back to a file", func(t *testing.T) {
		t.Parallel()

		w := serve(t, &objectStore{err: errStoreDown})
		require.Equal(t, http.StatusInternalServerError, w.Code)
		require.Contains(t, w.Body.String(), "Failed to read certificate")
	})
}
