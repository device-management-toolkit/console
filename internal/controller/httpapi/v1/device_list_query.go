package v1

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/device-management-toolkit/console/internal/entity"
)

type deviceQueryError string

func (e deviceQueryError) Error() string { return string(e) }

func parseDeviceListQuery(values url.Values) (entity.DeviceListQuery, error) {
	q := entity.DeviceListQuery{
		Hostname: values.Get("hostname"), FriendlyName: values.Get("friendlyName"),
		Tags: values.Get("tags"), TagMethod: values.Get("method"),
		Managed: values.Get("activated") == "true", Discovered: values.Get("discovered") == "true",
	}

	if filters := values["$filter"]; len(filters) > 0 {
		if len(filters) > 1 {
			return q, deviceQueryError("$filter may only appear once")
		}

		filter, err := parseDeviceFilter(filters[0])
		if err != nil {
			return q, fmt.Errorf("invalid $filter: %w", err)
		}

		q.Filter = filter
	}

	if values.Has("$orderby") {
		order, err := parseDeviceOrder(values.Get("$orderby"))
		if err != nil {
			return q, fmt.Errorf("invalid $orderby: %w", err)
		}

		q.Order = order
	}

	return q, nil
}

func parseDeviceOrder(value string) ([]entity.DeviceSort, error) {
	const fieldAndDirection = 2

	var order []entity.DeviceSort

	for term := range strings.SplitSeq(value, ",") {
		parts := strings.Fields(term)
		if len(parts) < 1 || len(parts) > fieldAndDirection {
			return nil, deviceQueryError("expected a field and optional direction")
		}

		if entity.DeviceListColumn(parts[0]) == "" {
			return nil, deviceQueryError(fmt.Sprintf("unknown sort field %q", parts[0]))
		}

		sort := entity.DeviceSort{Field: parts[0]}
		if len(parts) == fieldAndDirection {
			switch parts[1] {
			case "asc":
			case "desc":
				sort.Descending = true
			default:
				return nil, deviceQueryError(fmt.Sprintf("invalid sort direction %q", parts[1]))
			}
		}

		order = append(order, sort)
	}

	return order, nil
}

func expandedDeviceQuery(q entity.DeviceListQuery, odata OData) bool {
	if q.Filter != nil || len(q.Order) > 0 {
		return true
	}

	if odata.Top == 0 {
		return false
	}

	legacy := 0

	for _, active := range []bool{q.Hostname != "", q.FriendlyName != "", q.Tags != "", q.Managed, q.Discovered} {
		if active {
			legacy++
		}
	}

	return legacy > 1 || (odata.Count && legacy > 0)
}
