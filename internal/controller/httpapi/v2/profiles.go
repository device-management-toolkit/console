package v2

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/device-management-toolkit/console/internal/controller/httpapi/middleware"
	v1 "github.com/device-management-toolkit/console/internal/controller/httpapi/v1"
	dtov2 "github.com/device-management-toolkit/console/internal/entity/dto/v2"
	"github.com/device-management-toolkit/console/internal/usecase/profiles"
	"github.com/device-management-toolkit/console/pkg/logger"
)

type profileRoutes struct {
	t profiles.Feature
	l logger.Interface
}

func NewProfileRoutes(handler *gin.RouterGroup, t profiles.Feature, l logger.Interface) {
	r := &profileRoutes{t, l}

	h := handler.Group("/profiles/export")
	{
		h.GET(":name", middleware.LimitProfileExportRequests(l), r.export)
		h.POST("keys/:keyId", r.claimKey)
	}
}

func (r *profileRoutes) export(c *gin.Context) {
	name := c.Param("name")
	domainName := c.Query("domainName")
	tenantID := middleware.TenantID(c)

	content, keyID, expiresAt, err := r.t.ExportWithKeyID(c.Request.Context(), name, domainName, tenantID)
	if err != nil {
		r.l.Error(err, "http - v2 - export")
		v1.ErrorResponse(c, err)

		return
	}

	middleware.SetNoStore(c)
	c.JSON(http.StatusOK, dtov2.ProfileExportV2Response{
		Filename:     name + ".yaml",
		Content:      content,
		KeyID:        keyID,
		KeyExpiresAt: expiresAt,
	})
}

func (r *profileRoutes) claimKey(c *gin.Context) {
	tenantID := middleware.TenantID(c)

	key, err := r.t.ClaimExportKey(c.Request.Context(), c.Param("keyId"), tenantID)
	if err != nil {
		r.l.Error(err, "http - v2 - claimKey")
		v1.ErrorResponse(c, err)

		return
	}

	middleware.SetNoStore(c)
	c.JSON(http.StatusOK, dtov2.ProfileExportKeyResponse{Key: key})
}
