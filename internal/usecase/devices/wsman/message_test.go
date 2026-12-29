package wsman

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gwmconfig "github.com/device-management-toolkit/go-wsman-messages/v2/pkg/config"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/client"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/entity"
	dto "github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/pkg/logger"
)

// passthroughCryptor is a minimal test-local security.Cryptor implementation.
// Inlined to avoid the import cycle with internal/mocks.
type passthroughCryptor struct{}

func (passthroughCryptor) Decrypt(cipherText string) (string, error) { return cipherText, nil }

func (passthroughCryptor) Encrypt(plainText string) (string, error) { return plainText, nil }

func (passthroughCryptor) EncryptWithKey(plainText, _ string) (string, error) { return plainText, nil }
func (passthroughCryptor) GenerateKey() string                                { return "" }
func (passthroughCryptor) ReadAndDecryptFile(string) (gwmconfig.Configuration, error) {
	return gwmconfig.Configuration{}, nil
}

// TestSetupWsmanClientCancelledContextDoesNotDeadlockWorker is a regression test
// for a deadlock where a caller whose context was canceled would abandon an
// unbuffered resultChan, leaving the single Worker goroutine permanently stuck
// on its send. All subsequent wsman requests would then pile up in requestQueue
// with no one to process them, causing every future wsman-dependent API call
// to time out with 408.
func TestSetupWsmanClientCancelledContextDoesNotDeadlockWorker(t *testing.T) { //nolint:paralleltest // mutates package-level state (requestQueue, queueTickTime, connections)
	// Mutates package-level state (requestQueue, queueTickTime, connections).
	origTick := queueTickTime
	queueTickTime = 1 * time.Millisecond

	t.Cleanup(func() { queueTickTime = origTick })

	guid := "cancel-deadlock-regression-guid"

	t.Cleanup(func() { RemoveConnection(guid) })

	// Pre-populate a CIRA connection entry so the SetupWsmanClient closure
	// deterministically reaches the `resultChan <- connection` send path
	// without any network I/O.
	SetConnectionEntry(guid, &ConnectionEntry{
		IsCIRA: true,
		Timer:  time.AfterFunc(time.Hour, func() {}),
	})

	g := NewGoWSMANMessages(logger.New("error"), passthroughCryptor{})

	device := entity.Device{
		GUID:        guid,
		MPSUsername: "mpsuser",
		Username:    "user",
		Password:    "pw",
	}

	// Call 1: context is pre-canceled and NO worker is running yet, so the
	// closure sits in requestQueue while the caller returns immediately via
	// ctx.Done. The result receiver is abandoned before the closure executes.
	ctxCancelled, cancelFirst := context.WithCancel(context.Background())
	cancelFirst()

	_, err := g.SetupWsmanClient(ctxCancelled, device, false, false)
	require.Error(t, err, "first call must return the cancellation error")

	// Start the Worker AFTER the first caller has abandoned its resultChan.
	// Without the fix, the worker will now dequeue the closure and block
	// forever trying to send on the unbuffered, receiver-less resultChan.
	stopWorker := make(chan struct{})
	workerDone := make(chan struct{})

	go func() {
		defer close(workerDone)

		for {
			select {
			case <-stopWorker:
				return
			case req := <-requestQueue:
				req()
				time.Sleep(queueTickTime)
			}
		}
	}()

	t.Cleanup(func() {
		close(stopWorker)
		// If the worker is deadlocked the test has already failed; don't
		// wait forever for it to exit.
		select {
		case <-workerDone:
		case <-time.After(time.Second):
		}
	})

	// Call 2: a fresh, uncancelled request. If the worker is wedged on the
	// abandoned send from call 1, this call never returns.
	ctx, cancelSecond := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelSecond()

	done := make(chan error, 1)

	go func() {
		_, err := g.SetupWsmanClient(ctx, device, false, false)
		done <- err
	}()

	select {
	case err := <-done:
		assert.NoError(t, err, "second call must succeed after a canceled first call")
	case <-time.After(3 * time.Second):
		t.Fatal("Worker is deadlocked: SetupWsmanClient did not process a new request after a canceled one")
	}
}

func TestWaitForAuthenticationCanceledContextKeepsEntryExpiryTimer(t *testing.T) {
	t.Parallel()

	const guid = "canceled-auth-wait-keeps-entry-timer"

	entry := &ConnectionEntry{Timer: time.AfterFunc(time.Hour, func() {})}
	SetConnectionEntry(guid, entry)
	t.Cleanup(func() { RemoveConnection(guid) })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := waitForAuthentication(ctx, guid, entry, wsman.NewMessages(client.Parameters{}).Client, client.Parameters{})
	require.Error(t, err)
	assert.True(t, entry.Timer.Stop(), "the cached entry still owns an active expiry timer")
}

// TestDestroyWsmanClient_PreservesCIRAEntry is a regression test for a bug
// where a PATCH on a CIRA-managed device would call DestroyWsmanClient and
// remove the tunnel registration, orphaning the live socket: the underlying
// TCP connection stayed open (so AMT never reconnected) but every subsequent
// SetupWsmanClient returned ErrCIRADeviceNotConnected. The CIRA tunnel is
// re-registered only on a fresh APF auth, which the orphan state prevents.
func TestDestroyWsmanClient_PreservesCIRAEntry(t *testing.T) {
	t.Parallel()

	guid := "destroy-preserves-cira-entry"

	t.Cleanup(func() { RemoveConnection(guid) })

	SetConnectionEntry(guid, &ConnectionEntry{
		IsCIRA: true,
		Timer:  time.AfterFunc(time.Hour, func() {}),
	})

	g := NewGoWSMANMessages(logger.New("error"), passthroughCryptor{})
	g.DestroyWsmanClient(dto.Device{GUID: guid})

	require.NotNil(t, GetConnectionEntry(guid),
		"DestroyWsmanClient must preserve CIRA entries; the TCP tunnel is the only registration path")
}

func TestDestroyWsmanClient_RemovesNonCIRAEntry(t *testing.T) {
	t.Parallel()

	guid := "destroy-removes-non-cira-entry"

	t.Cleanup(func() { RemoveConnection(guid) })

	SetConnectionEntry(guid, &ConnectionEntry{
		IsCIRA: false,
		Timer:  time.AfterFunc(time.Hour, func() {}),
	})

	g := NewGoWSMANMessages(logger.New("error"), passthroughCryptor{})
	g.DestroyWsmanClient(dto.Device{GUID: guid})

	require.Nil(t, GetConnectionEntry(guid),
		"DestroyWsmanClient must remove non-CIRA entries so the cache is rebuilt with current credentials")
}

func TestDestroyWsmanClient_MissingEntryIsNoop(t *testing.T) {
	t.Parallel()

	g := NewGoWSMANMessages(logger.New("error"), passthroughCryptor{})
	// Should not panic when the entry is absent.
	g.DestroyWsmanClient(dto.Device{GUID: "destroy-missing-entry"})
}

func TestDestroyWsmanClient_PreservesReplacementAfterRead(t *testing.T) {
	t.Parallel()

	const guid = "destroy-preserves-replacement"

	direct := &ConnectionEntry{Timer: time.AfterFunc(time.Hour, func() {})}
	SetConnectionEntry(guid, direct)
	t.Cleanup(func() { RemoveConnection(guid) })

	observed := GetConnectionEntry(guid)
	replacement := &ConnectionEntry{IsCIRA: true}
	SetConnectionEntry(guid, replacement)

	destroyWsmanClientEntry(guid, observed)
	require.Same(t, replacement, GetConnectionEntry(guid))
	require.False(t, direct.Timer.Stop())
}

// TestSetupWsmanClientSlowDeviceDoesNotDelayOthers is a regression test for
// #1247: a device that never authenticates made every other device's setup
// time out, because the wait for authentication ran inside the closure drained
// by the single Worker goroutine. The wait itself is unchanged; it now runs on
// the caller's goroutine, so the Worker stays free.
func TestSetupWsmanClientSlowDeviceDoesNotDelayOthers(t *testing.T) { //nolint:paralleltest // mutates package-level state (requestQueue, waitForAuth, connections)
	const (
		slowGUID    = "issue-1247-slow-device"
		healthyGUID = "issue-1247-healthy-device"
		budget      = 3 * time.Second
	)

	if config.ConsoleConfig == nil {
		config.ConsoleConfig = &config.Config{}

		t.Cleanup(func() { config.ConsoleConfig = nil })
	}

	// Keep the slow device waiting well past the budget without making the
	// test sit through the production 30s.
	origWait := waitForAuth
	waitForAuth = time.Minute

	t.Cleanup(func() { waitForAuth = origWait })
	t.Cleanup(func() { RemoveConnection(slowGUID); RemoveConnection(healthyGUID) })

	// A cached, unauthenticated entry pointing at a black-hole address: the
	// authentication wait will run to its full timeout.
	SetConnectionEntry(slowGUID, &ConnectionEntry{
		WsmanMessages: wsman.NewMessages(client.Parameters{
			Target: "192.0.2.1", Username: "u", Password: "p", UseDigest: true,
		}),
		Timer: time.AfterFunc(time.Hour, func() {}),
	})
	require.False(t, GetConnectionEntry(slowGUID).WsmanMessages.Client.IsAuthenticated(),
		"the slow device must start out unauthenticated for this test to exercise the wait")

	stopWorker := make(chan struct{})
	workerDone := make(chan struct{})

	go func() {
		defer close(workerDone)

		for {
			select {
			case <-stopWorker:
				return
			case req := <-requestQueue:
				req()
				// Stands in for the Worker's queueTickTime throttle without
				// mutating that package-level var out from under it.
				time.Sleep(time.Millisecond)
			}
		}
	}()

	t.Cleanup(func() {
		close(stopWorker)

		select {
		case <-workerDone:
		case <-time.After(time.Second):
		}
	})

	g := NewGoWSMANMessages(logger.New("error"), passthroughCryptor{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup

	wg.Add(1)

	go func() {
		defer wg.Done()

		_, _ = g.SetupWsmanClient(ctx, entity.Device{GUID: slowGUID, Hostname: "192.0.2.1", Username: "u", Password: "p"}, false, false)
	}()

	t.Cleanup(wg.Wait)

	// Give the slow request time to reach the Worker and start waiting.
	time.Sleep(50 * time.Millisecond)

	done := make(chan error, 1)

	go func() {
		_, err := g.SetupWsmanClient(ctx, entity.Device{GUID: healthyGUID, Hostname: "192.0.2.2", Username: "u", Password: "p"}, false, false)
		done <- err
	}()

	select {
	case err := <-done:
		require.NoError(t, err, "the healthy device must set up successfully")
	case <-time.After(budget):
		t.Fatal("a slow device is still delaying every other device's setup (#1247)")
	}
}

// shortExpiry makes cached connections expire quickly for one test.
func shortExpiry(t *testing.T) time.Duration {
	t.Helper()

	if config.ConsoleConfig == nil {
		config.ConsoleConfig = &config.Config{}

		t.Cleanup(func() { config.ConsoleConfig = nil })
	}

	orig := expireAfter
	expireAfter = 50 * time.Millisecond

	t.Cleanup(func() { expireAfter = orig })

	return expireAfter
}

// A direct connection's expiry must only remove that connection. When the
// device connects over CIRA before the expiry fires, the CIRA connection is
// the one cached for the device and has to stay.
func TestDirectConnectionExpiryKeepsNewerCIRAConnection(t *testing.T) { //nolint:paralleltest // mutates package-level state (expireAfter, connections)
	const guid = "expiry-direct-then-cira"

	expiry := shortExpiry(t)

	t.Cleanup(func() { RemoveConnection(guid) })

	g := NewGoWSMANMessages(logger.New("error"), nil)

	direct, _ := g.setupWsmanClientInternal(entity.Device{GUID: guid, Hostname: "192.0.2.1"}, false, false)
	require.True(t, GetConnectionEntry(guid) == direct, "the direct connection is cached")

	cira := &ConnectionEntry{IsCIRA: true, Timer: time.NewTimer(time.Hour)}
	SetConnectionEntry(guid, cira)

	time.Sleep(4 * expiry)

	require.True(t, GetConnectionEntry(guid) == cira, "the direct connection's expiry removed the CIRA connection")
}

// Setting up a client for a device that is cached over CIRA must not arm an
// expiry for it: the CIRA connection lives until the device disconnects.
func TestSetupOverCachedCIRAConnectionDoesNotExpireIt(t *testing.T) { //nolint:paralleltest // mutates package-level state (expireAfter, connections)
	const guid = "expiry-cira-reuse"

	expiry := shortExpiry(t)

	t.Cleanup(func() { RemoveConnection(guid) })

	cira := &ConnectionEntry{IsCIRA: true, Timer: time.NewTimer(time.Hour)}
	SetConnectionEntry(guid, cira)

	g := NewGoWSMANMessages(logger.New("error"), nil)

	got, _ := g.setupWsmanClientInternal(entity.Device{GUID: guid, Hostname: "192.0.2.1"}, false, false)
	require.True(t, got == cira, "the cached CIRA connection is reused")

	time.Sleep(4 * expiry)

	require.True(t, GetConnectionEntry(guid) == cira, "setting up a client expired the CIRA connection")
}

// An expired direct connection is still removed.
func TestDirectConnectionExpires(t *testing.T) { //nolint:paralleltest // mutates package-level state (expireAfter, connections)
	const guid = "expiry-direct"

	expiry := shortExpiry(t)

	t.Cleanup(func() { RemoveConnection(guid) })

	g := NewGoWSMANMessages(logger.New("error"), nil)

	direct, _ := g.setupWsmanClientInternal(entity.Device{GUID: guid, Hostname: "192.0.2.1"}, false, false)
	require.True(t, GetConnectionEntry(guid) == direct, "the direct connection is cached")

	require.Eventually(t, func() bool { return GetConnectionEntry(guid) == nil }, 40*expiry, expiry)
}

// A device whose record carries a CIRA username is reached through its CIRA tunnel. If the cache
// still holds the direct connection from before the device was given the CIRA profile, that entry
// is not a tunnel: it has no network connection, and using it as one panicked on the first write.
func TestSetupWsmanClientDirectEntryIsNotUsedAsCIRATunnel(t *testing.T) { //nolint:paralleltest // mutates package-level state (requestQueue, queueTickTime, connections)
	const guid = "direct-entry-not-a-tunnel"

	origTick := queueTickTime
	queueTickTime = time.Millisecond

	t.Cleanup(func() { queueTickTime = origTick })

	direct := &ConnectionEntry{Timer: time.NewTimer(time.Hour)} // IsCIRA is false and there is no Conny, like a direct connection
	SetConnectionEntry(guid, direct)

	t.Cleanup(func() { RemoveConnection(guid) })

	stopWorker := make(chan struct{})
	workerDone := make(chan struct{})

	go func() {
		defer close(workerDone)

		for {
			select {
			case <-stopWorker:
				return
			case req := <-requestQueue:
				req()
				time.Sleep(queueTickTime)
			}
		}
	}()

	// The worker reads queueTickTime, so it must be gone before the cleanup above restores it.
	t.Cleanup(func() {
		close(stopWorker)
		<-workerDone
	})

	g := NewGoWSMANMessages(logger.New("error"), passthroughCryptor{})
	device := entity.Device{GUID: guid, MPSUsername: "mpsuser", Username: "user", Password: "pw"}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := g.SetupWsmanClient(ctx, device, false, false)
	require.ErrorIs(t, err, ErrCIRADeviceNotConnected, "a direct entry must not be taken for the device's CIRA tunnel")
	require.False(t, direct.IsCIRA, "the direct entry is left as it was")
}

// TestCheckEncodedUUID: only 16 base64-encoded bytes may reach the library's
// UUID decoder, which would panic on anything shorter.
func TestCheckEncodedUUID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		encoded string
		wantErr bool
	}{
		{"sixteen bytes", "AAECAwQFBgcICQoLDA0ODw==", false},
		{"empty reply", "", true},
		{"too short", "AAEC", true},
		{"not base64", "not base64!", true},
	}

	for _, tt := range tests {
		tt := tt

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := checkEncodedUUID(tt.encoded)
			if tt.wantErr {
				require.ErrorIs(t, err, ErrInvalidAMTUUID)

				return
			}

			require.NoError(t, err)
		})
	}
}
