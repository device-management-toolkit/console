// Package middleware's internal tests access unexported limiter state to cover time and capacity edges.

package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/time/rate"

	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/pkg/logger"
)

func TestRemotePeerAddressReturnsOriginalWhenNotHostPort(t *testing.T) {
	t.Parallel()

	remoteAddr := "invalid-remote-address"

	require.Equal(t, remoteAddr, remotePeerAddress(remoteAddr))
}

func TestLimitProfileExportRequestsUsesDirectPeerIP(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	limiter := newProfileExportLimiter(func() time.Time { return fixedNow })
	engine := gin.New()
	exports := 0

	engine.GET("/export/:name", profileExportRateLimitMiddleware(logger.New("error"), limiter), func(c *gin.Context) {
		exports++

		c.Status(http.StatusOK)
	})

	for i := 0; i < 25; i++ {
		req := httptest.NewRequest(http.MethodGet, "/export/profile", http.NoBody)
		req.RemoteAddr = "192.0.2.1:1234"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i+1))

		response := httptest.NewRecorder()

		engine.ServeHTTP(response, req)

		require.Equal(t, http.StatusOK, response.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/export/profile", http.NoBody)
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.100")

	response := httptest.NewRecorder()
	engine.ServeHTTP(response, req)

	require.Equal(t, http.StatusTooManyRequests, response.Code)
	require.Equal(t, "1", response.Header().Get("Retry-After"))
	require.Equal(t, 25, exports)

	fixedNow = fixedNow.Add(profileExportRefillInterval)
	req = httptest.NewRequest(http.MethodGet, "/export/profile", http.NoBody)
	req.RemoteAddr = "192.0.2.1:1234"
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, req)

	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, 26, exports)

	req = httptest.NewRequest(http.MethodGet, "/export/profile", http.NoBody)
	req.RemoteAddr = "192.0.2.2:1234"
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, req)

	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, 27, exports)
}

func TestProfileExportLimiterCleansUpIdlePeers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	limiter := newProfileExportLimiter(func() time.Time { return now })
	populateProfileExportPeers(limiter, now, true)

	allowed, _, peerTableFull := limiter.allow("new-peer", now)

	require.True(t, allowed)
	require.False(t, peerTableFull)
	require.NotContains(t, limiter.peers, "peer-0")
	require.Contains(t, limiter.peers, "new-peer")
	require.Len(t, limiter.peers, maxTrackedProfileExportPeers)
}

func TestProfileExportLimiterRejectsNewPeerWhenTableFull(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	limiter := newProfileExportLimiter(func() time.Time { return now })
	populateProfileExportPeers(limiter, now, false)

	allowed, retryAfter, peerTableFull := limiter.allow("new-peer", now)

	require.False(t, allowed)
	require.Equal(t, profileExportClientIdleLimit, retryAfter)
	require.True(t, peerTableFull)
	require.NotContains(t, limiter.peers, "new-peer")
	require.Len(t, limiter.peers, maxTrackedProfileExportPeers)
}

func TestProfileExportLimiterWarnsOnceWhenTableFull(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	limiter := newProfileExportLimiter(func() time.Time { return now })
	populateProfileExportPeers(limiter, now, false)

	log := mocks.NewMockLogger(gomock.NewController(t))
	log.EXPECT().Warn("profile export rate limiter peer table is full; rejecting new peer IPs").Times(1)

	engine := gin.New()
	engine.GET("/export/:name", profileExportRateLimitMiddleware(log, limiter), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	for _, remoteAddr := range []string{"192.0.2.1:1234", "192.0.2.2:1234"} {
		req := httptest.NewRequest(http.MethodGet, "/export/profile", http.NoBody)
		req.RemoteAddr = remoteAddr
		response := httptest.NewRecorder()

		engine.ServeHTTP(response, req)

		require.Equal(t, http.StatusTooManyRequests, response.Code)
		require.Equal(t, "1800", response.Header().Get("Retry-After"))
	}
}

func populateProfileExportPeers(limiter *profileExportLimiter, now time.Time, includeIdlePeer bool) {
	for i := 0; i < maxTrackedProfileExportPeers; i++ {
		lastSeen := now
		if i == 0 && includeIdlePeer {
			lastSeen = now.Add(-profileExportClientIdleLimit - time.Second)
		}

		limiter.peers[fmt.Sprintf("peer-%d", i)] = &profileExportPeer{
			limiter:  rate.NewLimiter(rate.Every(profileExportRefillInterval), profileExportBurst),
			lastSeen: lastSeen,
		}
	}
}
