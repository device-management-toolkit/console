package devices_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/usecase/devices"
)

func TestListDevicesUnsupported(t *testing.T) {
	t.Parallel()
	controller := gomock.NewController(t)
	repository := mocks.NewMockDeviceManagementRepository(controller)
	wsman := mocks.NewMockWSMAN(controller)
	started := make(chan struct{})

	wsman.EXPECT().Worker().Do(func() { close(started) })
	usecase := devices.New(repository, wsman, nil, nil, nil)

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}

	_, _, err := usecase.ListDevices(context.Background(), "tenant", entity.DeviceListQuery{})
	require.ErrorIs(t, err, devices.ErrDeviceListUnsupported)
}
