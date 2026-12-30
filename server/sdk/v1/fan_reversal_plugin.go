package sdk

import (
	"context"

	pb "github.com/block/proto-fleet/server/sdk/v1/pb/generated"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
)

func (s *DriverGRPCServer) RunDryCoolerFanReversal(ctx context.Context, req *pb.RunDryCoolerFanReversalRequest) (*pb.RunDryCoolerFanReversalResponse, error) {
	dev, err := s.selectDevice(req.GetRef())
	if err != nil {
		return nil, err
	}
	minutes := req.GetDurationMinutes()
	if err := ValidateFanReversalMinutes(minutes); err != nil {
		return nil, sdkErrorToGRPCStatus(InvalidWriteRequest(status.Error(codes.InvalidArgument, err.Error())))
	}
	controller, ok := dev.(DeviceFanReverser)
	if !ok {
		return nil, sdkErrorToGRPCStatus(UnsupportedWrite(CapabilityFanReversal))
	}
	result, err := controller.RunDryCoolerFanReversal(ctx, minutes)
	if err != nil {
		return nil, sdkErrorToGRPCStatus(err)
	}
	return &pb.RunDryCoolerFanReversalResponse{Result: string(result)}, nil
}

func (d *DeviceGRPCClient) RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (FanReversalResult, error) {
	if err := ValidateFanReversalMinutes(minutes); err != nil {
		return FanReversalUnknown, InvalidWriteRequest(err)
	}
	result, err := d.client.RunDryCoolerFanReversal(ctx, &pb.RunDryCoolerFanReversalRequest{Ref: d.deviceRef(), DurationMinutes: minutes})
	return ParseFanReversalResult(result.GetResult()), err
}

// FanReversalHandoffDialOption reports a fan reversal request after gRPC hands
// its payload to the transport. The unary call keeps its normal interceptors.
func FanReversalHandoffDialOption() grpc.DialOption {
	return grpc.WithStatsHandler(fanReversalHandoffStats{})
}

type fanReversalHandoffStats struct{}

func (fanReversalHandoffStats) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}

func (fanReversalHandoffStats) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}

func (fanReversalHandoffStats) HandleConn(context.Context, stats.ConnStats) {}

func (fanReversalHandoffStats) HandleRPC(ctx context.Context, event stats.RPCStats) {
	if sent, ok := event.(*stats.OutPayload); ok && sent.IsClient() {
		if _, ok := sent.Payload.(*pb.RunDryCoolerFanReversalRequest); ok {
			ConfirmFanReversalHandoff(ctx)
		}
	}
}
