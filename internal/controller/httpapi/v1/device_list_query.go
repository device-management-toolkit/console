package v1

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/device-management-toolkit/console/internal/entity"
)

func parseDeviceListQuery(values url.Values) (entity.DeviceListQuery, error) {
	query := entity.DeviceListQuery{
		Hostname: values.Get("hostname"), FriendlyName: values.Get("friendlyName"),
		Tags: values.Get("tags"), TagMethod: values.Get("method"),
		Managed: values.Get("activated") == deviceQueryTrue, Discovered: values.Get("discovered") == deviceQueryTrue,
	}
	for _, option := range []string{"$filter", "$orderby"} {
		if len(values[option]) > 1 {
			return query, deviceQueryError(fmt.Sprintf("%s may only appear once", option))
		}
	}

	if values.Has("$filter") {
		filter, err := parseDeviceFilter(values.Get("$filter"))
		if err != nil {
			return query, fmt.Errorf("invalid $filter: %w", err)
		}

		query.Filter = filter
	}

	if values.Has("$orderby") {
		order, err := parseDeviceOrder(values.Get("$orderby"))
		if err != nil {
			return query, err
		}

		query.Order = order
	}

	return query, nil
}

const deviceQueryTrue = "true"

func parseDeviceOrder(value string) ([]entity.DeviceSort, error) {
	const maxOrderBytes, maxOrderFields = 1024, 12
	if len(value) > maxOrderBytes || len(strings.Split(value, ",")) > maxOrderFields {
		return nil, deviceQueryError("$orderby exceeds supported size")
	}

	seen := make(map[string]bool)

	var result []entity.DeviceSort

	for _, term := range strings.Split(value, ",") {
		order, err := parseDeviceOrderTerm(term)
		if err != nil {
			return nil, err
		}

		if seen[order.Field] {
			return nil, deviceQueryError(fmt.Sprintf("duplicate $orderby field %q", order.Field))
		}

		seen[order.Field] = true
		result = append(result, order)
	}

	return result, nil
}

func parseDeviceOrderTerm(term string) (entity.DeviceSort, error) {
	const fieldAndDirection = 2

	parts := strings.Fields(term)

	var order entity.DeviceSort
	if len(parts) < 1 || len(parts) > fieldAndDirection || entity.DeviceSortColumn(parts[0]) == "" {
		return order, deviceQueryError("invalid $orderby field")
	}

	order.Field = parts[0]
	if len(parts) == fieldAndDirection {
		switch parts[1] {
		case "asc":
		case "desc":
			order.Descending = true
		default:
			return order, deviceQueryError(fmt.Sprintf("invalid $orderby direction %q", parts[1]))
		}
	}

	return order, nil
}
