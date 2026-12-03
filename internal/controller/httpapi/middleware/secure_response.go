package middleware

import (
	"github.com/gin-gonic/gin"

	"github.com/device-management-toolkit/console/pkg/logger"
)

// SetNoStore stops browsers and intermediaries from caching responses that carry secrets.
func SetNoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
}

// WarnIfHTTPServerTLSDisabled warns that secret-bearing responses need a TLS-protected path.
func WarnIfHTTPServerTLSDisabled(l logger.Interface, tlsEnabled bool) {
	if tlsEnabled {
		return
	}

	l.Warn("HTTP TLS is disabled; protect secret-bearing profile export responses with TLS directly or through a trusted proxy")
}
