package middleware_test

import (
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/console/internal/controller/httpapi/middleware"
	"github.com/device-management-toolkit/console/internal/mocks"
)

func TestWarnIfHTTPServerTLSDisabled(t *testing.T) {
	t.Parallel()

	const warning = "HTTP TLS is disabled; protect secret-bearing profile export responses with TLS directly or through a trusted proxy"

	t.Run("warns when TLS is disabled", func(t *testing.T) {
		t.Parallel()

		log := mocks.NewMockLogger(gomock.NewController(t))
		log.EXPECT().Warn(warning)

		middleware.WarnIfHTTPServerTLSDisabled(log, false)
	})

	t.Run("does not warn when TLS is enabled", func(t *testing.T) {
		t.Parallel()

		log := mocks.NewMockLogger(gomock.NewController(t))

		middleware.WarnIfHTTPServerTLSDisabled(log, true)
	})
}
