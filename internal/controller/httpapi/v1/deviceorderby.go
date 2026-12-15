package v1

import (
	"errors"
	"fmt"
	"strings"

	"github.com/device-management-toolkit/console/internal/entity"
)

// orderByFieldAndDirection is the most terms a $orderby value may hold: a field and a direction.
const orderByFieldAndDirection = 2

// ErrInvalidOrderBy is returned when $orderby names an unknown field or direction.
var ErrInvalidOrderBy = errors.New("parameter must be one of hostname, guid or connectionStatus, optionally followed by asc or desc")

// deviceOrderByFields maps the device JSON field names accepted in $orderby
// (matched case-insensitively) to the sortable storage fields.
var deviceOrderByFields = map[string]entity.DeviceSortField{
	"guid":             entity.DeviceSortGUID,
	"hostname":         entity.DeviceSortHostname,
	"connectionstatus": entity.DeviceSortConnectionStatus,
}

// parseDeviceOrderBy parses an OData $orderby value for the device list: one
// field, optionally followed by asc or desc ("hostname desc"). An empty value
// returns the default order, guid ascending.
func parseDeviceOrderBy(value string) (entity.DeviceOrderBy, error) {
	parts := strings.Fields(value)
	if len(parts) == 0 {
		return entity.DeviceOrderBy{}, nil
	}

	if len(parts) > orderByFieldAndDirection {
		return entity.DeviceOrderBy{}, fmt.Errorf("invalid $orderby parameter: %w", ErrInvalidOrderBy)
	}

	field, ok := deviceOrderByFields[strings.ToLower(parts[0])]
	if !ok {
		return entity.DeviceOrderBy{}, fmt.Errorf("invalid $orderby parameter: %w", ErrInvalidOrderBy)
	}

	orderBy := entity.DeviceOrderBy{Field: field}

	if len(parts) == orderByFieldAndDirection {
		switch strings.ToLower(parts[1]) {
		case "asc":
		case "desc":
			orderBy.Descending = true
		default:
			return entity.DeviceOrderBy{}, fmt.Errorf("invalid $orderby parameter: %w", ErrInvalidOrderBy)
		}
	}

	return orderBy, nil
}
