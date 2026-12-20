package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/fleetnode/bootstrap"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/block/proto-fleet/server/sdk/v1/mocks"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fanReversalTestDevice struct {
	sdk.Device
	minutes []uint32
	err     error
	onRun   func(context.Context)
}

func (d *fanReversalTestDevice) RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (sdk.FanReversalResult, error) {
	d.minutes = append(d.minutes, minutes)
	if d.onRun != nil {
		d.onRun(ctx)
	}
	return sdk.FanReversalStopped, d.err
}

func TestFanReversalNodeCommandPreservesResultAndRefusal(t *testing.T) {
	cmd := &pb.MinerCommand{Action: &pb.MinerCommand_RunDryCoolerFanReversal{RunDryCoolerFanReversal: &pb.RunDryCoolerFanReversalAction{DurationMinutes: 10}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dev := &fanReversalTestDevice{onRun: func(runCtx context.Context) {
		cancel()
		require.NoError(t, runCtx.Err())
		deadline, ok := runCtx.Deadline()
		require.True(t, ok)
		minutes := cmd.GetRunDryCoolerFanReversal().GetDurationMinutes()
		require.Greater(t, time.Until(deadline), sdk.FanReversalControllerTimeout(minutes))
		require.Greater(t, sdk.FanReversalFleetTimeout(minutes), minerCommandTimeout+sdk.FanReversalPluginTimeout(minutes))
	}}
	payload, err := runMinerAction(ctx, nil, "fan-reversal", "", nil, dev, cmd)
	require.NoError(t, err)
	require.Equal(t, []byte("stopped"), payload)
	require.Equal(t, []uint32{10}, dev.minutes)
	dev.err = sdk.WriteRefused(status.Error(codes.FailedPrecondition, "a reversal is already in progress"), sdk.WriteStageDispatch, sdk.WriteReasonRejected)
	_, err = runMinerAction(t.Context(), nil, "second-reversal", "", nil, dev, cmd)
	code, message := classifyMinerActionError("execute", cmd, err)
	require.Equal(t, pb.AckCode_ACK_CODE_FAILED_PRECONDITION, code)
	require.Contains(t, message, "already in progress")
}

type fanReversalModelDriver struct {
	sdk.Driver
	caps sdk.Capabilities
}

func (d *fanReversalModelDriver) GetCapabilitiesForModel(context.Context, string, string) sdk.Capabilities {
	return d.caps
}

func TestFanReversalNodeRejectsOldPluginBeforeDeviceAccess(t *testing.T) {
	driver := &fanReversalModelDriver{Driver: mocks.NewMockDriver(gomock.NewController(t)), caps: sdk.Capabilities{}}
	run := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
	acker := &captureAcker{}
	cmd := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_RunDryCoolerFanReversal{RunDryCoolerFanReversal: &pb.RunDryCoolerFanReversalAction{DurationMinutes: 3}}})
	run.handleMinerCommand(t.Context(), nil, acker, "fan-reversal", cmd, nil, slog.Default())
	ack := acker.only(t)
	require.Equal(t, pb.AckCode_ACK_CODE_AGENT_INCAPABLE, ack.GetCode())
	require.Equal(t, sdk.WriteNotDispatched, ack.GetWriteOutcome().GetOutcome())
	require.Contains(t, ack.GetErrorMessage(), "update the Proto plugin")

	driver.caps = nil
	acker = &captureAcker{}
	run.handleMinerCommand(t.Context(), nil, acker, "fan-reversal", cmd, nil, slog.Default())
	ack = acker.only(t)
	require.Equal(t, pb.AckCode_ACK_CODE_FAILED_PRECONDITION, ack.GetCode())
	require.Equal(t, sdk.WriteNotDispatched, ack.GetWriteOutcome().GetOutcome())
	require.Contains(t, ack.GetErrorMessage(), "could not check")
	require.Nil(t, run.probeCT1Capabilities(t.Context(), time.Second))
	driver.caps = sdk.Capabilities{sdk.CapabilityFanReversal: true}
	sender := &capturingAcker{}
	run.retryCT1Capabilities(t.Context(), sender, slog.Default())
	require.Len(t, sender.sent, 1)
	require.True(t, sender.sent[0].GetPing().GetSupportsCt1FanReversal())

	run.driverGetter = fakeDriverGetter{d: driver.Driver}
	acker = &captureAcker{}
	run.handleMinerCommand(t.Context(), nil, acker, "fan-reversal", cmd, nil, slog.Default())
	require.Equal(t, pb.AckCode_ACK_CODE_AGENT_INCAPABLE, acker.only(t).GetCode())
	require.NotNil(t, run.probeCT1Capabilities(t.Context(), time.Second))

	run.driverGetter = fakeDriverGetter{err: errors.New("no plugin installed")}
	require.NotNil(t, run.probeCT1Capabilities(t.Context(), time.Second))
}

type fanReplyChannel chan *pb.ControlStreamRequest

func (c fanReplyChannel) Send(msg *pb.ControlStreamRequest) error {
	c <- msg
	return nil
}

func TestFanReversalRestoresOnlyRequestedRepliesOnReconnect(t *testing.T) {
	var replies fanReversalReplies
	message := func(id string) *pb.ControlStreamRequest {
		return &pb.ControlStreamRequest{Kind: &pb.ControlStreamRequest_Ack{Ack: &pb.ControlAck{CommandId: id, Succeeded: true, Payload: []byte("finished")}}}
	}
	first := &lockedAcker{inner: &capturingAcker{}}
	replies.connect(first, nil)
	require.NoError(t, replies.Send(message("already received")))
	require.NoError(t, replies.Send(message("lost in transit")))
	first.Close()
	replies.disconnect(first)
	require.ErrorIs(t, replies.Send(message("finished offline")), errControlSenderClosed)

	sent := make(fanReplyChannel, 5)
	second := &lockedAcker{inner: sent}
	replies.connect(second, []string{"lost in transit", "finished offline", "still running"})
	require.NoError(t, replies.Send(message("still running")))
	var ids []string
	for range 3 {
		select {
		case reply := <-sent:
			ids = append(ids, reply.GetAck().GetCommandId())
		case <-time.After(time.Second):
			t.Fatal("missing terminal reply")
		}
	}
	require.ElementsMatch(t, []string{"lost in transit", "finished offline", "still running"}, ids)
}

func TestControlSession_FanReversalReplySurvivesReconnect(t *testing.T) {
	const commandID = "fan-reversal"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan context.Context, 1)
	finishDevice := make(chan struct{})
	mockController := gomock.NewController(t)
	device := mocks.NewMockDevice(mockController)
	device.EXPECT().Close(gomock.Any()).Return(nil).Times(1)
	fan := &fanReversalTestDevice{Device: device, onRun: func(runCtx context.Context) {
		started <- runCtx
		select {
		case <-finishDevice:
		case <-ctx.Done():
		}
	}}
	driver := mocks.NewMockDriver(mockController)
	driver.EXPECT().NewDevice(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(sdk.NewDeviceResult{Device: fan}, nil).Times(1)
	run := &RunCmd{
		driverGetter: fakeDriverGetter{d: &fanReversalModelDriver{
			Driver: driver,
			caps:   sdk.Capabilities{sdk.CapabilityFanReversal: true},
		}},
		minerSecrets: nodeSecretProvider{},
	}
	command := withTarget(&pb.MinerCommand{
		Action: &pb.MinerCommand_RunDryCoolerFanReversal{
			RunDryCoolerFanReversal: &pb.RunDryCoolerFanReversalAction{DurationMinutes: 3},
		},
	})
	payload := mustMarshal(t, &pb.AgentCommand{
		Command: &pb.AgentCommand_MinerCommand{MinerCommand: command},
	})
	gateway := &reconnectControlGateway{
		firstCommands:                    []pendingCommand{{id: commandID, payload: payload}},
		replacementPendingFanReversalIDs: []string{commandID},
		closeFirst:                       make(chan struct{}),
		acksBySession:                    make(map[int32][]*pb.ControlAck),
	}
	client := newControlClient(t, gateway)
	logger := discardLogger(t)
	state := &bootstrap.State{FleetNodeID: 7}
	startSession := func() <-chan error {
		done := make(chan error, 1)
		go func() { done <- run.runControlSession(ctx, logger, client, state) }()
		return done
	}

	first := startSession()
	var runCtx context.Context
	select {
	case runCtx = <-started:
	case <-ctx.Done():
		t.Fatal("the first stream did not start the fan reversal")
	}
	close(gateway.closeFirst)
	select {
	case err := <-first:
		require.ErrorIs(t, err, io.EOF)
	case <-ctx.Done():
		t.Fatal("the first control session did not close")
	}
	require.NoError(t, runCtx.Err(), "closing the stream must leave the device call active")
	close(finishDevice)
	run.waitForControlWorkers(logger)
	require.Empty(t, gateway.sessionAcks(1))

	second := startSession()
	require.Eventually(t, func() bool { return len(gateway.sessionAcks(2)) > 0 }, 3*time.Second, 20*time.Millisecond,
		"the second stream did not receive the original fan reversal reply")
	cancel()
	select {
	case err := <-second:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("the second control session did not close")
	}
	run.waitForControlWorkers(logger)
	replies := gateway.sessionAcks(2)
	require.Len(t, replies, 1)
	require.Equal(t, commandID, replies[0].GetCommandId())
	require.Equal(t, pb.AckCode_ACK_CODE_OK, replies[0].GetCode())
	require.True(t, replies[0].GetSucceeded())
	require.Equal(t, []byte(sdk.FanReversalStopped), replies[0].GetPayload())
	require.Equal(t, []uint32{3}, fan.minutes)
}

func TestCT1SimulatorFanReversalThroughNode(t *testing.T) {
	container := startCT1BehindNode(t, false, "CT1_FAN_REVERSE_MINUTE=100ms")
	result, err := container.miner.RunDryCoolerFanReversal(t.Context(), 3)
	require.NoError(t, err)
	require.Equal(t, sdk.FanReversalFinished, result)
	require.Equal(t, []commandtype.Type{commandtype.RunDryCoolerFanReversal}, container.link.gatedWrites())
}
