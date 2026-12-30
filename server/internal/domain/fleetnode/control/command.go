package control

import (
	"context"
	"errors"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"google.golang.org/protobuf/proto"
)

type fanReversalDispatch struct {
	command *gatewaypb.ControlCommand
	ctx     context.Context //nolint:containedctx // The gateway checks cancellation and confirms handoff for this call.
	claimed bool            // guarded by Registry.mu
}

// SendCommand dispatches a single ack-only ControlCommand to fleetNodeID and BLOCKS
// until the terminal ControlAck, the connection drops, or ctx expires. A fan
// reversal can receive its original acknowledgement after reconnect. No batches,
// no report scope. This is the transport the remote-node Miner adapter calls from
// inside a command-execution worker; many such calls (and a concurrent discovery)
// may be in flight to one node at once.
//
// Returns ErrNoActiveStream if the node has no live ControlStream (callers map to
// FailedPrecondition). The returned *ControlAck is the agent's structured outcome:
// a non-OK code is NOT a Go error here; the caller inspects ack.Code/Succeeded.
// minimumCommandProtocolVersion is checked before the command is registered or
// enqueued.
func (r *Registry) SendCommand(ctx context.Context, fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion, cmd *gatewaypb.ControlCommand) (*gatewaypb.ControlAck, error) {
	return r.SendCommandWithArtifacts(ctx, fleetNodeID, minimumCommandProtocolVersion, cmd, nil)
}

// SendCommandWithArtifacts dispatches an ack-only command with optional
// artifact-transfer expectations attached to its command_id.
func (r *Registry) SendCommandWithArtifacts(ctx context.Context, fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion, cmd *gatewaypb.ControlCommand, artifacts []ArtifactExpectation) (*gatewaypb.ControlAck, error) {
	ack, _, err := r.SendCommandWithArtifactResults(ctx, fleetNodeID, minimumCommandProtocolVersion, cmd, artifacts)
	return ack, err
}

// SendCommandWithArtifactResults dispatches an ack-only command with optional
// artifact-transfer expectations and returns any completed upload refs alongside
// the terminal ack. Refs are snapshotted before the in-flight command is removed.
func (r *Registry) SendCommandWithArtifactResults(ctx context.Context, fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion, cmd *gatewaypb.ControlCommand, artifacts []ArtifactExpectation) (resultAck *gatewaypb.ControlAck, resultRefs []*gatewaypb.CommandArtifactRef, resultErr error) {
	ctx, span := startCommandDispatchSpan(ctx, fleetNodeID, "", cmd)
	defer func() { finishCommandDispatchSpan(span, resultErr) }()

	c := &inflightCommand{
		id:        cmd.GetCommandId(),
		ack:       make(chan *gatewaypb.ControlAck, 1), // never closed
		artifacts: cloneArtifactExpectations(artifacts),
		done:      make(chan struct{}),
	}
	if minimumCommandProtocolVersion == gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22 && len(artifacts) == 0 {
		var envelope gatewaypb.AgentCommand
		if proto.Unmarshal(cmd.GetPayload(), &envelope) == nil && envelope.GetMinerCommand().GetRunDryCoolerFanReversal() != nil {
			c.fanReversal = &fanReversalDispatch{command: cmd, ctx: ctx}
		}
	}
	outgoing, connDone, err := r.addCmd(fleetNodeID, minimumCommandProtocolVersion, c)
	if err != nil {
		if errors.Is(err, errDuplicateCommandID) {
			err = fleeterror.NewInternalError(err.Error())
		}
		return nil, nil, commandNotEnqueued(err)
	}
	// Always free the slot: on ack, disconnect, or ctx expiry.
	defer r.removeCmd(fleetNodeID, c)

	if err := r.enqueue(ctx, outgoing, connDone, cmd); err != nil {
		if c.fanReversal != nil {
			r.mu.Lock()
			if conn := r.conns[fleetNodeID]; conn != nil && conn.outgoing == outgoing {
				delete(conn.queuedFanReversals, cmd)
			}
			r.mu.Unlock()
		}
		return nil, nil, commandNotEnqueued(err)
	}

	disconnected := c.done
	for {
		select {
		case ack := <-c.ack:
			recordCommandAck(span, ack)
			refs, resultErr := r.completedUploadRefs(ack, c)
			return ack, refs, resultErr
		case <-disconnected:
			if c.fanReversal != nil {
				if !r.fanReversalClaimed(c.fanReversal) {
					return nil, nil, &commandRejectedBeforeDispatchError{ErrNoActiveStream}
				}
				if _, bounded := ctx.Deadline(); bounded {
					// A replacement stream may return the ack for the original start.
					disconnected = nil
					continue
				}
			}
			// A terminal ack that arrived before teardown can still be in the channel.
			select {
			case ack := <-c.ack:
				recordCommandAck(span, ack)
				refs, resultErr := r.completedUploadRefs(ack, c)
				return ack, refs, resultErr
			default:
				return nil, nil, ErrNoActiveStream
			}
		case <-ctx.Done():
			err := fleeterror.NewInternalErrorf("await ack: %w", ctx.Err())
			if c.fanReversal != nil && !r.fanReversalClaimed(c.fanReversal) {
				return nil, nil, &commandRejectedBeforeDispatchError{err}
			}
			return nil, nil, err
		}
	}
}

func (r *Registry) fanReversalClaimed(fan *fanReversalDispatch) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return fan.claimed
}

func (r *Registry) completedUploadRefs(ack *gatewaypb.ControlAck, c *inflightCommand) ([]*gatewaypb.CommandArtifactRef, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	refs := make([]*gatewaypb.CommandArtifactRef, 0, len(c.artifacts))
	missingUploads := 0
	for _, exp := range c.artifacts {
		if exp.Direction != ArtifactDirectionUpload {
			continue
		}
		if !exp.completed || exp.uploadRef == nil {
			missingUploads++
			continue
		}
		refs = append(refs, cloneCommandArtifactRef(exp.uploadRef))
	}
	if ack.GetCode() == gatewaypb.AckCode_ACK_CODE_OK && ack.GetSucceeded() && missingUploads > 0 {
		return refs, fleeterror.NewInternalErrorf("fleet node reported command success before %d expected artifact upload(s) completed", missingUploads)
	}
	return refs, nil
}
