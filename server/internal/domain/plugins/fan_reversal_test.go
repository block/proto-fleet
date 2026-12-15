package plugins

import (
	"context"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/internal/admissionctx"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

type fanReversalTestDevice struct {
	*mockSDKDevice
	run func(context.Context, uint32) (sdk.FanReversalResult, error)
}

func (d *fanReversalTestDevice) RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (sdk.FanReversalResult, error) {
	return d.run(ctx, minutes)
}

func TestPluginMinerFanReversalCancellationBeforeAndAfterAdmission(t *testing.T) {
	_, base := createTestPluginMiner()
	device := &fanReversalTestDevice{mockSDKDevice: base}
	miner := createTestPluginMinerWithDevice(device)
	miner.caps = sdk.Capabilities{sdk.CapabilityFanReversal: true}

	queued, cancelQueued := context.WithCancel(t.Context())
	defer cancelQueued()
	miner.writeGate = func(ctx context.Context, kind commandtype.Type, call func(context.Context) error) error {
		require.Equal(t, commandtype.RunDryCoolerFanReversal, kind)
		cancelQueued()
		return call(ctx)
	}
	result, err := miner.RunDryCoolerFanReversal(queued, 7)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, devicewrite.IsNotDispatched(err))
	require.Equal(t, sdk.FanReversalUnknown, result)

	admitted, cancelAdmitted := context.WithCancel(t.Context())
	defer cancelAdmitted()
	process, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	admitted = admissionctx.WithProcessLifetime(admitted, process)
	handedOff := false
	admitted = sdk.WithFanReversalHandoff(admitted, func() { handedOff = true })
	miner.writeGate = func(ctx context.Context, _ commandtype.Type, call func(context.Context) error) error {
		return call(ctx)
	}
	device.run = func(ctx context.Context, minutes uint32) (sdk.FanReversalResult, error) {
		require.True(t, handedOff)
		cancelAdmitted()
		require.NoError(t, ctx.Err())
		require.EqualValues(t, 7, minutes)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.WithinDuration(t, time.Now().Add(sdk.FanReversalPluginTimeout(minutes)), deadline, time.Second)
		shutdown()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("the plugin wait continued after server shutdown")
		}
		return sdk.FanReversalStopped, nil
	}
	result, err = miner.RunDryCoolerFanReversal(admitted, 7)
	require.NoError(t, err)
	require.Equal(t, sdk.FanReversalStopped, result)
}
