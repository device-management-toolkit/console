package v1

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/device-management-toolkit/console/internal/controller/httpapi/middleware"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/internal/usecase/devices"
)

func (dr *deviceRoutes) getDeviceList(c *gin.Context, page OData) {
	query, err := parseDeviceListQuery(c.Request.URL.Query())
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: err.Error(), Message: err.Error()})

		return
	}

	if value, exists := c.GetQuery("$top"); exists && value == "" {
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: "empty $top"})

		return
	}

	query.Top, query.Skip, query.Count = page.Top, page.Skip, page.Count

	items, count, err := dr.t.ListDevices(c.Request.Context(), middleware.TenantID(c), query)
	if errors.Is(err, devices.ErrDeviceListUnsupported) {
		c.AbortWithStatusJSON(http.StatusNotImplemented, response{Error: err.Error(), Message: err.Error()})

		return
	}

	if err != nil {
		dr.l.Error(err, "http - devices - v1 - list")
		ErrorResponse(c, err)

		return
	}

	if page.Count {
		c.JSON(http.StatusOK, dto.DeviceCountResponse{Count: count, Data: items})

		return
	}

	c.JSON(http.StatusOK, items)
}
