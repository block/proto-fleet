package control

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
)

func TestRegistry_RevokedKeyCannotRegisterAnAlreadyAuthenticatedStream(t *testing.T) {
	registry := NewRegistry()
	const nodeID, revokedKeyID, activeKeyID = 7, 4, 5
	const protocol = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1

	registry.RevokeAPIKey(nodeID, revokedKeyID)
	_, err := registry.RegisterAuthenticated(nodeID, "old", protocol, WithAPIKeyID(revokedKeyID))
	require.ErrorIs(t, err, errSessionInvalidated)

	stream, err := registry.RegisterAuthenticated(nodeID, "new", protocol, WithAPIKeyID(activeKeyID))
	require.NoError(t, err)
	t.Cleanup(stream.Unregister)
	require.NotNil(t, stream)
}

func TestRegistry_ReRegisterEvictsPriorStream(t *testing.T) {
	// Arrange
	r := NewRegistry()
	first := r.Register(7)
	assert.Equal(t, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, first.conn.maxCommandProtocolVersion)
	session, err := r.Send(context.Background(), 7, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "in-flight"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	<-first.Outgoing

	// Act
	second := r.Register(7)
	defer second.Unregister()

	// Assert: prior stream's done channel closed (eviction signal)
	select {
	case _, ok := <-first.Done:
		assert.False(t, ok, "prior stream's done channel should be closed after re-register")
	case <-time.After(time.Second):
		t.Fatal("prior stream's done channel not closed within 1s")
	}

	// Assert: prior in-flight command's done signal closed
	select {
	case _, ok := <-session.Done():
		assert.False(t, ok, "prior command's done channel should be closed after re-register")
	case <-time.After(time.Second):
		t.Fatal("prior command's done channel not closed within 1s")
	}

	// Assert: prior Unregister is a safe no-op (doesn't clobber new stream)
	first.Unregister()
	_, err = r.Send(context.Background(), 7, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "after-evict"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
}

func TestRegistry_ReRegisterReplacesCommandProtocolVersion(t *testing.T) {
	r := NewRegistry()
	legacy, err := r.RegisterAuthenticated(
		7,
		"session",
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_UNSPECIFIED,
	)
	require.NoError(t, err)
	assert.True(t, r.CommandProtocolUpgradeRequired(7))
	assert.Equal(
		t,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_UNSPECIFIED,
		legacy.conn.maxCommandProtocolVersion,
	)

	current, err := r.RegisterAuthenticated(
		7,
		"session",
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
	)
	require.NoError(t, err)
	defer current.Unregister()
	assert.False(t, r.CommandProtocolUpgradeRequired(7))
	assert.Equal(t, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, current.conn.maxCommandProtocolVersion)

	select {
	case <-legacy.Done:
	case <-time.After(time.Second):
		t.Fatal("prior stream was not evicted after command protocol version changed")
	}
}

func TestRegistry_CommandProtocolUpgradeRequiredNeedsActiveConnection(t *testing.T) {
	r := NewRegistry()
	assert.False(t, r.CommandProtocolUpgradeRequired(7))

	stream, err := r.RegisterAuthenticated(
		7,
		"session",
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_UNSPECIFIED,
	)
	require.NoError(t, err)
	assert.True(t, r.CommandProtocolUpgradeRequired(7))

	stream.Unregister()
	assert.False(t, r.CommandProtocolUpgradeRequired(7))
}

func TestRegistry_CommandProtocolUpgradeRequiredForVersion(t *testing.T) {
	for _, installed := range []gatewaypb.CommandProtocolVersion{
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_UNSPECIFIED,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V2,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V3,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V4,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V5,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V7,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V7 + 1,
	} {
		t.Run(installed.String(), func(t *testing.T) {
			r := NewRegistry()
			stream, err := r.RegisterAuthenticated(7, "session", installed)
			require.NoError(t, err)
			defer stream.Unregister()
			for _, minimum := range []gatewaypb.CommandProtocolVersion{
				gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
				gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V2,
				gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V3,
				gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V4,
				gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V5,
				gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6,
				gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V7,
			} {
				require.Equal(t, installed < minimum, r.CommandProtocolUpgradeRequiredForVersion(7, minimum))
			}
			require.Equal(t, installed < gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, r.CommandProtocolUpgradeRequired(7), "the global upgrade threshold must remain V1")
			stream.Unregister()
			require.False(t, r.CommandProtocolUpgradeRequiredForVersion(7, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V4), "an inactive connection is not an upgrade diagnosis")
		})
	}
}

func TestRegistry_CommandProtocolUpgradeRecommended(t *testing.T) {
	r := NewRegistry()
	assert.False(t, r.CommandProtocolUpgradeRecommended(7))
	for _, tc := range []struct {
		version     gatewaypb.CommandProtocolVersion
		recommended bool
	}{
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_UNSPECIFIED, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V2, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V3, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V4, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V5, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V7, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V8, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V9, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V10, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V11, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V13, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V14, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V15, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V16, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V17, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V18, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V19, true},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V20, false},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V20 + 1, false},
	} {
		t.Run(tc.version.String(), func(t *testing.T) {
			stream, err := r.RegisterAuthenticated(7, "session", tc.version)
			require.NoError(t, err)
			assert.Equal(t, tc.recommended, r.CommandProtocolUpgradeRecommended(7))
			stream.Unregister()
			assert.False(t, r.CommandProtocolUpgradeRecommended(7))
		})
	}
}

func TestRegistry_RejectsUnsupportedCommandProtocolBeforeDispatch(t *testing.T) {
	r := NewRegistry()
	stream, err := r.RegisterAuthenticated(
		7,
		"session",
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_UNSPECIFIED,
	)
	require.NoError(t, err)
	defer stream.Unregister()

	t.Run("report-bearing", func(t *testing.T) {
		session, sendErr := r.Send(
			context.Background(),
			7,
			gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
			&gatewaypb.ControlCommand{CommandId: "report"},
			nil,
			ReportKindDiscovery,
			nil,
		)
		require.Nil(t, session)
		assert.True(t, fleeterror.IsFailedPreconditionError(sendErr))
		assert.ErrorContains(t, sendErr, "version 0")
		assert.ErrorContains(t, sendErr, "requires version 1")
		assert.ErrorContains(t, sendErr, "upgrade Fleet Node")
	})

	t.Run("ack-only", func(t *testing.T) {
		ack, sendErr := r.SendCommand(
			context.Background(),
			7,
			gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
			&gatewaypb.ControlCommand{CommandId: "ack"},
		)
		require.Nil(t, ack)
		assert.True(t, fleeterror.IsFailedPreconditionError(sendErr))
	})

	r.mu.Lock()
	assert.Empty(t, r.conns[7].cmds)
	r.mu.Unlock()
	assert.Equal(t, []int64{7}, r.ConnectedFleetNodeIDs())
	select {
	case command := <-stream.Outgoing:
		t.Fatalf("unsupported command was enqueued: %s", command.GetCommandId())
	default:
	}
}

func TestRegistry_AllowsUnknownHigherCommandProtocolVersion(t *testing.T) {
	r := NewRegistry()
	stream, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion(2))
	require.NoError(t, err)
	defer stream.Unregister()

	session, err := r.Send(
		context.Background(),
		7,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
		&gatewaypb.ControlCommand{CommandId: "report"},
		nil,
		ReportKindDiscovery,
		nil,
	)
	require.NoError(t, err)
	defer session.Close()
	assert.Equal(t, "report", (<-stream.Outgoing).GetCommandId())
}

func TestRegistry_DelayedRegistrationRejectsInvalidatedSession(t *testing.T) {
	tests := []struct {
		name       string
		invalidate func(*Registry)
	}{
		{
			name: "replaced",
			invalidate: func(r *Registry) {
				r.ReplaceSession(7, "new-session")
			},
		},
		{
			name: "revoked",
			invalidate: func(r *Registry) {
				r.RevokeSession(7)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := NewRegistry()

			// The old session authenticated before invalidation, but does not
			// register until its delayed Hello arrives afterward.
			test.invalidate(r)
			stream, err := r.RegisterAuthenticated(
				7,
				"old-session",
				gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
			)

			require.ErrorIs(t, err, errSessionInvalidated)
			require.Nil(t, stream)
			require.Empty(t, r.ConnectedFleetNodeIDs())
		})
	}
}

func TestRegistry_ReplacedSessionAllowsCurrentCredential(t *testing.T) {
	r := NewRegistry()
	r.ReplaceSession(7, "new-session")

	stream, err := r.RegisterAuthenticated(
		7,
		"new-session",
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
	)

	require.NoError(t, err)
	defer stream.Unregister()
}

func TestRegistry_SendWithoutStreamReturnsErrNoActiveStream(t *testing.T) {
	// Arrange
	r := NewRegistry()

	// Act
	_, err := r.Send(context.Background(), 9, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "x"}, nil, ReportKindDiscovery, nil)

	// Assert
	assert.True(t, errors.Is(err, ErrNoActiveStream))
}

func TestRegistry_SendDeliversCommandAndRoutesAck(t *testing.T) {
	// Arrange
	r := NewRegistry()
	s := r.Register(42)
	defer s.Unregister()

	// Act
	session, err := r.Send(context.Background(), 42, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "cmd-1", Payload: []byte("p")}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	defer session.Close()

	// Assert: agent receives the command on the outgoing channel
	select {
	case cmd, ok := <-s.Outgoing:
		require.True(t, ok)
		assert.Equal(t, "cmd-1", cmd.GetCommandId())
		assert.Equal(t, []byte("p"), cmd.GetPayload())
	case <-time.After(time.Second):
		t.Fatal("expected command on outgoing channel")
	}

	// Act 2: agent publishes a batch then an ack
	r.PublishBatch(42, "cmd-1", &pairingpb.DiscoverResponse{Devices: []*pairingpb.Device{{DeviceIdentifier: "d1"}}})
	s.PublishAck(&gatewaypb.ControlAck{CommandId: "cmd-1", Succeeded: true})

	// Assert 2
	gotBatch := receive(t, session.Events())
	require.NotNil(t, gotBatch.Batch)
	require.Len(t, gotBatch.Batch.GetDevices(), 1)

	gotAck := receive(t, session.Events())
	require.NotNil(t, gotAck.Ack)
	assert.True(t, gotAck.Ack.GetSucceeded())
}

func TestRegistry_TerminalAckDeliveredWhenEventBufferFull(t *testing.T) {
	// Arrange: a report-bearing command whose event buffer is filled to capacity
	// with best-effort batches the operator has not drained.
	r := NewRegistry()
	s := r.Register(1)
	defer s.Unregister()
	session, err := r.Send(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "discover"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	defer session.Close()
	require.Equal(t, "discover", recvCommandID(t, s))
	for range commandEventBuffer {
		r.PublishBatch(1, "discover", &pairingpb.DiscoverResponse{Devices: []*pairingpb.Device{{DeviceIdentifier: "d"}}})
	}

	// Act: the terminal ack arrives while the buffer is full.
	s.PublishAck(&gatewaypb.ControlAck{CommandId: "discover", Succeeded: true, Code: gatewaypb.AckCode_ACK_CODE_OK})

	// Assert: the ack survives (one best-effort batch is evicted to make room),
	// rather than being dropped and stranding the operator until the timeout.
	var acks, batches int
	events := session.Events()
drain:
	for {
		select {
		case ev := <-events:
			if ev.Ack != nil {
				acks++
				assert.True(t, ev.Ack.GetSucceeded())
			}
			if ev.Batch != nil {
				batches++
			}
		default:
			break drain
		}
	}
	assert.Equal(t, 1, acks, "terminal ack must survive a full event buffer")
	assert.Equal(t, commandEventBuffer-1, batches, "exactly one best-effort batch is evicted for the ack")
}

func TestRegistry_MaximumDiscoveryReportsAndAckFitWithoutDraining(t *testing.T) {
	r := NewRegistry()
	stream := r.Register(1)
	defer stream.Unregister()
	session, err := r.Send(t.Context(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
		&gatewaypb.ControlCommand{CommandId: "full-scan"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	defer session.Close()
	require.Equal(t, "full-scan", recvCommandID(t, stream))

	// A node can identify one device at every endpoint: 4,096 targets × 10 ports.
	// End-only upload must fit even when the operator has not drained any events.
	const reportBatchSize = 1024
	require.Equal(t, 40960, maxReportsPerCommand)
	const batches = 40
	require.LessOrEqual(t, batches+1, commandEventBuffer)
	want := make([]*pairingpb.DiscoverResponse, batches)
	for i := range want {
		want[i] = &pairingpb.DiscoverResponse{Devices: make([]*pairingpb.Device, reportBatchSize)}
		require.NoError(t, r.AdmitReport(1, "full-scan", len(want[i].Devices), ReportKindDiscovery))
		r.PublishBatch(1, "full-scan", want[i])
	}
	assert.ErrorIs(t, r.AdmitReport(1, "full-scan", 1, ReportKindDiscovery), ErrReportQuotaExceeded)
	stream.PublishAck(&gatewaypb.ControlAck{CommandId: "full-scan", Succeeded: true, Code: gatewaypb.AckCode_ACK_CODE_OK})

	for _, batch := range want {
		event := receive(t, session.Events())
		require.Same(t, batch, event.Batch, "no upload batch may be evicted for the ACK")
	}
	event := receive(t, session.Events())
	require.NotNil(t, event.Ack)
	assert.Equal(t, gatewaypb.AckCode_ACK_CODE_OK, event.Ack.GetCode())
	select {
	case extra := <-session.Events():
		t.Fatalf("unexpected extra event: %+v", extra)
	default:
	}
}

func TestRegistry_ConcurrentCommandsNotRejected(t *testing.T) {
	// Arrange: a discovery is already in flight.
	r := NewRegistry()
	s := r.Register(1)
	defer s.Unregister()
	session, err := r.Send(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "discover"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	defer session.Close()
	require.Equal(t, "discover", recvCommandID(t, s))

	// Act: an ack-only command dispatches concurrently rather than being rejected.
	results := make(chan cmdResult, 1)
	go func() {
		ack, sendErr := r.SendCommand(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "m1"})
		results <- cmdResult{ack: ack, err: sendErr}
	}()
	require.Equal(t, "m1", recvCommandID(t, s)) // dispatched ⇒ registered

	// Assert: its terminal ack resolves the blocked SendCommand.
	s.PublishAck(&gatewaypb.ControlAck{CommandId: "m1", Succeeded: true, Code: gatewaypb.AckCode_ACK_CODE_OK})
	res := recvResult(t, results)
	require.NoError(t, res.err)
	require.NotNil(t, res.ack)
	assert.True(t, res.ack.GetSucceeded())
}

func TestRegistry_SendCommandWithoutStreamReturnsErrNoActiveStream(t *testing.T) {
	// Act
	_, err := NewRegistry().SendCommand(context.Background(), 9, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "x"})

	// Assert
	assert.ErrorIs(t, err, ErrNoActiveStream)
}

func TestRegistry_SendCommandUnblocksOnDisconnect(t *testing.T) {
	// Arrange: an ack-only command is in flight.
	r := NewRegistry()
	s := r.Register(1)
	results := make(chan cmdResult, 1)
	go func() {
		ack, sendErr := r.SendCommand(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "m1"})
		results <- cmdResult{ack: ack, err: sendErr}
	}()
	require.Equal(t, "m1", recvCommandID(t, s))

	// Act: the stream disconnects before any ack.
	s.Unregister()

	// Assert
	res := recvResult(t, results)
	assert.ErrorIs(t, res.err, ErrNoActiveStream)
	assert.Nil(t, res.ack)
}

func TestRegistry_SendCommandUnblocksOnCtxCancel(t *testing.T) {
	// Arrange
	r := NewRegistry()
	s := r.Register(1)
	defer s.Unregister()
	ctx, cancel := context.WithCancel(context.Background())
	results := make(chan cmdResult, 1)
	go func() {
		ack, sendErr := r.SendCommand(ctx, 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "m1"})
		results <- cmdResult{ack: ack, err: sendErr}
	}()
	require.Equal(t, "m1", recvCommandID(t, s))

	// Act: caller's context expires before the agent acks.
	cancel()

	// Assert: it returns an error and frees the slot for a re-send of the same id.
	res := recvResult(t, results)
	require.Error(t, res.err)
	require.False(t, IsCommandNotEnqueued(res.err), "cancellation after enqueue remains uncertain")
	assert.Nil(t, res.ack)
	_, err := r.SendCommand(canceledCtx(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "m1"})
	require.Error(t, err) // not errDuplicateCommandID; the slot was freed
	assert.False(t, errors.Is(err, ErrNoActiveStream))
}

func TestRegistry_CanceledContextDoesNotEnqueue(t *testing.T) {
	r := NewRegistry()
	stream := r.Register(1)
	defer stream.Unregister()

	session, err := r.Send(canceledCtx(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "canceled"}, nil, ReportKindDiscovery, nil)

	require.Error(t, err)
	assert.Nil(t, session)
	select {
	case cmd := <-stream.Outgoing:
		t.Fatalf("canceled command %q was enqueued", cmd.GetCommandId())
	default:
	}
	_, ok := r.ReportScopeFor(1, "canceled")
	assert.False(t, ok)
}

func TestRegistry_AckRoutesByKind(t *testing.T) {
	// Arrange: an ack-only command in flight.
	r := NewRegistry()
	s := r.Register(1)
	defer s.Unregister()
	results := make(chan cmdResult, 1)
	go func() {
		ack, sendErr := r.SendCommand(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "mk"})
		results <- cmdResult{ack: ack, err: sendErr}
	}()
	require.Equal(t, "mk", recvCommandID(t, s))

	// Assert: an ack-only command is not a report channel; the report path rejects it.
	assert.ErrorIs(t, r.AdmitReport(1, "mk", 1, ReportKindDiscovery), errNoInFlightCommand)
	_, ok := r.ReportScopeFor(1, "mk")
	assert.False(t, ok)

	// Act + Assert: its ack is delivered to the SendCommand waiter, not dropped.
	s.PublishAck(&gatewaypb.ControlAck{CommandId: "mk", Succeeded: true, Code: gatewaypb.AckCode_ACK_CODE_OK})
	res := recvResult(t, results)
	require.NoError(t, res.err)
	require.NotNil(t, res.ack)
}

func TestRegistry_SendCommandAckPayloadRoutesToMatchingCommand(t *testing.T) {
	r := NewRegistry()
	s := r.Register(1)
	defer s.Unregister()

	first := make(chan cmdResult, 1)
	second := make(chan cmdResult, 1)
	go func() {
		ack, err := r.SendCommand(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "first"})
		first <- cmdResult{ack: ack, err: err}
	}()
	go func() {
		ack, err := r.SendCommand(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "second"})
		second <- cmdResult{ack: ack, err: err}
	}()
	require.ElementsMatch(t, []string{"first", "second"}, []string{recvCommandID(t, s), recvCommandID(t, s)})

	s.PublishAck(&gatewaypb.ControlAck{
		CommandId: "second",
		Succeeded: true,
		Code:      gatewaypb.AckCode_ACK_CODE_OK,
		Payload:   []byte("payload-second"),
	})

	select {
	case res := <-second:
		require.NoError(t, res.err)
		require.NotNil(t, res.ack)
		assert.Equal(t, []byte("payload-second"), res.ack.GetPayload())
	case <-time.After(time.Second):
		t.Fatal("second command did not receive matching ack payload")
	}
	select {
	case res := <-first:
		t.Fatalf("first command should still be waiting, got %+v", res)
	default:
	}

	s.PublishAck(&gatewaypb.ControlAck{
		CommandId: "first",
		Succeeded: true,
		Code:      gatewaypb.AckCode_ACK_CODE_OK,
		Payload:   []byte("payload-first"),
	})
	res := recvResult(t, first)
	require.NoError(t, res.err)
	require.NotNil(t, res.ack)
	assert.Equal(t, []byte("payload-first"), res.ack.GetPayload())
}

func TestRegistry_SendCommandWithArtifactResultsReturnsCompletedUploadRefs(t *testing.T) {
	r := NewRegistry()
	s := r.Register(1)
	defer s.Unregister()
	expectation := ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "dev-1",
	}
	results := make(chan artifactCmdResult, 1)
	go func() {
		ack, refs, err := r.SendCommandWithArtifactResults(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "logs"}, []ArtifactExpectation{expectation})
		results <- artifactCmdResult{ack: ack, refs: refs, err: err}
	}()
	require.Equal(t, "logs", recvCommandID(t, s))
	require.NoError(t, r.AdmitCommandArtifact(1, "logs", expectation))
	ref := &gatewaypb.CommandArtifactRef{
		ArtifactId: "artifact-1",
		Purpose:    expectation.Purpose,
		Filename:   "logs.csv",
		SizeBytes:  123,
		Sha256:     "3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7",
	}
	require.True(t, r.CompleteCommandArtifactUpload(1, "logs", expectation, ref))

	s.PublishAck(&gatewaypb.ControlAck{CommandId: "logs", Succeeded: true, Code: gatewaypb.AckCode_ACK_CODE_OK})

	res := recvArtifactResult(t, results)
	require.NoError(t, res.err)
	require.NotNil(t, res.ack)
	require.Len(t, res.refs, 1)
	assert.Equal(t, ref.GetArtifactId(), res.refs[0].GetArtifactId())
	assert.Equal(t, ref.GetSha256(), res.refs[0].GetSha256())
}

func TestRegistry_SendCommandWithArtifactResultsRejectsOKAckWithoutCompletedUpload(t *testing.T) {
	r := NewRegistry()
	s := r.Register(1)
	defer s.Unregister()
	expectation := ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "dev-1",
	}
	results := make(chan artifactCmdResult, 1)
	go func() {
		ack, refs, err := r.SendCommandWithArtifactResults(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "logs"}, []ArtifactExpectation{expectation})
		results <- artifactCmdResult{ack: ack, refs: refs, err: err}
	}()
	require.Equal(t, "logs", recvCommandID(t, s))

	s.PublishAck(&gatewaypb.ControlAck{CommandId: "logs", Succeeded: true, Code: gatewaypb.AckCode_ACK_CODE_OK})

	res := recvArtifactResult(t, results)
	require.Error(t, res.err)
	require.False(t, IsCommandNotEnqueued(res.err), "post-send artifact validation is not admission evidence")
	assert.Contains(t, res.err.Error(), "expected artifact upload")
	require.NotNil(t, res.ack)
	assert.Empty(t, res.refs)
}

func TestRegistry_TeardownClosesAllInFlightCommands(t *testing.T) {
	// Arrange: a discovery and an ack-only command are both in flight.
	r := NewRegistry()
	s := r.Register(1)
	session, err := r.Send(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "discover"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	require.Equal(t, "discover", recvCommandID(t, s))
	results := make(chan cmdResult, 1)
	go func() {
		ack, sendErr := r.SendCommand(context.Background(), 1, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "mk"})
		results <- cmdResult{ack: ack, err: sendErr}
	}()
	require.Equal(t, "mk", recvCommandID(t, s))

	// Act: re-register evicts the connection, tearing down every in-flight command.
	s2 := r.Register(1)
	defer s2.Unregister()

	// Assert: the discovery session's Done closes and the ack-only waiter unblocks.
	assertClosed(t, session.Done())
	res := recvResult(t, results)
	assert.ErrorIs(t, res.err, ErrNoActiveStream)
}

func TestRegistry_AdmitReportEnforcesQuota(t *testing.T) {
	// Arrange
	r := NewRegistry()
	s := r.Register(77)
	defer s.Unregister()
	session, err := r.Send(context.Background(), 77, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "scan"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	defer session.Close()
	<-s.Outgoing

	// Act + Assert: reports up to the cap are admitted; the batch crossing it is rejected.
	require.NoError(t, r.AdmitReport(77, "scan", maxReportsPerCommand-1, ReportKindDiscovery))
	require.NoError(t, r.AdmitReport(77, "scan", 1, ReportKindDiscovery))
	assert.ErrorIs(t, r.AdmitReport(77, "scan", 1, ReportKindDiscovery), ErrReportQuotaExceeded)

	// Assert: a command_id that is not in flight is rejected as such.
	assert.ErrorIs(t, r.AdmitReport(77, "other", 1, ReportKindDiscovery), errNoInFlightCommand)
	assert.ErrorIs(t, r.AdmitReport(404, "scan", 1, ReportKindDiscovery), errNoInFlightCommand)
}

func TestRegistry_AdmitReportRejectsCrossKind(t *testing.T) {
	// Arrange: one discovery command and one pair command in flight on the same node.
	r := NewRegistry()
	s := r.Register(5)
	defer s.Unregister()
	discSession, err := r.Send(context.Background(), 5, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "disc"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	defer discSession.Close()
	<-s.Outgoing
	pairSession, err := r.Send(context.Background(), 5, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "pair"}, nil, ReportKindPair, nil)
	require.NoError(t, err)
	defer pairSession.Close()
	<-s.Outgoing

	// Act + Assert: each command_id admits only reports of its own kind. A node
	// can't upload discovery rows against a pair command_id (or vice versa).
	assert.NoError(t, r.AdmitReport(5, "disc", 1, ReportKindDiscovery))
	assert.ErrorIs(t, r.AdmitReport(5, "disc", 1, ReportKindPair), errNoInFlightCommand)
	assert.NoError(t, r.AdmitReport(5, "pair", 1, ReportKindPair))
	assert.ErrorIs(t, r.AdmitReport(5, "pair", 1, ReportKindDiscovery), errNoInFlightCommand)
}

func sendPair(t *testing.T, r *Registry, fleetNodeID int64, commandID string, pair *PairMeta) (*Session, *Stream) {
	t.Helper()
	s := r.Register(fleetNodeID)
	session, err := r.Send(context.Background(), fleetNodeID, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: commandID}, nil, ReportKindPair, pair)
	require.NoError(t, err)
	<-s.Outgoing
	return session, s
}

func TestRegistry_AdmitAndScopePairResults_ScopesAndConsumes(t *testing.T) {
	// Arrange: a pair command scoped to three targets.
	r := NewRegistry()
	pair := &PairMeta{OrgID: 9, AssignedBy: nil, Targets: map[string]struct{}{"a": {}, "b": {}, "c": {}}}
	session, s := sendPair(t, r, 3, "p", pair)
	defer s.Unregister()
	defer session.Close()

	// Act: one in-scope ("a"), one out-of-scope ("zzz"), one replay of "a".
	kept, meta, err := r.AdmitAndScopePairResults(3, "p", []*gatewaypb.FleetNodePairResult{
		{DeviceIdentifier: "a"}, {DeviceIdentifier: "zzz"}, {DeviceIdentifier: "a"},
	})

	// Assert: only the first in-scope "a" is kept; out-of-scope + replay dropped;
	// meta carries the operator context for the gateway to persist with.
	require.NoError(t, err)
	require.Len(t, kept, 1)
	assert.Equal(t, "a", kept[0].GetDeviceIdentifier())
	assert.Equal(t, int64(9), meta.OrgID)
}

func TestRegistry_AdmitAndScopePairResults_RejectsEmptyAndKind(t *testing.T) {
	// Arrange
	r := NewRegistry()
	pair := &PairMeta{OrgID: 1, Targets: map[string]struct{}{"a": {}}}
	session, s := sendPair(t, r, 4, "p", pair)
	defer s.Unregister()
	defer session.Close()
	discSession, err := r.Send(context.Background(), 4, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "d"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	defer discSession.Close()
	<-s.Outgoing

	// Act + Assert: empty batch rejected (would consume no quota).
	_, _, err = r.AdmitAndScopePairResults(4, "p", nil)
	assert.ErrorIs(t, err, ErrEmptyReport)

	// An oversized batch admits only the in-scope rows; quota is charged per
	// consumed target, so the extra row is dropped rather than rejecting the batch.
	kept, _, err := r.AdmitAndScopePairResults(4, "p", []*gatewaypb.FleetNodePairResult{
		{DeviceIdentifier: "a"}, {DeviceIdentifier: "b"},
	})
	require.NoError(t, err)
	require.Len(t, kept, 1)
	assert.Equal(t, "a", kept[0].GetDeviceIdentifier())

	// A discovery command_id is not a pair command.
	_, _, err = r.AdmitAndScopePairResults(4, "d", []*gatewaypb.FleetNodePairResult{{DeviceIdentifier: "a"}})
	assert.ErrorIs(t, err, errNoInFlightCommand)
}

func TestRegistry_AdmitAndScopePairResults_DuplicatesDoNotStarveLaterTargets(t *testing.T) {
	// Arrange: two targets; the node first reports a duplicated identifier.
	r := NewRegistry()
	pair := &PairMeta{OrgID: 1, Targets: map[string]struct{}{"a": {}, "b": {}}}
	session, s := sendPair(t, r, 5, "p", pair)
	defer s.Unregister()
	defer session.Close()

	// Act: [a, a] consumes only "a"; a later report for "b" must still be admitted.
	kept, _, err := r.AdmitAndScopePairResults(5, "p", []*gatewaypb.FleetNodePairResult{
		{DeviceIdentifier: "a"}, {DeviceIdentifier: "a"},
	})
	require.NoError(t, err)
	require.Len(t, kept, 1)
	later, _, err := r.AdmitAndScopePairResults(5, "p", []*gatewaypb.FleetNodePairResult{{DeviceIdentifier: "b"}})

	// Assert
	require.NoError(t, err)
	require.Len(t, later, 1)
	assert.Equal(t, "b", later[0].GetDeviceIdentifier())
}

func TestRegistry_ReinstatePairTargets_AllowsRetryAfterPersistFailure(t *testing.T) {
	// Arrange: a consumed target whose persistence failed.
	r := NewRegistry()
	pair := &PairMeta{OrgID: 1, Targets: map[string]struct{}{"a": {}}}
	session, s := sendPair(t, r, 6, "p", pair)
	defer s.Unregister()
	defer session.Close()
	kept, _, err := r.AdmitAndScopePairResults(6, "p", []*gatewaypb.FleetNodePairResult{{DeviceIdentifier: "a"}})
	require.NoError(t, err)
	require.Len(t, kept, 1)

	// Act: the gateway reinstates the target after the persist failure.
	r.ReinstatePairTargets(6, "p", []string{"a"})

	// Assert: a retried report for the same command re-admits the identifier.
	retried, _, err := r.AdmitAndScopePairResults(6, "p", []*gatewaypb.FleetNodePairResult{{DeviceIdentifier: "a"}})
	require.NoError(t, err)
	require.Len(t, retried, 1)
	assert.Equal(t, "a", retried[0].GetDeviceIdentifier())
}

func TestRegistryPairSnapshotsRemainFixedAcrossDispatchAndRetry(t *testing.T) {
	r := NewRegistry()
	operator := int64(7)
	target := &pairingpb.FleetNodePairTarget{DeviceIdentifier: "a", IpAddress: "10.0.0.1", Port: "8080", Endpoints: []*commonpb.DeviceEndpoint{{Id: "a", Host: "10.0.0.1"}}}
	pair := &PairMeta{OrgID: 1, AssignedBy: &operator, Targets: map[string]struct{}{"a": {}}, Snapshots: map[string]*pairingpb.FleetNodePairTarget{"a": target}}
	session, stream := sendPair(t, r, 6, "snapshot", pair)
	defer stream.Unregister()
	defer session.Close()
	target.IpAddress = "10.0.0.99"
	target.Endpoints[0].Host = "10.0.0.99"
	operator = 9
	delete(pair.Snapshots, "a")
	delete(pair.Targets, "a")

	_, meta, err := r.AdmitAndScopePairResults(6, "snapshot", []*gatewaypb.FleetNodePairResult{{DeviceIdentifier: "a"}})
	require.NoError(t, err)
	require.EqualValues(t, 7, *meta.AssignedBy)
	require.Equal(t, "10.0.0.1", meta.Snapshots["a"].GetIpAddress())
	require.Equal(t, "10.0.0.1", meta.Snapshots["a"].GetEndpoints()[0].GetHost())
	meta.Snapshots["a"].IpAddress = "10.0.0.88"
	meta.Snapshots["a"].Endpoints[0].Host = "10.0.0.88"
	r.ReinstatePairTargets(6, "snapshot", []string{"a"})
	_, retried, err := r.AdmitAndScopePairResults(6, "snapshot", []*gatewaypb.FleetNodePairResult{{DeviceIdentifier: "a"}})
	require.NoError(t, err)
	require.Equal(t, "10.0.0.1", retried.Snapshots["a"].GetIpAddress())
	require.Equal(t, "10.0.0.1", retried.Snapshots["a"].GetEndpoints()[0].GetHost())
}

func TestRegistry_UnregisterSignalsInFlightCommandDone(t *testing.T) {
	// Arrange
	r := NewRegistry()
	s := r.Register(99)
	session, err := r.Send(context.Background(), 99, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "drop"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	<-s.Outgoing

	// Act
	s.Unregister()

	// Assert: command's done signal closes so the operator loop wakes rather than blocks
	select {
	case _, ok := <-session.Done():
		assert.False(t, ok, "command's done channel should close after unregister")
	case <-time.After(time.Second):
		t.Fatal("expected command done close after unregister")
	}
}

func TestRegistry_PublishBatchSilentOnUnknownCommand(t *testing.T) {
	// Arrange
	r := NewRegistry()
	s := r.Register(5)
	defer s.Unregister()

	// Act + Assert (no panic, no goroutine leak)
	r.PublishBatch(5, "stale", &pairingpb.DiscoverResponse{})
	r.PublishBatch(404, "anything", &pairingpb.DiscoverResponse{})
}

func TestPublish_DropsWhenChannelFullWithoutBlocking(t *testing.T) {
	// Arrange
	r := NewRegistry()
	s := r.Register(11)
	defer s.Unregister()

	session, err := r.Send(context.Background(), 11, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "flood"}, nil, ReportKindDiscovery, nil)
	require.NoError(t, err)
	defer session.Close()
	<-s.Outgoing
	events := session.Events()

	// Act: fill the buffer, then publish a batch and an ack past capacity. The
	// excess events are dropped (logged) rather than blocking the publisher.
	for range commandEventBuffer {
		r.PublishBatch(11, "flood", &pairingpb.DiscoverResponse{})
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.PublishBatch(11, "flood", &pairingpb.DiscoverResponse{})
		s.PublishAck(&gatewaypb.ControlAck{CommandId: "flood", Succeeded: true})
	}()

	// Assert: the over-capacity publishes return promptly without blocking.
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("publish blocked when the event channel was full")
	}

	// Assert: every buffered event is still deliverable.
	drained := 0
	for {
		select {
		case <-events:
			drained++
		default:
			require.Equal(t, commandEventBuffer, drained, "buffered events must all be deliverable before drops")
			return
		}
	}
}

// TestPublish_RaceWithCleanup exercises an agent's report/ack landing
// concurrently with the operator's Session.Close freeing the command slot.
// Run with `-race`: delivery looks up conn.cmds under the mutex and never closes the
// events channel, so there is no "send on closed channel" hazard to trip.
func TestPublish_RaceWithCleanup(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	s := r.Register(101)
	defer s.Unregister()

	const iters = 200
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range iters {
			session, sendErr := r.Send(context.Background(), 101, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: "race-cmd"}, nil, ReportKindDiscovery, nil)
			if sendErr != nil {
				// Send only fails here if the connection was evicted mid-call; fine, race continues.
				continue
			}
			<-s.Outgoing
			session.Close()
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range iters * 4 {
			r.PublishBatch(101, "race-cmd", &pairingpb.DiscoverResponse{})
			s.PublishAck(&gatewaypb.ControlAck{CommandId: "race-cmd", Succeeded: true})
		}
	}()
	wg.Wait()
}

// TestSend_RaceWithReRegister exercises the path that previously panicked
// when Send wrote to ns.outgoing while a concurrent Register evicted the
// stream and closed old.outgoing. After the fix, Send selects on the
// stream's done channel and returns ErrNoActiveStream cleanly. Run with
// `-race`.
func TestSend_RaceWithReRegister(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	s := r.Register(202)
	defer s.Unregister()

	const iters = 200
	var wg sync.WaitGroup

	// Drainer: keeps the outgoing buffer empty so Send doesn't sit on
	// the buffer too long. Exits when the registry is unregistered.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-s.Done:
				return
			case <-s.Outgoing:
			}
		}
	}()

	// Reconnector: re-registers the same fleet_node id in a loop, each
	// time evicting the prior stream. Old streams' Done channels close.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range iters {
			ns := r.Register(202)
			// drain new outgoing so this iteration doesn't deadlock the next sender
			go func(n *Stream) {
				for {
					select {
					case <-n.Done:
						return
					case <-n.Outgoing:
					}
				}
			}(ns)
		}
	}()

	// Sender: races Send against the reconnector. Before the fix, Send's
	// `ns.outgoing <- cmd` would panic on a closed channel.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range iters * 4 {
			session, sendErr := r.Send(context.Background(), 202, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{
				CommandId: cmdID(i),
			}, nil, ReportKindDiscovery, nil)
			if sendErr == nil {
				session.Close()
			}
		}
	}()

	wg.Wait()
}

func cmdID(i int) string {
	return "race-" + string(rune('a'+(i%26)))
}

func receive(t *testing.T, ch <-chan CommandEvent) CommandEvent {
	t.Helper()
	select {
	case ev, ok := <-ch:
		require.True(t, ok, "channel closed unexpectedly")
		return ev
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
		return CommandEvent{}
	}
}

// cmdResult captures an async SendCommand outcome for a test goroutine.
type cmdResult struct {
	ack *gatewaypb.ControlAck
	err error
}

type artifactCmdResult struct {
	ack  *gatewaypb.ControlAck
	refs []*gatewaypb.CommandArtifactRef
	err  error
}

// recvCommandID drains one dispatched command off the agent's outgoing channel and
// returns its command_id. Receiving it proves the command was registered (addCmd runs
// before the enqueue), so a subsequent PublishAck routes deterministically.
func recvCommandID(t *testing.T, s *Stream) string {
	t.Helper()
	select {
	case cmd, ok := <-s.Outgoing:
		require.True(t, ok, "outgoing channel closed unexpectedly")
		return cmd.GetCommandId()
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for dispatched command")
		return ""
	}
}

func recvResult(t *testing.T, ch <-chan cmdResult) cmdResult {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for SendCommand result")
		return cmdResult{}
	}
}

func recvArtifactResult(t *testing.T, ch <-chan artifactCmdResult) artifactCmdResult {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for SendCommandWithArtifactResults result")
		return artifactCmdResult{}
	}
}

func assertClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case _, ok := <-ch:
		assert.False(t, ok, "channel should be closed")
	case <-time.After(time.Second):
		t.Fatal("channel not closed within 1s")
	}
}

func canceledCtx() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestConnectedFleetNodeIDs_ReflectsRegisterAndUnregister(t *testing.T) {
	// Arrange
	r := NewRegistry()
	s1 := r.Register(1)
	s2 := r.Register(2)

	// Act + Assert: both connected.
	assert.ElementsMatch(t, []int64{1, 2}, r.ConnectedFleetNodeIDs())

	// Act + Assert: unregistering one drops it.
	s1.Unregister()
	assert.ElementsMatch(t, []int64{2}, r.ConnectedFleetNodeIDs())

	// Act + Assert: empty once all are gone.
	s2.Unregister()
	assert.Empty(t, r.ConnectedFleetNodeIDs())
}

func registerInFlightCommandWithArtifacts(t *testing.T, r *Registry, fleetNodeID int64, commandID string, artifacts []ArtifactExpectation) {
	t.Helper()
	r.conns[fleetNodeID] = &connection{
		outgoing: make(chan *gatewaypb.ControlCommand, outgoingBuffer),
		done:     make(chan struct{}),
		cmds: map[string]*inflightCommand{commandID: {
			id:        commandID,
			ack:       make(chan *gatewaypb.ControlAck, 1),
			artifacts: cloneArtifactExpectations(artifacts),
			done:      make(chan struct{}),
		}},
	}
}

func TestAdmitCommandArtifactConsumesUploadExpectation(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-upload-command"
	registerInFlightCommandWithArtifacts(t, r, fleetNodeID, commandID, []ArtifactExpectation{{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	}})

	err := r.AdmitCommandArtifact(fleetNodeID, commandID, ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	})
	require.NoError(t, err)

	err = r.AdmitCommandArtifact(fleetNodeID, commandID, ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	})
	require.ErrorIs(t, err, ErrArtifactAlreadyTransferred)
}

func TestAdmitCommandArtifactTransferReturnsCommandDone(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-upload-command"
	expectation := ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	}
	stream := r.Register(fleetNodeID)
	done := make(chan error, 1)
	go func() {
		_, err := r.SendCommandWithArtifacts(context.Background(), fleetNodeID, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: commandID}, []ArtifactExpectation{expectation})
		done <- err
	}()
	select {
	case <-stream.Outgoing:
	case <-time.After(time.Second):
		t.Fatal("command did not enqueue")
	}

	commandDone, err := r.AdmitCommandArtifactTransfer(fleetNodeID, commandID, expectation)
	require.NoError(t, err)

	stream.Unregister()
	select {
	case <-commandDone:
	case <-time.After(time.Second):
		t.Fatal("command done did not close after unregister")
	}
	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrNoActiveStream)
	case <-time.After(time.Second):
		t.Fatal("command waiter did not return after unregister")
	}
}

func TestReinstateCommandArtifactUploadAllowsRetry(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-upload-command"
	expectation := ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	}
	registerInFlightCommandWithArtifacts(t, r, fleetNodeID, commandID, []ArtifactExpectation{expectation})

	require.NoError(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation))
	require.ErrorIs(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation), ErrArtifactAlreadyTransferred)

	r.ReinstateCommandArtifactUpload(fleetNodeID, commandID, expectation)

	require.NoError(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation))
}

func TestCompletedCommandArtifactUploadReturnsStoredRef(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-upload-command"
	expectation := ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	}
	registerInFlightCommandWithArtifacts(t, r, fleetNodeID, commandID, []ArtifactExpectation{expectation})

	require.NoError(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation))
	ref := &gatewaypb.CommandArtifactRef{
		ArtifactId: "artifact-1",
		Purpose:    expectation.Purpose,
		Filename:   "logs.zip",
		SizeBytes:  123,
		Sha256:     "3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7",
	}
	require.True(t, r.CompleteCommandArtifactUpload(fleetNodeID, commandID, expectation, ref))

	got, ok := r.CompletedCommandArtifactUpload(fleetNodeID, commandID, expectation)
	require.True(t, ok)
	assert.Equal(t, ref.GetArtifactId(), got.GetArtifactId())
	assert.Equal(t, ref.GetSha256(), got.GetSha256())
	got.ArtifactId = "mutated"

	got, ok = r.CompletedCommandArtifactUpload(fleetNodeID, commandID, expectation)
	require.True(t, ok)
	assert.Equal(t, "artifact-1", got.GetArtifactId())
	require.ErrorIs(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation), ErrArtifactAlreadyTransferred)
}

func TestCompletedCommandArtifactUploadRetryConsumesAttempts(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-upload-command"
	expectation := ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	}
	registerInFlightCommandWithArtifacts(t, r, fleetNodeID, commandID, []ArtifactExpectation{expectation})
	require.NoError(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation))
	require.True(t, r.CompleteCommandArtifactUpload(fleetNodeID, commandID, expectation, &gatewaypb.CommandArtifactRef{
		ArtifactId: "artifact-1",
		Purpose:    expectation.Purpose,
		Filename:   "logs.zip",
		SizeBytes:  123,
		Sha256:     "3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7",
	}))

	for range maxCommandArtifactTransferAttempts - 1 {
		commandDone, err := r.AdmitCompletedCommandArtifactUploadRetry(fleetNodeID, commandID, expectation)
		require.NoError(t, err)
		require.NotNil(t, commandDone)
		r.FinishCompletedCommandArtifactUploadRetry(fleetNodeID, commandID, expectation)
	}

	_, err := r.AdmitCompletedCommandArtifactUploadRetry(fleetNodeID, commandID, expectation)
	require.ErrorIs(t, err, ErrArtifactTransferAttemptsExceeded)
}

func TestCompletedCommandArtifactUploadRetryRejectsConcurrentRetry(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-upload-command"
	expectation := ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	}
	registerInFlightCommandWithArtifacts(t, r, fleetNodeID, commandID, []ArtifactExpectation{expectation})
	require.NoError(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation))
	require.True(t, r.CompleteCommandArtifactUpload(fleetNodeID, commandID, expectation, &gatewaypb.CommandArtifactRef{
		ArtifactId: "artifact-1",
		Purpose:    expectation.Purpose,
		Filename:   "logs.zip",
		SizeBytes:  123,
		Sha256:     "3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7",
	}))

	_, err := r.AdmitCompletedCommandArtifactUploadRetry(fleetNodeID, commandID, expectation)
	require.NoError(t, err)
	_, err = r.AdmitCompletedCommandArtifactUploadRetry(fleetNodeID, commandID, expectation)
	require.ErrorIs(t, err, ErrArtifactAlreadyTransferred)

	r.FinishCompletedCommandArtifactUploadRetry(fleetNodeID, commandID, expectation)
	_, err = r.AdmitCompletedCommandArtifactUploadRetry(fleetNodeID, commandID, expectation)
	require.NoError(t, err)
}

func TestCompleteCommandArtifactUploadReportsMissingCommand(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-upload-command"
	expectation := ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	}
	stream := r.Register(fleetNodeID)
	done := make(chan error, 1)
	go func() {
		_, err := r.SendCommandWithArtifacts(context.Background(), fleetNodeID, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{CommandId: commandID}, []ArtifactExpectation{expectation})
		done <- err
	}()
	select {
	case <-stream.Outgoing:
	case <-time.After(time.Second):
		t.Fatal("command did not enqueue")
	}
	require.NoError(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation))
	stream.Unregister()
	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrNoActiveStream)
	case <-time.After(time.Second):
		t.Fatal("command waiter did not return after unregister")
	}

	ok := r.CompleteCommandArtifactUpload(fleetNodeID, commandID, expectation, &gatewaypb.CommandArtifactRef{
		ArtifactId: "artifact-1",
		Purpose:    expectation.Purpose,
		Filename:   "logs.zip",
		SizeBytes:  123,
		Sha256:     "3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7",
	})

	require.False(t, ok)
}

func TestCommandArtifactTransferAttemptsAreCapped(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-upload-command"
	expectation := ArtifactExpectation{
		Direction:        ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: "miner-1",
	}
	registerInFlightCommandWithArtifacts(t, r, fleetNodeID, commandID, []ArtifactExpectation{expectation})

	for range maxCommandArtifactTransferAttempts {
		require.NoError(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation))
		r.ReinstateCommandArtifactUpload(fleetNodeID, commandID, expectation)
	}

	require.ErrorIs(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation), ErrArtifactTransferAttemptsExceeded)
}

func TestCommandArtifactUploadSlotsLimitConcurrentStreams(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	stream := r.Register(fleetNodeID)
	defer stream.Unregister()

	var releases []ArtifactTransferRelease
	for range MaxConcurrentCommandArtifactUploadsPerFleetNode {
		release, err := r.AcquireCommandArtifactUpload(fleetNodeID)
		require.NoError(t, err)
		releases = append(releases, release)
	}
	_, err := r.AcquireCommandArtifactUpload(fleetNodeID)
	require.ErrorIs(t, err, ErrArtifactTransferLimitExceeded)

	releases[0]()

	release, err := r.AcquireCommandArtifactUpload(fleetNodeID)
	require.NoError(t, err)
	release()
	for _, release := range releases[1:] {
		release()
	}
}

func TestCommandArtifactUploadSlotSurvivesControlStreamReconnect(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	oldStream := r.Register(fleetNodeID)

	release, err := r.AcquireCommandArtifactUpload(fleetNodeID)
	require.NoError(t, err)
	_ = r.Register(fleetNodeID)

	var releases []ArtifactTransferRelease
	for range MaxConcurrentCommandArtifactUploadsPerFleetNode - 1 {
		nextRelease, err := r.AcquireCommandArtifactUpload(fleetNodeID)
		require.NoError(t, err)
		releases = append(releases, nextRelease)
	}
	_, err = r.AcquireCommandArtifactUpload(fleetNodeID)
	require.ErrorIs(t, err, ErrArtifactTransferLimitExceeded)

	oldStream.Unregister()
	_, err = r.AcquireCommandArtifactUpload(fleetNodeID)
	require.ErrorIs(t, err, ErrArtifactTransferLimitExceeded)

	release()
	nextRelease, err := r.AcquireCommandArtifactUpload(fleetNodeID)
	require.NoError(t, err)
	nextRelease()
	for _, release := range releases {
		release()
	}
}

func TestCommandArtifactDownloadSlotsLimitConcurrentStreams(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	stream := r.Register(fleetNodeID)
	defer stream.Unregister()

	var releases []ArtifactTransferRelease
	for range maxConcurrentCommandArtifactDownloadsPerFleetNode {
		release, err := r.AcquireCommandArtifactDownload(fleetNodeID)
		require.NoError(t, err)
		releases = append(releases, release)
	}
	_, err := r.AcquireCommandArtifactDownload(fleetNodeID)
	require.ErrorIs(t, err, ErrArtifactTransferLimitExceeded)

	releases[0]()

	release, err := r.AcquireCommandArtifactDownload(fleetNodeID)
	require.NoError(t, err)
	release()
	for _, release := range releases[1:] {
		release()
	}
}

func TestCommandArtifactUploadSlotRequiresActiveStream(t *testing.T) {
	r := NewRegistry()

	_, err := r.AcquireCommandArtifactUpload(12)

	require.ErrorIs(t, err, ErrNoActiveStream)
}

func TestAdmitCommandArtifactConsumesDownloadExpectation(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-download-command"
	registerInFlightCommandWithArtifacts(t, r, fleetNodeID, commandID, []ArtifactExpectation{{
		Direction:  ArtifactDirectionDownload,
		Purpose:    gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD,
		ArtifactID: "artifact-1",
	}})

	err := r.AdmitCommandArtifact(fleetNodeID, commandID, ArtifactExpectation{
		Direction:  ArtifactDirectionDownload,
		Purpose:    gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD,
		ArtifactID: "artifact-1",
	})
	require.NoError(t, err)

	err = r.AdmitCommandArtifact(fleetNodeID, commandID, ArtifactExpectation{
		Direction:  ArtifactDirectionDownload,
		Purpose:    gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD,
		ArtifactID: "artifact-1",
	})
	require.ErrorIs(t, err, ErrArtifactAlreadyTransferred)

	err = r.AdmitCommandArtifact(fleetNodeID, commandID, ArtifactExpectation{
		Direction:  ArtifactDirectionDownload,
		Purpose:    gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD,
		ArtifactID: "other-artifact",
	})
	require.ErrorIs(t, err, ErrArtifactNotExpected)
}

func TestReinstateCommandArtifactDownloadAllowsRetryBeforeCompletion(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-download-command"
	expectation := ArtifactExpectation{
		Direction:  ArtifactDirectionDownload,
		Purpose:    gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD,
		ArtifactID: "artifact-1",
	}
	registerInFlightCommandWithArtifacts(t, r, fleetNodeID, commandID, []ArtifactExpectation{expectation})

	require.NoError(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation))
	require.ErrorIs(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation), ErrArtifactAlreadyTransferred)

	r.ReinstateCommandArtifactTransfer(fleetNodeID, commandID, expectation)

	require.NoError(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation))
	r.CompleteCommandArtifactTransfer(fleetNodeID, commandID, expectation)
	require.ErrorIs(t, r.AdmitCommandArtifact(fleetNodeID, commandID, expectation), ErrArtifactAlreadyTransferred)
}

func TestAdmitCommandArtifactRequiresDownloadArtifactID(t *testing.T) {
	r := NewRegistry()
	fleetNodeID := int64(12)
	commandID := "artifact-download-command"
	registerInFlightCommandWithArtifacts(t, r, fleetNodeID, commandID, []ArtifactExpectation{{
		Direction: ArtifactDirectionDownload,
		Purpose:   gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD,
	}})

	err := r.AdmitCommandArtifact(fleetNodeID, commandID, ArtifactExpectation{
		Direction:  ArtifactDirectionDownload,
		Purpose:    gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD,
		ArtifactID: "artifact-1",
	})
	require.ErrorIs(t, err, ErrArtifactNotExpected)
}

func TestRegistryEquipmentRejectsV1BeforeEnqueue(t *testing.T) {
	r := NewRegistry()
	stream, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1)
	require.NoError(t, err)
	defer stream.Unregister()
	_, err = r.SendCommand(t.Context(), 7, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V2, &gatewaypb.ControlCommand{CommandId: "equipment"})
	require.True(t, fleeterror.IsFailedPreconditionError(err))
	require.ErrorContains(t, err, "requires version 2")
	select {
	case <-stream.Outgoing:
		t.Fatal("unsupported command enqueued")
	default:
	}
}

func TestRegistryTankMiningRejectsLegacyProtocolBeforeEnqueue(t *testing.T) {
	for _, version := range []gatewaypb.CommandProtocolVersion{
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_UNSPECIFIED,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V2,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V3,
	} {
		t.Run(version.String(), func(t *testing.T) {
			r := NewRegistry()
			stream, err := r.RegisterAuthenticated(7, "session", version)
			require.NoError(t, err)
			defer stream.Unregister()
			_, err = r.SendCommand(t.Context(), 7, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V4, &gatewaypb.ControlCommand{CommandId: "tanks"})
			require.True(t, fleeterror.IsFailedPreconditionError(err))
			require.ErrorIs(t, err, ErrCommandProtocolUpgradeRequired)
			require.ErrorContains(t, err, "requires version 4")
			require.ErrorContains(t, err, "upgrade Fleet Node")
			select {
			case <-stream.Outgoing:
				t.Fatal("unsupported tank command enqueued")
			default:
			}
		})
	}
}

func TestRegistryPoolWritesRejectLegacyProtocolBeforeEnqueue(t *testing.T) {
	for _, version := range []gatewaypb.CommandProtocolVersion{
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1,
		gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V2,
	} {
		t.Run(version.String(), func(t *testing.T) {
			registry := NewRegistry()
			stream, err := registry.RegisterAuthenticated(7, "session", version)
			require.NoError(t, err)
			defer stream.Unregister()
			_, err = registry.SendCommand(t.Context(), 7, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V3, &gatewaypb.ControlCommand{CommandId: "sealed-pools"})
			require.True(t, fleeterror.IsFailedPreconditionError(err))
			require.ErrorContains(t, err, "requires version 3")
			select {
			case <-stream.Outgoing:
				t.Fatal("pool write enqueued for legacy node")
			default:
			}
		})
	}
}

func TestRegistry_DisconnectedSince_NeverConnectedReportsRegistryStart(t *testing.T) {
	before := time.Now()
	r := NewRegistry()
	after := time.Now()

	since, ok := r.DisconnectedSince(7)

	assert.True(t, ok)
	assert.False(t, since.Before(before))
	assert.False(t, since.After(after))
	assert.False(t, r.Connected(7))
}

func TestRegistry_DisconnectedSince_ConnectedNodeReportsNotDisconnected(t *testing.T) {
	r := NewRegistry()
	stream, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	defer stream.Unregister()

	since, ok := r.DisconnectedSince(7)

	assert.True(t, r.Connected(7))
	assert.False(t, ok)
	assert.True(t, since.IsZero())
}

func TestRegistry_DisconnectedSince_UnregisterRecordsTime(t *testing.T) {
	r := NewRegistry()
	stream, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	beforeUnregister := time.Now()

	stream.Unregister()

	since, ok := r.DisconnectedSince(7)
	assert.False(t, r.Connected(7))
	assert.True(t, ok)
	assert.False(t, since.Before(beforeUnregister))
	assert.False(t, since.After(time.Now()))
}

func TestRegistry_DisconnectedSince_ServerDisconnectRecordsTime(t *testing.T) {
	r := NewRegistry()
	_, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	beforeDisconnect := time.Now()

	r.Disconnect(7)

	since, ok := r.DisconnectedSince(7)
	assert.False(t, r.Connected(7))
	assert.True(t, ok)
	assert.False(t, since.Before(beforeDisconnect))
}

func TestRegistry_DisconnectedSince_ReconnectClearsDisconnectTime(t *testing.T) {
	r := NewRegistry()
	first, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	first.Unregister()
	_, disconnected := r.DisconnectedSince(7)
	require.True(t, disconnected)

	second, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	defer second.Unregister()

	since, ok := r.DisconnectedSince(7)
	assert.True(t, r.Connected(7))
	assert.False(t, ok)
	assert.True(t, since.IsZero())
}

func TestRegistry_DisconnectedSince_EvictedStreamDoesNotMarkNodeDisconnected(t *testing.T) {
	r := NewRegistry()
	first, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	second, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	defer second.Unregister()

	first.Unregister()

	since, ok := r.DisconnectedSince(7)
	assert.True(t, r.Connected(7))
	assert.False(t, ok)
	assert.True(t, since.IsZero())
}

func TestRegistry_DisconnectedSince_TracksNodesIndependently(t *testing.T) {
	r := NewRegistry()
	one, err := r.RegisterAuthenticated(1, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	two, err := r.RegisterAuthenticated(2, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	defer two.Unregister()

	one.Unregister()

	assert.False(t, r.Connected(1))
	assert.True(t, r.Connected(2))
	_, ok := r.DisconnectedSince(2)
	assert.False(t, ok)
}

func TestRegistry_ConnectedSince_ReportsLatestRegistration(t *testing.T) {
	r := NewRegistry()
	first, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	first.Unregister()
	beforeReconnect := time.Now()

	second, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)
	defer second.Unregister()

	since, ok := r.ConnectedSince(7)
	assert.True(t, ok)
	assert.False(t, since.Before(beforeReconnect))
}

func TestRegistry_ConnectedSince_DisconnectedNodeReportsNotConnected(t *testing.T) {
	r := NewRegistry()
	stream, err := r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6)
	require.NoError(t, err)

	stream.Unregister()

	_, ok := r.ConnectedSince(7)
	assert.False(t, ok)
}

func TestConnectionCountTracksReplacement(t *testing.T) {
	registry := NewRegistry()
	first := registry.Register(10)
	require.Equal(t, int64(1), registry.ConnectionCount())
	second := registry.Register(10)
	first.Unregister()
	require.Equal(t, int64(1), registry.ConnectionCount())
	second.Unregister()
	require.Zero(t, registry.ConnectionCount())
}

func TestProtocolMetricsExcludeDisconnectedNodes(t *testing.T) {
	var results []bool
	r := NewRegistry().WithProtocolObserver(func(compatible bool) { results = append(results, compatible) })
	_, _, err := r.addCmd(7, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6, &inflightCommand{id: "missing"})
	require.ErrorIs(t, err, ErrNoActiveStream)
	require.Empty(t, results)
	_, err = r.RegisterAuthenticated(7, "session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1)
	require.NoError(t, err)
	_, _, err = r.addCmd(7, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6, &inflightCommand{id: "incompatible"})
	require.ErrorIs(t, err, ErrCommandProtocolUpgradeRequired)
	_, _, err = r.addCmd(7, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &inflightCommand{id: "compatible"})
	require.NoError(t, err)
	require.Equal(t, []bool{false, true}, results)
}

func TestProtocolMetricsForDispatchPrechecks(t *testing.T) {
	const nodeID = 7
	const installed = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1
	const required = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V8
	var results []bool
	r := NewRegistry().WithProtocolObserver(func(compatible bool) { results = append(results, compatible) })

	require.False(t, r.CommandProtocolUpgradeRequiredForDispatch(nodeID, required))
	require.False(t, r.SupportsCommandProtocolVersion(nodeID, required))
	require.False(t, r.SupportsMinerWebForDispatch(nodeID))
	require.Empty(t, results)

	stream, err := r.RegisterAuthenticated(nodeID, "session", installed)
	require.NoError(t, err)
	defer stream.Unregister()

	require.True(t, r.CommandProtocolUpgradeRequiredForVersion(nodeID, required))
	require.False(t, r.SupportsMinerWeb(nodeID))
	require.False(t, r.CommandProtocolUpgradeRequiredForDispatch(nodeID, installed))
	require.True(t, r.SupportsCommandProtocolVersion(nodeID, installed))
	require.Empty(t, results)

	require.True(t, r.CommandProtocolUpgradeRequiredForDispatch(nodeID, required))
	require.False(t, r.SupportsCommandProtocolVersion(nodeID, required))
	require.False(t, r.SupportsMinerWebForDispatch(nodeID))
	require.Equal(t, []bool{false, false, false}, results)
	_, _, err = r.addCmd(nodeID, installed, &inflightCommand{id: "compatible", done: make(chan struct{})})
	require.NoError(t, err)
	require.Equal(t, []bool{false, false, false, true}, results)
}
