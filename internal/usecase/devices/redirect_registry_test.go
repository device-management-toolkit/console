package devices

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
)

func TestRedirectRegistryRejectsDuplicateReservation(t *testing.T) {
	t.Parallel()

	r := newRedirectRegistry()

	_, err := r.reserve(newRedirectKey("tenant", "ABC-123", "KVM"))
	require.NoError(t, err)

	_, err = r.reserve(newRedirectKey("tenant", "abc-123", "kvm"))
	require.ErrorIs(t, err, ErrRedirectInProgress)

	_, err = r.reserve(newRedirectKey("other", "abc-123", "kvm"))
	require.NoError(t, err)

	_, err = r.reserve(newRedirectKey("tenant", "abc-123", "sol"))
	require.NoError(t, err)
}

func TestRedirectRegistryConnectedLifecycle(t *testing.T) {
	t.Parallel()

	r := newRedirectRegistry()
	key := newRedirectKey("tenant", "abc-123", "kvm")

	res, err := r.reserve(key)
	require.NoError(t, err)
	require.False(t, r.connected(key), "a reservation is not connected until RedirectConnect succeeds")

	done := make(chan struct{})
	r.markConnected(res, done)
	require.True(t, r.connected(key))

	close(done)
	require.False(t, r.connected(key), "a canceled session reports disconnected")

	_, err = r.reserve(key)
	require.ErrorIs(t, err, ErrRedirectInProgress, "the reservation is held until cleanup releases it")

	r.release(res)

	_, err = r.reserve(key)
	require.NoError(t, err)
}

func TestRedirectRegistryReleaseOnlyRemovesOwnReservation(t *testing.T) {
	t.Parallel()

	r := newRedirectRegistry()
	key := newRedirectKey("tenant", "abc-123", "kvm")

	stale, err := r.reserve(key)
	require.NoError(t, err)
	r.release(stale)

	current, err := r.reserve(key)
	require.NoError(t, err)
	r.markConnected(current, make(chan struct{}))

	r.release(stale)
	require.True(t, r.connected(key))
}

func TestGetRedirectStatus(t *testing.T) {
	t.Parallel()

	uc := &UseCase{redirectSessions: newRedirectRegistry()}

	for _, mode := range []string{redirectModeKVM, redirectModeIDER} {
		res, err := uc.redirectSessions.reserve(newRedirectKey("tenant", "ABC-123", mode))
		require.NoError(t, err)
		uc.redirectSessions.markConnected(res, make(chan struct{}))
	}

	_, err := uc.redirectSessions.reserve(newRedirectKey("tenant", "abc-123", redirectModeSOL))
	require.NoError(t, err)

	require.Equal(t, dto.RedirectStatus{IsKVMConnected: true, IsIDERConnected: true}, uc.GetRedirectStatus("tenant", "abc-123"))
	require.Equal(t, dto.RedirectStatus{}, uc.GetRedirectStatus("other", "abc-123"))
}
