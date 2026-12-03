package middleware

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/device-management-toolkit/console/pkg/logger"
)

const (
	profileExportBurst           = 25
	profileExportRefillInterval  = time.Second
	profileExportClientIdleLimit = 30 * time.Minute
	maxTrackedProfileExportPeers = 10_000
)

type profileExportPeer struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

type profileExportLimiter struct {
	mu                sync.Mutex
	peers             map[string]*profileExportPeer
	peerTableFullWarn sync.Once
	now               func() time.Time
}

func newProfileExportLimiter(now func() time.Time) *profileExportLimiter {
	return &profileExportLimiter{
		peers: make(map[string]*profileExportPeer),
		now:   now,
	}
}

// LimitProfileExportRequests limits export requests by the direct network peer.
// Forwarded IP headers are intentionally ignored because proxies are not configured as trusted.
func LimitProfileExportRequests(l logger.Interface) gin.HandlerFunc {
	return profileExportRateLimitMiddleware(l, newProfileExportLimiter(time.Now))
}

func profileExportRateLimitMiddleware(l logger.Interface, limiter *profileExportLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		peer := remotePeerAddress(c.Request.RemoteAddr)
		now := limiter.now()

		allowed, retryAfter, peerTableFull := limiter.allow(peer, now)
		if !allowed {
			if peerTableFull {
				limiter.peerTableFullWarn.Do(func() {
					l.Warn("profile export rate limiter peer table is full; rejecting new peer IPs")
				})
			}

			c.Header("Retry-After", strconv.Itoa(int(math.Ceil(retryAfter.Seconds()))))
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error":   "profile export request limit exceeded",
				"message": "profile export request limit exceeded",
			})

			return
		}

		c.Next()
	}
}

func (l *profileExportLimiter) allow(peer string, now time.Time) (bool, time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	client := l.peers[peer]
	if client == nil {
		if len(l.peers) >= maxTrackedProfileExportPeers {
			for address, tracked := range l.peers {
				if now.Sub(tracked.lastSeen) > profileExportClientIdleLimit {
					delete(l.peers, address)
				}
			}
		}

		if len(l.peers) >= maxTrackedProfileExportPeers {
			return false, profileExportClientIdleLimit, true
		}

		client = &profileExportPeer{
			limiter: rate.NewLimiter(rate.Every(profileExportRefillInterval), profileExportBurst),
		}
		l.peers[peer] = client
	}

	client.lastSeen = now

	reservation := client.limiter.ReserveN(now, 1)

	delay := reservation.DelayFrom(now)
	if delay > 0 {
		reservation.CancelAt(now)

		return false, delay, false
	}

	return true, 0, false
}

func remotePeerAddress(remoteAddr string) string {
	peer, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}

	return peer
}
