package containers

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

var authorizeFanReversal = authorizeAt([]string{authz.PermMinerSetCoolingMode})

func (h *Handler) RunDryCoolerFanReversal(ctx context.Context, req *connect.Request[pb.RunDryCoolerFanReversalRequest]) (*connect.Response[pb.RunDryCoolerFanReversalResponse], error) {
	if h.commands == nil {
		return nil, fleeterror.NewUnimplementedError("equipment commands unavailable")
	}
	return fanReversalResponse(h.commands.RunDryCoolerFanReversal(ctx, req.Msg.DeviceIdentifier, req.Msg.DurationMinutes, authorizeFanReversal))
}

func fanReversalResponse(result sdk.FanReversalResult, err error) (*connect.Response[pb.RunDryCoolerFanReversalResponse], error) {
	state := pb.FanReversalResult_FAN_REVERSAL_RESULT_UNKNOWN
	switch {
	case errors.Is(err, command.ErrFanReversalRecoveryRequired):
		state = pb.FanReversalResult_FAN_REVERSAL_RESULT_RECOVERY_REQUIRED
	case err != nil:
		return nil, err
	case result == sdk.FanReversalFinished:
		state = pb.FanReversalResult_FAN_REVERSAL_RESULT_FINISHED
	case result == sdk.FanReversalStopped:
		state = pb.FanReversalResult_FAN_REVERSAL_RESULT_STOPPED
	}
	return connect.NewResponse(&pb.RunDryCoolerFanReversalResponse{Result: state}), nil
}
