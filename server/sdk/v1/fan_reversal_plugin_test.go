package sdk

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/block/proto-fleet/server/sdk/v1/pb/generated"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type modelCapabilityPeer struct {
	pb.DriverClient
	err error
}

func (p modelCapabilityPeer) GetCapabilitiesForModel(context.Context, *pb.GetCapabilitiesForModelRequest, ...grpc.CallOption) (*pb.GetCapabilitiesForModelResponse, error) {
	return &pb.GetCapabilitiesForModelResponse{}, p.err
}

func TestModelCapabilityProbeDistinguishesUnsupportedFromUnavailable(t *testing.T) {
	for _, err := range []error{nil, status.Error(codes.Unimplemented, "old driver")} {
		client := DriverGRPCClient{client: modelCapabilityPeer{err: err}}
		require.Equal(t, Capabilities{}, client.GetCapabilitiesForModel(t.Context(), "Proto", "CT1"))
	}
	client := DriverGRPCClient{client: modelCapabilityPeer{err: status.Error(codes.Unavailable, "starting")}}
	require.Nil(t, client.GetCapabilitiesForModel(t.Context(), "Proto", "CT1"))
}

type fanReversalRPCDevice struct {
	Device
	writes atomic.Int32
	run    func(context.Context) (FanReversalResult, error)
}

func (d *fanReversalRPCDevice) RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (FanReversalResult, error) {
	d.writes.Add(1)
	if d.run != nil {
		return d.run(ctx)
	}
	switch minutes {
	case 3:
		return FanReversalStopped, nil
	case 4:
		return FanReversalUnknown, WriteRefused(status.Error(codes.FailedPrecondition, "a reversal is in progress"), WriteStageDispatch, WriteReasonRejected)
	case 5:
		return FanReversalUnknown, grpcStatusError("driver response", codes.Unavailable, "plugin response lost")
	default:
		return FanReversalUnknown, nil
	}
}

func TestFanReversalHandoffWaitsUntilPayloadIsSent(t *testing.T) {
	readyToSend := make(chan struct{})
	allowSend := make(chan struct{})
	finish := make(chan struct{})
	device := &fanReversalRPCDevice{run: func(ctx context.Context) (FanReversalResult, error) {
		select {
		case <-finish:
			return FanReversalFinished, nil
		case <-ctx.Done():
			return FanReversalUnknown, ctx.Err()
		}
	}}
	client := outcomeRPCDevice(t, device, FanReversalHandoffDialOption(), grpc.WithUnaryInterceptor(
		func(ctx context.Context, method string, req, reply any, conn *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			close(readyToSend)
			select {
			case <-allowSend:
				return invoke(ctx, method, req, reply, conn, opts...)
			case <-ctx.Done():
				return status.FromContextError(ctx.Err()).Err()
			}
		},
	))
	handedOff := make(chan struct{})
	pending, cancelPending := context.WithCancel(t.Context())
	defer cancelPending()
	runCtx, stop := FanReversalRunContext(WithFanReversalHandoff(pending, func() { close(handedOff) }), FanReversalPluginTimeout(3))
	defer stop()
	type reply struct {
		result FanReversalResult
		err    error
	}
	done := make(chan reply, 1)
	go func() {
		result, err := client.RunDryCoolerFanReversal(runCtx, 3)
		done <- reply{result, err}
	}()
	select {
	case <-readyToSend:
	case <-time.After(5 * time.Second):
		t.Fatal("client did not reach the unary interceptor")
	}
	require.Zero(t, device.writes.Load())
	select {
	case <-handedOff:
		t.Fatal("client confirmed handoff before sending the request")
	default:
	}
	close(allowSend)
	select {
	case <-handedOff:
	case <-time.After(5 * time.Second):
		t.Fatal("client did not confirm handoff while the procedure was running")
	}
	cancelPending()
	close(finish)
	select {
	case reply := <-done:
		require.NoError(t, reply.err)
		require.Equal(t, FanReversalFinished, reply.result)
	case <-time.After(5 * time.Second):
		t.Fatal("client did not receive the procedure result")
	}
	require.EqualValues(t, 1, device.writes.Load())
}

func TestFanReversalHandoffCancelsPendingCall(t *testing.T) {
	pending, cancelPending := context.WithCancel(t.Context())
	t.Cleanup(cancelPending)
	ctx := WithFanReversalHandoff(pending, func() { t.Error("pending call was never handed off") })
	runCtx, stop := FanReversalRunContext(ctx, FanReversalPluginTimeout(3))
	defer stop()
	cancelPending()
	select {
	case <-runCtx.Done():
		require.ErrorIs(t, runCtx.Err(), context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("pending context did not cancel the call")
	}
}

func TestFanReversalRPCValidatesTargetAndDurationBeforeDispatch(t *testing.T) {
	device := &fanReversalRPCDevice{}
	client := outcomeRPCDevice(t, device)
	_, err := client.client.RunDryCoolerFanReversal(t.Context(), &pb.RunDryCoolerFanReversalRequest{Ref: client.deviceRef(), DurationMinutes: 11})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Equal(t, WriteNotDispatched, WriteEvidence(err).GetReason())
	_, err = client.client.RunDryCoolerFanReversal(t.Context(), &pb.RunDryCoolerFanReversalRequest{
		Ref: &pb.DeviceRef{DeviceId: client.deviceID, BackendGeneration: []byte("stale")}, DurationMinutes: 3,
	})
	require.True(t, IsBackendGenerationRejected(err))
	require.Zero(t, device.writes.Load())

	result, err := client.RunDryCoolerFanReversal(t.Context(), 3)
	require.NoError(t, err)
	require.Equal(t, FanReversalStopped, result)
	require.EqualValues(t, 1, device.writes.Load())
}

func TestFanReversalRPCPreservesOutcomeAndRefusalEvidence(t *testing.T) {
	device := &fanReversalRPCDevice{}
	client := outcomeRPCDevice(t, device)
	result, err := client.RunDryCoolerFanReversal(t.Context(), 4)
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	require.Equal(t, WriteNotDispatched, WriteEvidence(err).GetReason())
	require.Equal(t, FanReversalUnknown, result)

	result, err = client.RunDryCoolerFanReversal(t.Context(), 5)
	require.Equal(t, codes.Unavailable, status.Code(err))
	require.Nil(t, WriteEvidence(err))
	require.Equal(t, FanReversalUnknown, result)

	result, err = client.RunDryCoolerFanReversal(t.Context(), 6)
	require.NoError(t, err)
	require.Equal(t, FanReversalUnknown, result)
	require.EqualValues(t, 3, device.writes.Load())
}
