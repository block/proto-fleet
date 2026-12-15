package remotenode

import (
	"context"
	"testing"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestFanReversalUsesVersionedNodeCommand(t *testing.T) {
	sender := okSender()
	sender.ack.Payload = []byte("stopped")
	miner := newTestMiner(t, sender)
	_, err := miner.RunDryCoolerFanReversal(t.Context(), 11)
	require.Error(t, err)
	require.Nil(t, sender.cmd)
	result, err := miner.RunDryCoolerFanReversal(t.Context(), 10)
	require.NoError(t, err)
	require.Equal(t, sdk.FanReversalStopped, result)
	require.Equal(t, pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22, sender.minimumCommandProtocolVersion)
	var cmd pb.AgentCommand
	require.NoError(t, proto.Unmarshal(sender.cmd.Payload, &cmd))
	require.EqualValues(t, 10, cmd.GetMinerCommand().GetRunDryCoolerFanReversal().GetDurationMinutes())

	registry := control.NewRegistry()
	stream, err := registry.RegisterAuthenticated(7, "session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V21)
	require.NoError(t, err)
	defer stream.Unregister()
	ctx := sdk.WithFanReversalHandoff(t.Context(), func() {
		t.Error("the registry confirmed handoff to an older node")
	})
	_, err = newTestMiner(t, registry).RunDryCoolerFanReversal(ctx, 3)
	require.ErrorIs(t, err, control.ErrCommandProtocolUpgradeRequired)
}

func TestFanReversalCancellationBeforeDispatch(t *testing.T) {
	sender := okSender()
	miner := newTestMiner(t, sender)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	result, err := miner.RunDryCoolerFanReversal(ctx, 3)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, devicewrite.IsNotDispatched(err))
	require.Nil(t, sender.cmd)
	require.Equal(t, sdk.FanReversalUnknown, result)
}

func TestFanReversalUnconfirmedAfterReconnectDeadline(t *testing.T) {
	registry := control.NewRegistry()
	stream, err := registry.RegisterAuthenticated(7, "session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
	require.NoError(t, err)
	defer stream.Unregister()
	miner := newTestMiner(t, readRetrySender(func(ctx context.Context, command *pb.ControlCommand) (*pb.ControlAck, error) {
		wait, cancel := context.WithCancel(ctx)
		defer cancel()
		wait = sdk.WithFanReversalHandoff(wait, func() {
			stream.Unregister()
			cancel()
		})
		return registry.SendCommand(wait, 7, pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22, command)
	}))
	result, err := miner.RunDryCoolerFanReversal(t.Context(), 3)
	require.True(t, devicewrite.IsUncertainDelivery(err))
	require.Equal(t, sdk.FanReversalUnknown, result)
	replacement, err := registry.RegisterAuthenticated(7, "new session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
	require.NoError(t, err)
	defer replacement.Unregister()
	require.Empty(t, replacement.PendingFanReversalIDs())
}

func TestFanReversalWaitsForNodeAfterCallerCancellation(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		name := "acknowledged"
		if disconnect {
			name = "acknowledged after reconnect"
		}
		t.Run(name, func(t *testing.T) {
			registry := control.NewRegistry()
			stream, err := registry.RegisterAuthenticated(7, "session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
			require.NoError(t, err)
			defer stream.Unregister()
			sentCtx := make(chan context.Context, 1)
			miner := newTestMiner(t, readRetrySender(func(ctx context.Context, command *pb.ControlCommand) (*pb.ControlAck, error) {
				sentCtx <- ctx
				return registry.SendCommand(ctx, 7, pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22, command)
			}))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			handedOff := make(chan *pb.ControlCommand, 1)
			ctx = sdk.WithFanReversalHandoff(ctx, func() {
				select {
				case command := <-stream.Outgoing:
					handedOff <- command
				default:
					handedOff <- nil
				}
			})

			type outcome struct {
				result sdk.FanReversalResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := miner.RunDryCoolerFanReversal(ctx, 3)
				done <- outcome{result, err}
			}()
			select {
			case command := <-handedOff:
				require.NotNil(t, command, "handoff must follow enqueue")
				cancel()
				waitCtx := <-sentCtx
				require.NoError(t, waitCtx.Err(), "the command must keep waiting for its acknowledgement")
				deadline, ok := waitCtx.Deadline()
				require.True(t, ok)
				require.Greater(t, time.Until(deadline), sdk.FanReversalPluginTimeout(3)+25*time.Second)
				reply := stream
				if disconnect {
					stream.Unregister()
					reply, err = registry.RegisterAuthenticated(7, "new session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
					require.NoError(t, err)
					defer reply.Unregister()
					require.Equal(t, []string{command.GetCommandId()}, reply.PendingFanReversalIDs())
					other, err := registry.RegisterAuthenticated(8, "other", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
					require.NoError(t, err)
					defer other.Unregister()
					require.Empty(t, other.PendingFanReversalIDs())
					other.PublishAck(&pb.ControlAck{CommandId: command.GetCommandId(), Code: pb.AckCode_ACK_CODE_OK, Succeeded: true, Payload: []byte("stopped")})
					require.Empty(t, reply.Outgoing, "Fleet must never repeat a start")
				}
				reply.PublishAck(&pb.ControlAck{CommandId: command.GetCommandId(), Code: pb.AckCode_ACK_CODE_OK, Succeeded: true, Payload: []byte("finished")})
			case <-time.After(2 * time.Second):
				t.Fatal("the registry did not confirm handoff")
			}
			select {
			case outcome := <-done:
				require.NoError(t, outcome.err)
				require.Equal(t, sdk.FanReversalFinished, outcome.result)
			case <-time.After(2 * time.Second):
				t.Fatal("Fleet did not return after the node response")
			}
		})
	}
}
