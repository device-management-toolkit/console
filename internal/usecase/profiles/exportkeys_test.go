package profiles

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	"github.com/device-management-toolkit/console/internal/entity"
	dtov1 "github.com/device-management-toolkit/console/internal/entity/dto/v1"
	cryptomocks "github.com/device-management-toolkit/console/internal/mocks/crypto"
	"github.com/device-management-toolkit/console/internal/usecase/profilewificonfigs"
	"github.com/device-management-toolkit/console/pkg/logger"
)

func newTestExportKeyStore(now *time.Time) *exportKeyStore {
	s := newExportKeyStore()
	s.now = func() time.Time { return *now }

	return s
}

func TestExportKeyStoreTakeIsSingleUse(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := newTestExportKeyStore(&now)

	id, expiresAt, err := s.put("secret", "tenant")
	require.NoError(t, err)
	require.NotEmpty(t, id)
	require.Equal(t, now.Add(exportKeyTTL), expiresAt)

	key, ok := s.take(id, "tenant")
	require.True(t, ok)
	require.Equal(t, "secret", key)

	_, ok = s.take(id, "tenant")
	require.False(t, ok)
}

func TestExportKeyStoreTenantMismatchKeepsKey(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := newTestExportKeyStore(&now)

	id, _, err := s.put("secret", "tenant-a")
	require.NoError(t, err)

	_, ok := s.take(id, "tenant-b")
	require.False(t, ok)

	key, ok := s.take(id, "tenant-a")
	require.True(t, ok)
	require.Equal(t, "secret", key)
}

func TestExportKeyStoreExpired(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := newTestExportKeyStore(&now)

	id, _, err := s.put("secret", "tenant")
	require.NoError(t, err)

	now = now.Add(exportKeyTTL)

	_, ok := s.take(id, "tenant")
	require.False(t, ok)
	require.Empty(t, s.keys)
}

func TestExportKeyStorePutPurgesExpired(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := newTestExportKeyStore(&now)

	oldID, _, err := s.put("old", "tenant")
	require.NoError(t, err)

	now = now.Add(exportKeyTTL)
	newID, _, err := s.put("new", "tenant")
	require.NoError(t, err)

	require.NotContains(t, s.keys, oldID)
	require.Contains(t, s.keys, newID)
}

func TestExportKeyStorePutEvictsOldestKeyForTenantAtCapacity(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := newTestExportKeyStore(&now)

	var oldestID string

	for i := 0; i < maxExportKeysPerTenant; i++ {
		now = now.Add(time.Nanosecond)
		id, _, err := s.put("secret", "tenant-a")
		require.NoError(t, err)

		if i == 0 {
			oldestID = id
		}
	}

	otherTenantID, _, err := s.put("other-secret", "tenant-b")
	require.NoError(t, err)

	newID, _, err := s.put("new-secret", "tenant-a")
	require.NoError(t, err)

	require.Len(t, s.keys, maxExportKeysPerTenant+1)
	require.NotContains(t, s.keys, oldestID)
	require.Contains(t, s.keys, otherTenantID)
	require.Contains(t, s.keys, newID)
}

func TestExportKeyStorePutAtGlobalCapacityDoesNotEvictOtherTenants(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := newTestExportKeyStore(&now)

	for i := 0; i < maxStoredExportKeys; i++ {
		id := fmt.Sprintf("key-%d", i)
		s.keys[id] = exportKeyEntry{
			key:       "secret",
			tenantID:  fmt.Sprintf("tenant-%d", i/maxExportKeysPerTenant),
			expiresAt: now.Add(exportKeyTTL),
		}
	}

	newID, _, err := s.put("new-secret", "new-tenant")

	require.ErrorIs(t, err, ErrExportKeyStoreFull)
	require.Empty(t, newID)
	require.Len(t, s.keys, maxStoredExportKeys)
	require.Contains(t, s.keys, "key-0")
	require.Contains(t, s.keys, "key-999")
}

func TestExportWithKeyIDPropagatesStoreFull(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	log := &exportKeyTestLogger{}
	useCase := newExportKeyTestUseCase(&entity.Profile{
		ProfileName: "profile",
		TenantID:    "new-tenant",
		Activation:  "ccmactivate",
	}, log)
	useCase.exportKeys.now = func() time.Time { return now }

	for i := 0; i < maxStoredExportKeys; i++ {
		useCase.exportKeys.keys[fmt.Sprintf("key-%d", i)] = exportKeyEntry{
			key:       "secret",
			tenantID:  fmt.Sprintf("tenant-%d", i/maxExportKeysPerTenant),
			expiresAt: now.Add(exportKeyTTL),
		}
	}

	content, keyID, expiresAt, err := useCase.ExportWithKeyID(context.Background(), "profile", "", "new-tenant")

	require.ErrorIs(t, err, ErrExportKeyStoreFull)
	require.Empty(t, content)
	require.Empty(t, keyID)
	require.True(t, expiresAt.IsZero())
	require.Zero(t, log.infoCalls)
}

func TestExportWithKeyIDLogsIssuedKeyMetadataWithoutSecret(t *testing.T) {
	t.Parallel()

	log := &exportKeyTestLogger{}
	useCase := newExportKeyTestUseCase(&entity.Profile{
		ProfileName: "profile",
		TenantID:    "tenant-a",
		Activation:  "ccmactivate",
	}, log)

	content, keyID, _, err := useCase.ExportWithKeyID(context.Background(), "profile", "", "tenant-a")

	require.NoError(t, err)
	require.Equal(t, "encrypted", content)
	require.NotEmpty(t, keyID)
	require.Equal(t, 1, log.infoCalls)
	require.Equal(t, "profile export key issued", log.infoMessage)
	require.Equal(t, []any{"keyID", keyID, "tenantID", "tenant-a", "profileName", "profile"}, log.infoArgs)
	require.NotContains(t, log.infoArgs, "key")
}

func newExportKeyTestUseCase(profile *entity.Profile, log *exportKeyTestLogger) *UseCase {
	repo := exportKeyTestRepository{profile: profile}
	profileWiFi := exportKeyTestProfileWiFi{}

	return New(repo, nil, profileWiFi, nil, log, nil, nil, cryptomocks.MockCrypto{}, false)
}

type exportKeyTestRepository struct {
	Repository
	profile *entity.Profile
}

func (r exportKeyTestRepository) GetByName(context.Context, string, string) (*entity.Profile, error) {
	return r.profile, nil
}

type exportKeyTestProfileWiFi struct {
	profilewificonfigs.Feature
}

func (exportKeyTestProfileWiFi) GetByProfileName(context.Context, string, string) ([]dtov1.ProfileWiFiConfigs, error) {
	return nil, nil
}

type exportKeyTestLogger struct {
	infoCalls   int
	infoMessage string
	infoArgs    []any
}

func (*exportKeyTestLogger) Debug(any, ...any) {}

func (l *exportKeyTestLogger) Info(message string, args ...any) {
	l.infoCalls++
	l.infoMessage = message
	l.infoArgs = args
}

func (*exportKeyTestLogger) Warn(string, ...any) {}

func (*exportKeyTestLogger) Error(any, ...any) {}

func (*exportKeyTestLogger) Fatal(any, ...any) {}

var (
	_ logger.Interface = (*exportKeyTestLogger)(nil)
	_ security.Cryptor = cryptomocks.MockCrypto{}
)
