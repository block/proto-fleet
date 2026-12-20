package miner

import (
	"context"

	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

func (m *RemoteFleetNodeMiner) RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (sdk.FanReversalResult, error) {
	if controller, ok := m.delegate.(sdk.DeviceFanReverser); ok {
		return controller.RunDryCoolerFanReversal(ctx, minutes)
	}
	return sdk.FanReversalUnknown, devicewrite.NotDispatched(m.unsupported("dry-cooler fan reversal"))
}
