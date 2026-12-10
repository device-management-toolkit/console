package domains

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"software.sslmate.com/src/go-pkcs12"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	"github.com/device-management-toolkit/console/pkg/consoleerrors"
	"github.com/device-management-toolkit/console/pkg/logger"
)

// Object storage field name constants for domain certificates.
const (
	certStoreFieldCert = "cert"
)

// ObjectStorager extends security.Storager with object storage capabilities.
type ObjectStorager interface {
	security.Storager
	GetObject(key string) (map[string]string, error)
	SetObject(key string, data map[string]string) error
}

// UseCase -.
type UseCase struct {
	repo             Repository
	log              logger.Interface
	safeRequirements security.Cryptor
	certStore        security.Storager
}

// New -.
func New(r Repository, log logger.Interface, safeRequirements security.Cryptor, certStore security.Storager) *UseCase {
	return &UseCase{
		repo:             r,
		log:              log,
		safeRequirements: safeRequirements,
		certStore:        certStore,
	}
}

var (
	ErrDomainsUseCase           = consoleerrors.CreateConsoleError("DomainsUseCase")
	ErrDatabase                 = repoerrors.DatabaseError{Console: ErrDomainsUseCase}
	ErrNotFound                 = repoerrors.NotFoundError{Console: ErrDomainsUseCase}
	ErrCertFormat               = CertFormatError{Console: ErrDomainsUseCase}
	ErrCertPassword             = CertPasswordError{Console: ErrDomainsUseCase}
	ErrCertExpiration           = CertExpirationError{Console: ErrDomainsUseCase}
	ErrCertDomainSuffix         = CertDomainSuffixError{Console: ErrDomainsUseCase}
	ErrCertStore                = CertStoreError{Console: ErrDomainsUseCase}
	errVaultCertDataIncomplete  = errors.New("vault domain certificate data is incomplete")
	errVaultCertPasswordMissing = errors.New("vault domain certificate password is missing")
)

// domainCertKey generates the key path for storing domain certificates in Vault.
// Format: certs/domains/{tenantID}/{profileName}.
func domainCertKey(tenantID, profileName string) string {
	return fmt.Sprintf("certs/domains/%s/%s", tenantID, profileName)
}

// domainCertKeyForPFX scopes a Vault key to the certificate contents.
func domainCertKeyForPFX(tenantID, profileName, pfx string) string {
	digest := sha256.Sum256([]byte(pfx))

	return fmt.Sprintf("%s/%x", domainCertKey(tenantID, profileName), digest)
}

// History - getting translate history from store.
func (uc *UseCase) GetCount(ctx context.Context, tenantID string) (int, error) {
	count, err := uc.repo.GetCount(ctx, tenantID)
	if err != nil {
		return 0, ErrDatabase.Wrap("Get", "uc.repo.GetCount", err)
	}

	return count, nil
}

func (uc *UseCase) Get(ctx context.Context, top, skip int, tenantID string) ([]dto.Domain, error) {
	data, err := uc.repo.Get(ctx, top, skip, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("Get", "uc.repo.Get", err)
	}

	// iterate over the data and convert each entity to dto
	d1 := make([]dto.Domain, len(data))

	for i := range data {
		tmpEntity := data[i] // create a new variable to avoid memory aliasing
		d1[i] = *uc.entityToDTO(&tmpEntity)
	}

	return d1, nil
}

func (uc *UseCase) GetDomainByDomainSuffix(ctx context.Context, domainSuffix, tenantID string) (*dto.Domain, error) {
	data, err := uc.repo.GetDomainByDomainSuffix(ctx, domainSuffix, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("GetDomainByDomainSuffix", "uc.repo.GetDomainByDomainSuffix", err)
	}

	if data == nil {
		return nil, ErrNotFound
	}

	d2 := uc.entityToDTO(data)

	return d2, nil
}

func (uc *UseCase) GetByName(ctx context.Context, domainName, tenantID string) (*dto.Domain, error) {
	data, err := uc.repo.GetByName(ctx, domainName, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("GetByName", "uc.repo.GetByName", err)
	}

	if data == nil {
		return nil, ErrNotFound
	}

	d2 := uc.entityToDTO(data)

	return d2, nil
}

// GetByNameWithCert retrieves a domain and its certificate from Vault.
// This should be used when the certificate data is needed (e.g., for provisioning).
func (uc *UseCase) GetByNameWithCert(ctx context.Context, domainName, tenantID string) (*entity.Domain, error) {
	data, err := uc.repo.GetByName(ctx, domainName, tenantID)
	if err != nil {
		return nil, ErrDatabase.Wrap("GetByNameWithCert", "uc.repo.GetByName", err)
	}

	if data == nil {
		return nil, ErrNotFound
	}

	return uc.attachVaultCert(data, tenantID)
}

// attachVaultCert fills in the cert password (and legacy cert) from Vault when it is not in the DB row.
func (uc *UseCase) attachVaultCert(data *entity.Domain, tenantID string) (*entity.Domain, error) {
	if uc.certStore == nil {
		return data, nil
	}

	objStore, ok := uc.certStore.(ObjectStorager)
	if !ok {
		return data, nil
	}

	if data.ProvisioningCert != "" && data.ProvisioningCertPassword != "" {
		return data, nil
	}

	certKey := domainCertKey(tenantID, data.ProfileName)
	if data.ProvisioningCert != "" {
		certKey = domainCertKeyForPFX(tenantID, data.ProfileName, data.ProvisioningCert)
	}

	certData, err := objStore.GetObject(certKey)
	if err != nil {
		uc.log.Warn("Failed to retrieve domain certificate password from Vault: %v", err)

		return nil, ErrCertStore.Wrap("GetByNameWithCert", "objStore.GetObject", err)
	}

	if data.ProvisioningCert == "" {
		// Legacy record: both cert and password came from Vault.
		cert, certOK := certData[certStoreFieldCert]

		password, passwordOK := certData["password"]
		if !certOK || !passwordOK {
			uc.log.Warn("Vault domain certificate data is incomplete: %s", certKey)

			return nil, ErrCertStore.Wrap("GetByNameWithCert", "objStore.GetObject", errVaultCertDataIncomplete)
		}

		data.ProvisioningCert = cert
		data.ProvisioningCertPassword = password

		return data, nil
	}

	password, ok := certData["password"]
	if !ok {
		uc.log.Warn("Vault domain certificate password is missing: %s", certKey)

		return nil, ErrCertStore.Wrap("GetByNameWithCert", "objStore.GetObject", errVaultCertPasswordMissing)
	}

	data.ProvisioningCertPassword = password

	return data, nil
}

func (uc *UseCase) Delete(ctx context.Context, domainName, tenantID string) error {
	var stored *entity.Domain

	if _, ok := uc.certStore.(ObjectStorager); ok {
		var err error

		stored, err = uc.repo.GetByName(ctx, domainName, tenantID)
		if err != nil {
			return ErrDatabase.Wrap("Delete", "uc.repo.GetByName", err)
		}
	}

	isSuccessful, err := uc.repo.Delete(ctx, domainName, tenantID)
	if err != nil {
		return ErrDatabase.Wrap("Delete", "uc.repo.Delete", err)
	}

	if !isSuccessful {
		return ErrNotFound
	}

	if uc.certStore != nil {
		var pfx string
		if stored != nil {
			pfx = stored.ProvisioningCert
			uc.deleteCertFromVault(tenantID, stored.ProfileName, pfx)
		} else {
			uc.deleteCertFromVault(tenantID, domainName, pfx)
		}
	}

	return nil
}

func (uc *UseCase) Update(ctx context.Context, d *dto.Domain) (*dto.Domain, error) {
	snapshot, oldDomain, err := uc.loadForUpdate(ctx, d)
	if err != nil {
		return nil, err
	}

	d1, err := uc.dtoToEntity(d)
	if err != nil {
		return nil, err
	}

	d1.ProfileName = oldDomain.ProfileName

	// Capture the encrypted password generated by dtoToEntity
	encryptedNewPassword := d1.ProvisioningCertPassword

	d1.ExpirationDate = oldDomain.ExpirationDate
	d1.ProvisioningCert = oldDomain.ProvisioningCert
	d1.ProvisioningCertPassword = oldDomain.ProvisioningCertPassword

	if d.ProvisioningCert == "" && normalizeDNSName(d.DomainSuffix) != normalizeDNSName(oldDomain.DomainSuffix) {
		if err := uc.checkStoredCertSuffix(oldDomain, d.DomainSuffix); err != nil {
			return nil, err
		}
	}

	if d.ProvisioningCert != "" {
		if err := uc.applyCertUpdate(d, d1, encryptedNewPassword); err != nil {
			return nil, err
		}
	} else if err := uc.preserveStoredCertFields(snapshot, d.TenantID, d1); err != nil {
		return nil, err
	}

	updated, err := uc.repo.Update(ctx, d1)
	if err != nil {
		return nil, ErrDatabase.Wrap("Update", "uc.repo.Update", err)
	}

	if !updated {
		return nil, ErrNotFound
	}

	updateDomain, err := uc.repo.GetByName(ctx, d.ProfileName, d.TenantID)
	if err != nil {
		return nil, err
	}

	d2 := uc.entityToDTO(updateDomain)

	return d2, nil
}

// loadForUpdate reads the domain once. The snapshot is the raw DB row; old also has the Vault values when needed.
func (uc *UseCase) loadForUpdate(ctx context.Context, d *dto.Domain) (snapshot, old *entity.Domain, err error) {
	stored, err := uc.repo.GetByName(ctx, d.ProfileName, d.TenantID)
	if err != nil {
		return nil, nil, ErrDatabase.Wrap("Update", "uc.repo.GetByName", err)
	}

	if stored == nil {
		return nil, nil, ErrNotFound
	}

	raw := *stored
	old = stored

	// A replacement cert overwrites the stored cert, so a missing Vault entry must not block it.
	if d.ProvisioningCert == "" {
		old, err = uc.attachVaultCert(stored, d.TenantID)
		if err != nil {
			return nil, nil, err
		}
	}

	return &raw, old, nil
}

// preserveStoredCertFields keeps the old cert and password as they are when the update has no new cert.
func (uc *UseCase) preserveStoredCertFields(stored *entity.Domain, tenantID string, updated *entity.Domain) error {
	objStore, ok := uc.certStore.(ObjectStorager)
	if !ok {
		return nil
	}

	if stored.ProvisioningCert != "" && stored.ProvisioningCertPassword != "" {
		updated.ProvisioningCert = stored.ProvisioningCert
		updated.ProvisioningCertPassword = stored.ProvisioningCertPassword

		return nil
	}

	certKey := domainCertKey(tenantID, stored.ProfileName)
	if stored.ProvisioningCert != "" {
		certKey = domainCertKeyForPFX(tenantID, stored.ProfileName, stored.ProvisioningCert)
	}

	certData, err := objStore.GetObject(certKey)
	if err != nil {
		uc.log.Warn("Failed to retrieve domain certificate password from Vault during update: %v", err)

		return ErrCertStore.Wrap("Update", "objStore.GetObject", err)
	}

	if stored.ProvisioningCert == "" {
		_, certOK := certData[certStoreFieldCert]

		_, passwordOK := certData["password"]
		if !certOK || !passwordOK {
			uc.log.Warn("Vault domain certificate data is incomplete during update: %s", certKey)

			return ErrCertStore.Wrap("Update", "objStore.GetObject", errVaultCertDataIncomplete)
		}

		updated.ProvisioningCert = ""
		updated.ProvisioningCertPassword = ""

		return nil
	}

	if _, passwordInVault := certData["password"]; !passwordInVault {
		uc.log.Warn("Vault domain certificate password is missing during update: %s", certKey)

		return ErrCertStore.Wrap("Update", "objStore.GetObject", errVaultCertPasswordMissing)
	}

	updated.ProvisioningCert = stored.ProvisioningCert
	updated.ProvisioningCertPassword = ""

	return nil
}

func (uc *UseCase) Insert(ctx context.Context, d *dto.Domain) (*dto.Domain, error) {
	cert, err := DecryptAndCheckCertExpiration(*d)
	if err != nil {
		return nil, err
	}

	if err := CheckCertDomainSuffix(cert, d.DomainSuffix); err != nil {
		return nil, err
	}

	d1, err := uc.dtoToEntity(d)
	if err != nil {
		return nil, err
	}

	d1.ExpirationDate = cert.NotAfter.Format(time.RFC3339)

	if err := uc.storeCertInVault("Insert", d, d1); err != nil {
		return nil, err
	}

	_, err = uc.repo.Insert(ctx, d1)
	if err != nil {
		return nil, ErrDatabase.Wrap("Insert", "uc.repo.Insert", err)
	}

	newDomain, err := uc.repo.GetByName(ctx, d.ProfileName, d.TenantID)
	if err != nil {
		return nil, err
	}

	d2 := uc.entityToDTO(newDomain)

	return d2, nil
}

// applyCertUpdate validates and stages the replacement certificate before the DB update.
func (uc *UseCase) applyCertUpdate(d *dto.Domain, d1 *entity.Domain, encryptedPassword string) error {
	cert, err := DecryptAndCheckCertExpiration(*d)
	if err != nil {
		return err
	}

	if err := CheckCertDomainSuffix(cert, d.DomainSuffix); err != nil {
		return err
	}

	d1.ExpirationDate = cert.NotAfter.Format(time.RFC3339)
	d1.ProvisioningCert = d.ProvisioningCert
	d1.ProvisioningCertPassword = encryptedPassword

	return uc.storeCertInVault("Update", d, d1)
}

func (uc *UseCase) checkStoredCertSuffix(stored *entity.Domain, domainSuffix string) error {
	if stored.ProvisioningCert == "" {
		return ErrCertDomainSuffix.Wrap("Update", "checkStoredCertSuffix", nil)
	}

	// Database rows hold an encrypted password; Vault holds it in plain text.
	password, err := uc.safeRequirements.Decrypt(stored.ProvisioningCertPassword)
	if err != nil {
		password = stored.ProvisioningCertPassword
	}

	cert, err := DecryptAndCheckCertExpiration(dto.Domain{
		ProvisioningCert:         stored.ProvisioningCert,
		ProvisioningCertPassword: password,
	})
	if err != nil {
		return err
	}

	return CheckCertDomainSuffix(cert, domainSuffix)
}

// storeCertInVault writes the password under a PFX-specific key before the DB update.
func (uc *UseCase) storeCertInVault(operation string, d *dto.Domain, d1 *entity.Domain) error {
	if uc.certStore == nil {
		return nil
	}

	objStore, ok := uc.certStore.(ObjectStorager)
	if !ok {
		return nil
	}

	certKey := domainCertKeyForPFX(d1.TenantID, d1.ProfileName, d.ProvisioningCert)

	err := objStore.SetObject(certKey, map[string]string{
		"password": d.ProvisioningCertPassword,
	})
	if err != nil {
		uc.log.Warn("Failed to write domain certificate password to Vault: %v", err)

		return ErrCertStore.Wrap(operation, "objStore.SetObject", err)
	}

	d1.ProvisioningCert = d.ProvisioningCert
	d1.ProvisioningCertPassword = ""

	uc.log.Info("Domain certificate password stored in Vault, pfx stored as-is in database: %s", certKey)

	return nil
}

// deleteCertFromVault removes legacy and PFX-specific domain secrets.
func (uc *UseCase) deleteCertFromVault(tenantID, profileName, pfx string) {
	keys := []string{domainCertKey(tenantID, profileName)}
	if pfx != "" {
		keys = append(keys, domainCertKeyForPFX(tenantID, profileName, pfx))
	}

	for _, key := range keys {
		if err := uc.certStore.DeleteKeyValue(key); err != nil {
			uc.log.Warn("Failed to delete domain certificate from Vault: %v", err)
		} else {
			uc.log.Info("Domain certificate deleted from Vault: %s", key)
		}
	}
}

func DecryptAndCheckCertExpiration(domain dto.Domain) (*x509.Certificate, error) {
	// Decode the base64 encoded PFX certificate
	pfxData, err := base64.StdEncoding.DecodeString(domain.ProvisioningCert)
	if err != nil {
		return nil, ErrCertFormat.Wrap("DecryptAndCheckCertExpiration", "base64.StdEncoding.DecodeString", err)
	}

	// Convert the PFX data to x509 cert
	key, first, caCerts, err := pkcs12.DecodeChain(pfxData, domain.ProvisioningCertPassword)
	if err != nil {
		if errors.Is(err, pkcs12.ErrIncorrectPassword) {
			return nil, ErrCertPassword.Wrap("DecryptAndCheckCertExpiration", "pkcs12.DecodeChain", err)
		}

		return nil, ErrCertFormat.Wrap("DecryptAndCheckCertExpiration", "pkcs12.DecodeChain", err)
	}

	// The leaf is not necessarily the first bag, so match it to the private key.
	cert := leafCert(key, append([]*x509.Certificate{first}, caCerts...))
	if cert == nil {
		return nil, ErrCertFormat.Wrap("DecryptAndCheckCertExpiration", "leafCert", nil)
	}

	// Check the expiration date of the certificate
	if cert.NotAfter.Before(time.Now()) {
		return nil, ErrCertExpiration.Wrap("DecryptAndCheckCertExpiration", "x509Cert.NotAfter.Before", nil)
	}

	return cert, nil
}

func leafCert(key any, certs []*x509.Certificate) *x509.Certificate {
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil
	}

	for _, c := range certs {
		if pub, ok := c.PublicKey.(interface{ Equal(x crypto.PublicKey) bool }); ok && pub.Equal(signer.Public()) {
			return c
		}
	}

	return nil
}

// CheckCertDomainSuffix verifies that domainSuffix matches the provisioning
// certificate CN per Intel's remote configuration rules.
func CheckCertDomainSuffix(cert *x509.Certificate, domainSuffix string) error {
	if cert == nil || cert.Subject.CommonName == "" {
		return ErrCertDomainSuffix.Wrap("CheckCertDomainSuffix", "cert.Subject.CommonName", nil)
	}

	cn := normalizeDNSName(cert.Subject.CommonName)
	suffix := normalizeDNSName(domainSuffix)

	if suffix == "" || !certCoversSuffix(cn, suffix) {
		return ErrCertDomainSuffix.Wrap("CheckCertDomainSuffix", "certCoversSuffix", nil)
	}

	return nil
}

// certCoversSuffix reports whether a certificate with Common Name cn covers the
// DNS suffix. Both arguments must already be normalized.
func certCoversSuffix(cn, suffix string) bool {
	if base, isWildcard := strings.CutPrefix(cn, "*."); isWildcard {
		// "*.com" must not cover the whole TLD.
		if !strings.Contains(base, ".") {
			return false
		}

		return suffix == base ||
			strings.HasSuffix(suffix, "."+base) ||
			(strings.Contains(suffix, ".") && strings.HasSuffix(base, "."+suffix))
	}

	if suffix == cn {
		return true
	}

	_, domain, hasHost := strings.Cut(cn, ".")

	// The remainder must still be a domain ("vprodemo.com"), never a bare TLD.
	return hasHost && strings.Contains(domain, ".") && suffix == domain
}

// normalizeDNSName lower-cases a DNS name and strips surrounding whitespace so
// comparisons are purely structural. A trailing root dot is kept: it would be
// stored verbatim and never match the suffix a device reports at activation.
func normalizeDNSName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// convert dto.Domain to entity.Domain.
func (uc *UseCase) dtoToEntity(d *dto.Domain) (*entity.Domain, error) {
	d1 := &entity.Domain{
		ProfileName:                   d.ProfileName,
		DomainSuffix:                  d.DomainSuffix,
		ProvisioningCert:              d.ProvisioningCert,
		ProvisioningCertPassword:      d.ProvisioningCertPassword,
		ProvisioningCertStorageFormat: d.ProvisioningCertStorageFormat,
		TenantID:                      d.TenantID,
		Version:                       d.Version,
	}

	var err error

	d1.ProvisioningCertPassword, err = uc.safeRequirements.Encrypt(d.ProvisioningCertPassword)
	if err != nil {
		return nil, ErrDomainsUseCase.Wrap("dtoToEntity", "failed to encrypt provisioning cert password", err)
	}

	return d1, nil
}

// convert entity.Domain to dto.Domain.
func (uc *UseCase) entityToDTO(d *entity.Domain) *dto.Domain {
	// parse expiration date
	var expirationDate time.Time

	var err error

	if d.ExpirationDate != "" {
		expirationDate, err = time.Parse(time.RFC3339, d.ExpirationDate)
		if err != nil {
			uc.log.Warn("failed to parse expiration date")
		}
	}

	d1 := &dto.Domain{
		ProfileName:  d.ProfileName,
		DomainSuffix: d.DomainSuffix,
		// ProvisioningCert:              d.ProvisioningCert,
		// ProvisioningCertPassword:      d.ProvisioningCertPassword,
		ProvisioningCertStorageFormat: d.ProvisioningCertStorageFormat,
		ExpirationDate:                expirationDate,
		TenantID:                      d.TenantID,
		Version:                       d.Version,
	}

	return d1
}
