package miner_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/miner"
	"github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	sdkMocks "github.com/block/proto-fleet/server/sdk/v1/mocks"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type waitingFanReversalDevice struct {
	*sdkMocks.MockDevice
	started chan struct{}
	release chan struct{}
}

func (d *waitingFanReversalDevice) RunDryCoolerFanReversal(ctx context.Context, _ uint32) (sdk.FanReversalResult, error) {
	close(d.started)
	select {
	case <-d.release:
		return sdk.FanReversalUnknown, nil
	case <-ctx.Done():
		return sdk.FanReversalUnknown, fmt.Errorf("waiting for fan reversal: %w", ctx.Err())
	}
}

func TestFanReversalDoesNotBlockAnotherDeviceWrite(t *testing.T) {
	conn, crypto, files := setupTestDB(t)
	id := models.DeviceIdentifier("fan-reversal-lock-test")
	deviceID := createTestDevice(t, conn, string(id))
	createTestMinerCredentials(t, conn, crypto, deviceID)
	ctrl := gomock.NewController(t)
	device := &waitingFanReversalDevice{MockDevice: sdkMocks.NewMockDevice(ctrl), started: make(chan struct{}), release: make(chan struct{})}
	driver := sdkMocks.NewMockDriver(ctrl)
	driver.EXPECT().NewDevice(gomock.Any(), string(id), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: device}, nil)
	device.EXPECT().StartMining(gomock.Any()).Return(nil)
	manager := &fakePluginManager{driver: driver, driverName: "antminer", caps: sdk.Capabilities{sdk.CapabilityFanReversal: true}}
	service := miner.NewMinerService(conn, sqlstores.NewSQLUserStore(conn), crypto, files, manager)
	handle, err := service.GetMinerForCommand(t.Context(), deviceID)
	require.NoError(t, err)
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	reverser, ok := handle.(sdk.DeviceFanReverser)
	require.True(t, ok)
	go func() {
		_, err := reverser.RunDryCoolerFanReversal(ctx, 10)
		done <- err
	}()
	select {
	case <-device.started:
	case err := <-done:
		t.Fatalf("reversal ended before dispatch: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	other, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	require.NoError(t, handle.StartMining(other))
	close(device.release)
	require.NoError(t, <-done)
	var unresolved int
	require.NoError(t, conn.QueryRowContext(ctx, "SELECT count(*) FROM device_write_attempt WHERE device_id = $1 AND status IN ('running','unknown')", deviceID).Scan(&unresolved))
	require.Zero(t, unresolved)
}
