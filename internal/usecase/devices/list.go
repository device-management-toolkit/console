package devices

import (
	"context"
	"errors"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
)

var ErrDeviceListUnsupported = errors.New("$filter and $orderby are not supported by this database provider")

func (uc *UseCase) ListDevices(ctx context.Context, tenant string, query entity.DeviceListQuery) ([]dto.Device, int, error) {
	repository, supported := uc.repo.(interface {
		ListDevices(context.Context, string, entity.DeviceListQuery) ([]entity.Device, int, error)
	})
	if !supported {
		return nil, 0, ErrDeviceListUnsupported
	}

	data, count, err := repository.ListDevices(ctx, tenant, query)
	if err != nil {
		return nil, 0, ErrDatabase.Wrap("ListDevices", "repository.ListDevices", err)
	}

	items, err := uc.entitiesToDTOs(data)

	return items, count, err
}
