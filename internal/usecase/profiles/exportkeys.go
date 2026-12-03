package profiles

import (
	"crypto/rand"
	"sync"
	"time"
)

const (
	exportKeyTTL           = 10 * time.Minute
	maxStoredExportKeys    = 1_000
	maxExportKeysPerTenant = 50
)

type exportKeyEntry struct {
	key       string
	tenantID  string
	expiresAt time.Time
}

// exportKeyStore holds profile export keys in memory so they can be claimed once, separately from the ciphertext.
// Keys are per-instance and lost on restart: claims must reach the exporting instance before it restarts.
type exportKeyStore struct {
	mu   sync.Mutex
	keys map[string]exportKeyEntry
	now  func() time.Time
}

func newExportKeyStore() *exportKeyStore {
	return &exportKeyStore{
		keys: make(map[string]exportKeyEntry),
		now:  time.Now,
	}
}

func (s *exportKeyStore) put(key, tenantID string) (keyID string, expiresAt time.Time, err error) {
	keyID = rand.Text()

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	for id, e := range s.keys {
		if !now.Before(e.expiresAt) {
			delete(s.keys, id)
		}
	}

	var (
		tenantCount    int
		oldestTenantID string
		oldestExpiry   time.Time
	)

	for id, e := range s.keys {
		if e.tenantID == tenantID {
			tenantCount++

			if oldestTenantID == "" || e.expiresAt.Before(oldestExpiry) {
				oldestTenantID = id
				oldestExpiry = e.expiresAt
			}
		}
	}

	if tenantCount >= maxExportKeysPerTenant {
		delete(s.keys, oldestTenantID)
	} else if len(s.keys) >= maxStoredExportKeys {
		return "", time.Time{}, ErrExportKeyStoreFull
	}

	expiresAt = now.Add(exportKeyTTL)
	s.keys[keyID] = exportKeyEntry{key: key, tenantID: tenantID, expiresAt: expiresAt}

	return keyID, expiresAt, nil
}

func (s *exportKeyStore) take(keyID, tenantID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	e, ok := s.keys[keyID]
	// A different tenant must not be able to burn another tenant's key.
	if !ok || e.tenantID != tenantID {
		return "", false
	}

	delete(s.keys, keyID)

	if !s.now().Before(e.expiresAt) {
		return "", false
	}

	return e.key, true
}
