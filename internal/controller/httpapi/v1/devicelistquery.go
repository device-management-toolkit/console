package v1

import (
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/device-management-toolkit/console/internal/entity"
)

// exactDeviceLookup returns the column and value of an exact host or friendly
// name lookup, or an empty column when the request is a list.
func exactDeviceLookup(c *gin.Context) (column, value string) {
	if hostname := c.Query("hostname"); hostname != "" {
		return "HostName", hostname
	}

	if friendlyName := c.Query("friendlyName"); friendlyName != "" {
		return "FriendlyName", friendlyName
	}

	return "", ""
}

// deviceState reads the Managed (activated=true) or Discovered (discovered=true) tab.
// "activated" means managed: any device not left in Discovered, including
// legacy devices with no discovery information.
func deviceState(c *gin.Context) entity.DeviceState {
	switch {
	case c.Query("activated") == queryTrue:
		return entity.DeviceStateActivated
	case c.Query("discovered") == queryTrue:
		return entity.DeviceStateDiscovered
	default:
		return entity.DeviceStateAll
	}
}

// splitTags splits the comma-separated tags parameter, dropping empty entries.
func splitTags(value string) []string {
	var tags []string

	for _, tag := range strings.Split(value, ",") {
		if tag != "" {
			tags = append(tags, tag)
		}
	}

	return tags
}
