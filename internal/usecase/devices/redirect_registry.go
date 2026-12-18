package devices

import (
	"errors"
	"strings"
	"sync"

	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
)

const (
	redirectModeKVM  = "kvm"
	redirectModeSOL  = "sol"
	redirectModeIDER = "ider"
)

var ErrRedirectInProgress = errors.New("a redirection session for this device and mode is already in progress")

type redirectKey struct {
	tenantID string
	guid     string
	mode     string
}

func newRedirectKey(tenantID, guid, mode string) redirectKey {
	return redirectKey{
		tenantID: tenantID,
		guid:     strings.ToLower(guid),
		mode:     strings.ToLower(mode),
	}
}

type redirectReservation struct {
	key redirectKey
	// done is set once RedirectConnect succeeds; once closed the session reports disconnected.
	done <-chan struct{}
}

// redirectRegistry tracks redirection sessions held by this Console instance only.
type redirectRegistry struct {
	mu       sync.Mutex
	sessions map[redirectKey]*redirectReservation
}

func newRedirectRegistry() *redirectRegistry {
	return &redirectRegistry{sessions: make(map[redirectKey]*redirectReservation)}
}

func (r *redirectRegistry) reserve(key redirectKey) (*redirectReservation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.sessions[key]; ok {
		return nil, ErrRedirectInProgress
	}

	res := &redirectReservation{key: key}
	r.sessions[key] = res

	return res, nil
}

func (r *redirectRegistry) markConnected(res *redirectReservation, done <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()

	res.done = done
}

// release removes res only if it still owns its key.
func (r *redirectRegistry) release(res *redirectReservation) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.sessions[res.key] == res {
		delete(r.sessions, res.key)
	}
}

func (r *redirectRegistry) connected(key redirectKey) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	res, ok := r.sessions[key]
	if !ok || res.done == nil {
		return false
	}

	select {
	case <-res.done:
		return false
	default:
		return true
	}
}

// GetRedirectStatus reports the redirection sessions this Console instance holds for the device.
func (uc *UseCase) GetRedirectStatus(tenantID, guid string) dto.RedirectStatus {
	return dto.RedirectStatus{
		IsKVMConnected:  uc.redirectSessions.connected(newRedirectKey(tenantID, guid, redirectModeKVM)),
		IsSOLConnected:  uc.redirectSessions.connected(newRedirectKey(tenantID, guid, redirectModeSOL)),
		IsIDERConnected: uc.redirectSessions.connected(newRedirectKey(tenantID, guid, redirectModeIDER)),
	}
}
