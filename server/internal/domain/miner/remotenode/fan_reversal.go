package remotenode

import (
	"context"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

func (m *Miner) RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (sdk.FanReversalResult, error) {
	if err := sdk.ValidateFanReversalMinutes(minutes); err != nil {
		return sdk.FanReversalUnknown, sdk.InvalidWriteRequest(err)
	}
	ack, err := m.sendWithCommandTimeout(ctx, sdk.FanReversalFleetTimeout(minutes), &pb.MinerCommand{
		Action: &pb.MinerCommand_RunDryCoolerFanReversal{RunDryCoolerFanReversal: &pb.RunDryCoolerFanReversalAction{DurationMinutes: minutes}},
	})
	if err != nil {
		return sdk.FanReversalUnknown, err
	}
	return sdk.ParseFanReversalResult(string(ack.GetPayload())), nil
}
