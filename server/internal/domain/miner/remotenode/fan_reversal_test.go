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

func TestFanReversalQueuedAtDisconnectWasNotDispatched(t *testing.T) {
	registry := control.NewRegistry()
	stream, err := registry.RegisterAuthenticated(7, "session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
	require.NoError(t, err)
	t.Cleanup(stream.Unregister)

	ctx := sdk.WithFanReversalHandoff(t.Context(), func() {
		t.Error("the registry confirmed handoff before the gateway took the command")
	})
	miner := newTestMiner(t, registry)
	done := make(chan error, 1)
	go func() {
		_, err := miner.RunDryCoolerFanReversal(ctx, 3)
		done <- err
	}()
	require.Eventually(t, func() bool { return len(stream.Outgoing) == 1 }, 2*time.Second, time.Millisecond)
	stream.Unregister()
	replacement, err := registry.RegisterAuthenticated(7, "new session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
	require.NoError(t, err)
	t.Cleanup(replacement.Unregister)
	require.Empty(t, replacement.PendingFanReversalIDs())
	require.False(t, stream.ClaimOutgoingCommand(t.Context(), <-stream.Outgoing), "the old gateway must discard the queued start")

	select {
	case err := <-done:
		require.True(t, devicewrite.IsNotDispatched(err), "%v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Fleet waited for a reply to a queued start after disconnect")
	}
}

func TestFanReversalCanceledInQueueWasNotDispatched(t *testing.T) {
	registry := control.NewRegistry()
	stream, err := registry.RegisterAuthenticated(7, "session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
	require.NoError(t, err)
	t.Cleanup(stream.Unregister)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ctx = sdk.WithFanReversalHandoff(ctx, func() {
		t.Error("the registry confirmed handoff before the gateway took the command")
	})
	miner := newTestMiner(t, registry)
	done := make(chan error, 1)
	go func() {
		_, err := miner.RunDryCoolerFanReversal(ctx, 3)
		done <- err
	}()
	require.Eventually(t, func() bool { return len(stream.Outgoing) == 1 }, 2*time.Second, time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.True(t, devicewrite.IsNotDispatched(err), "%v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Fleet waited for a reply to a canceled queued start")
	}
	require.False(t, stream.ClaimOutgoingCommand(t.Context(), <-stream.Outgoing), "the gateway must discard the canceled start")
	require.Empty(t, stream.PendingFanReversalIDs())
}

func TestFanReversalUnconfirmedAfterClaimedStartLosesStream(t *testing.T) {
	registry := control.NewRegistry()
	stream, err := registry.RegisterAuthenticated(7, "session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
	require.NoError(t, err)
	t.Cleanup(stream.Unregister)
	claimed := make(chan struct{})
	miner := newTestMiner(t, readRetrySender(func(ctx context.Context, command *pb.ControlCommand) (*pb.ControlAck, error) {
		wait, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		wait = sdk.WithFanReversalHandoff(wait, func() { close(claimed) })
		return registry.SendCommand(wait, 7, pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22, command)
	}))
	done := make(chan error, 1)
	go func() {
		_, err := miner.RunDryCoolerFanReversal(t.Context(), 3)
		done <- err
	}()
	var command *pb.ControlCommand
	select {
	case command = <-stream.Outgoing:
		require.True(t, stream.ClaimOutgoingCommand(t.Context(), command))
	case <-time.After(2 * time.Second):
		t.Fatal("Fleet did not queue the fan reversal")
	}
	select {
	case <-claimed:
	default:
		t.Fatal("the registry did not confirm handoff at the gateway claim")
	}
	stream.Unregister()
	replacement, err := registry.RegisterAuthenticated(7, "new session", pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22)
	require.NoError(t, err)
	t.Cleanup(replacement.Unregister)
	require.Equal(t, []string{command.GetCommandId()}, replacement.PendingFanReversalIDs())
	select {
	case err := <-done:
		require.True(t, devicewrite.IsUncertainDelivery(err), "%v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Fleet did not report the missing reply at the deadline")
	}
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
			handedOff := make(chan struct{})
			ctx = sdk.WithFanReversalHandoff(ctx, func() { close(handedOff) })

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
			case command := <-stream.Outgoing:
				require.True(t, stream.ClaimOutgoingCommand(t.Context(), command))
				select {
				case <-handedOff:
				default:
					t.Fatal("the registry did not confirm handoff at the gateway claim")
				}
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
				t.Fatal("Fleet did not queue the fan reversal")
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
