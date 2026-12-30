package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"math/rand"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/block/proto-fleet/server/internal/domain/deviceendpoints"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/internal/admissionctx"
	"github.com/block/proto-fleet/server/internal/domain/discoverylimits"
	fleetnodecontrol "github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/netscan"
	"github.com/block/proto-fleet/server/internal/domain/plugins"
	"github.com/block/proto-fleet/server/internal/domain/stableidentity"
	"github.com/block/proto-fleet/server/internal/fleetnode/bootstrap"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

const (
	controlReconnectInitial = 1 * time.Second
	controlReconnectMax     = 30 * time.Second
	// A session that survives this long resets the reconnect backoff; flapping
	// connections keep backoff growing.
	stableSessionThreshold = 30 * time.Second
	probeConcurrency       = 32
	// Leave 30s for dispatch and ACK delivery within the server's 12m wait
	// after the 10m scan budget. This is one budget for all report batches.
	discoveryReportTimeout = 90 * time.Second
	maxDevicesPerReport    = 1024 // server enforces max_items=1024
	maxIPsPerCommand       = discoverylimits.MaxScanTargets
	maxPortsPerIP          = discoverylimits.MaxPortsPerIP
	// Mirrors the proto cap so a verbose error doesn't fail buf-validate on the ack itself.
	maxAckErrorMessageBytes = 4096
	// Mirrors ControlAck.payload's proto cap; result-bearing commands must not
	// make the ack itself invalid.
	maxAckPayloadBytes = 8 << 20
	// Endpoint recovery and get-errors retain their existing 1 MiB budget.
	maxCommandResultPayloadBytes = 1 << 20
	// These aliases keep the runtime and its tests tied to the shared server/node
	// admission policy. Discovery retains a separate process-wide slot.
	commandPoolSize               = fleetnodecontrol.MaxConcurrentCommandsPerFleetNode
	deferrableReadCommandPoolSize = fleetnodecontrol.MaxConcurrentDeferrableReadsPerFleetNode
)

// var, not const, so tests can drive the deadline-during-scan path.
var commandTimeout = 10 * time.Minute

// Matches the server's pairing.perDeviceDiscoveryTimeout; 3s wasn't enough
// for the plugin's TCP+protocol handshake on real miners. var so the
// supervisor test can shrink it.
var perProbeTimeout = 10 * time.Second

// Bound the initial Hello/Accepted exchange; accepted streams are long-lived.
// Keep it at or above stableSessionThreshold so a timed-out handshake resets
// reconnect backoff instead of doubling it. var so transport tests can exercise
// expiry without waiting 30 seconds.
var controlHandshakeTimeout = 30 * time.Second

type discoverer interface {
	Probe(ctx context.Context, ipAddress, port string) (*pb.DiscoveredDeviceReport, error)
	DefaultDiscoveryPorts(ctx context.Context) []string
}

// acker keeps handleCommand testable without a real bidi stream.
type acker interface {
	Send(req *pb.ControlStreamRequest) error
}

type observedAcker struct {
	inner   acker
	ack     *pb.ControlAck
	sendErr error
}

func (o *observedAcker) Send(req *pb.ControlStreamRequest) error {
	err := o.inner.Send(req)
	if ack := req.GetAck(); ack != nil {
		o.ack = ack
		o.sendErr = err
	}
	return err
}

type controlAdmissionRejectReason string

const (
	controlAdmissionRejectShared     controlAdmissionRejectReason = "shared_limit"
	controlAdmissionRejectDeferrable controlAdmissionRejectReason = "deferrable_read_limit"
	controlAdmissionRejectExclusive  controlAdmissionRejectReason = "exclusive_limit"
)

var errControlSenderClosed = errors.New("control session sender closed")

var (
	errControlSessionRotated   = errors.New("control session credentials rotated")
	errControlSessionExpired   = errors.New("control session credentials expired")
	errControlStreamSilent     = errors.New("control stream silent past keepalive deadline")
	errControlHandshakeTimeout = errors.New("control stream handshake timed out")
)

const minControlKeepaliveInterval = time.Second

// connect-go bidi streams are not safe for concurrent Send. The receive
// loop's busy-ack and the worker's completion ack now share a stream;
// serialize through this wrapper.
type lockedAcker struct {
	mu     sync.Mutex
	inner  acker
	closed atomic.Bool
}

func (l *lockedAcker) Send(req *pb.ControlStreamRequest) error {
	if l.closed.Load() {
		return errControlSenderClosed
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed.Load() {
		return errControlSenderClosed
	}
	return l.inner.Send(req)
}

func (l *lockedAcker) Close() {
	l.closed.Store(true)
}

type endpoint struct{ ip, port string }

type commandError struct {
	code             pb.AckCode
	msg              string
	minerProbeFailed bool
}

func (e *commandError) Error() string { return e.msg }

func cmdErr(code pb.AckCode, format string, args ...any) *commandError {
	return &commandError{code: code, msg: fmt.Sprintf(format, args...)}
}

func (r *RunCmd) runControlLoop(ctx context.Context, client gatewayClient, st *bootstrap.State, logger *slog.Logger) error {
	r.initControlConcurrency()
	loopLogger := logger.With("fleet_node_id", st.FleetNodeID)
	backoff := controlReconnectInitial
	// Per-loop rng so tests don't race on math/rand's global source.
	rng := rand.New(rand.NewSource(time.Now().UnixNano())) //nolint:gosec // jitter, not crypto
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		started := time.Now()
		err := r.runControlSession(ctx, loopLogger, client, st)
		if err == nil {
			return nil
		}
		if errors.Is(err, bootstrap.ErrBeginAuthRejected) || connect.CodeOf(err) == connect.CodeNotFound {
			return operatorActionRequired(err)
		}
		if connect.CodeOf(err) == connect.CodeUnimplemented {
			// Old server: drop to heartbeat-only instead of looping forever.
			loopLogger.Info("control stream unimplemented by server; running heartbeat-only", "err", err)
			return nil
		}
		sleep, nextBackoff := controlReconnectDelay(err, time.Since(started), backoff, rng)
		loopLogger.Warn("control stream disconnected; will reconnect", "backoff", sleep.String(), "err", err)
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		backoff = nextBackoff
	}
}

func controlReconnectDelay(err error, sessionDuration, backoff time.Duration, rng *rand.Rand) (time.Duration, time.Duration) {
	if isNotActiveControlError(err) {
		return jitterControlReconnect(controlReconnectInitial, rng), controlReconnectInitial
	}
	if sessionDuration > stableSessionThreshold {
		backoff = controlReconnectInitial
	}
	return jitterControlReconnect(backoff, rng), min(backoff*2, controlReconnectMax)
}

func jitterControlReconnect(backoff time.Duration, rng *rand.Rand) time.Duration {
	return min(backoff+time.Duration(rng.Int63n(int64(backoff/2)+1)), controlReconnectMax)
}

func isNotActiveControlError(err error) bool {
	if connect.CodeOf(err) != connect.CodeUnavailable {
		return false
	}
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		return false
	}
	for _, detail := range connectErr.Details() {
		value, valueErr := detail.Value()
		if valueErr != nil {
			continue
		}
		fleetDetails, ok := value.(*commonpb.FleetErrorDetails)
		if ok && fleetDetails.GetCommon() == commonpb.FleetErrorCode_FLEET_ERROR_CODE_NOT_ACTIVE {
			return true
		}
	}
	return false
}

func (r *RunCmd) runControlSession(ctx context.Context, logger *slog.Logger, client gatewayClient, st *bootstrap.State) error {
	r.initControlConcurrency()
	credentialCtx, endSession := r.beginControlSession(ctx, st)
	defer endSession()
	streamCtx, cancelStream := context.WithCancelCause(credentialCtx)
	defer cancelStream(context.Canceled)
	handshakeTimer := time.AfterFunc(controlHandshakeTimeout, func() {
		cancelStream(errControlHandshakeTimeout)
	})
	defer handshakeTimer.Stop()
	stream := client.ControlStream(streamCtx)
	// stream.Receive parks in http2.pipe on a sync.Cond ctx can't unblock;
	// the watcher below closes the stream so Ctrl+C returns. Defers run
	// LIFO: close(done) fires first so the watcher exits quietly on normal
	// return.
	defer func() { _ = stream.CloseRequest(); _ = stream.CloseResponse() }()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-streamCtx.Done():
			_ = stream.CloseRequest()
			_ = stream.CloseResponse()
		case <-done:
		}
	}()

	config, err := r.effectiveDiscoveryConfig()
	if err != nil {
		return fmt.Errorf("discovery configuration: %w", err)
	}
	caps := r.probeCT1Capabilities(streamCtx, time.Second)
	if err := stream.Send(&pb.ControlStreamRequest{Kind: &pb.ControlStreamRequest_Hello{Hello: &pb.ControlHello{
		MaxCommandProtocolVersion: latestCommandProtocolVersion,
		DiscoveryConfig:           config,
		SupportsCt1FanReversal:    caps[sdk.CapabilityFanReversal],
	}}}); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		if cause := context.Cause(streamCtx); cause != nil {
			return fmt.Errorf("control session ended while sending hello: %w", cause)
		}
		return fmt.Errorf("send hello: %w", err)
	}
	first, err := stream.Receive()
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		if cause := context.Cause(streamCtx); cause != nil {
			return fmt.Errorf("control session ended while awaiting acceptance: %w", cause)
		}
		return fmt.Errorf("await accepted: %w", err)
	}
	if first.GetAccepted() == nil {
		return fmt.Errorf("first server message was not Accepted")
	}
	handshakeTimer.Stop()
	logger.Info("control stream opened",
		"shared_command_limit", commandPoolSize,
		"deferrable_read_limit", deferrableReadCommandPoolSize,
		"reserved_general_slots", fleetnodecontrol.ReservedGeneralCommandSlotsPerFleetNode,
	)

	// sessionCtx so a dropped stream cancels the in-flight scan immediately;
	// without it the agent would burn up to commandTimeout finishing an old
	// scan before opening a new session.
	sessionCtx, cancelSession := context.WithCancel(admissionctx.WithProcessLifetime(streamCtx, ctx))

	// Serialize all sends on the bidi: the worker's completion ack and the
	// receive loop's busy ack would otherwise race on stream.Send.
	sender := &lockedAcker{inner: stream}
	r.fanReplies.connect(sender, first.GetAccepted().GetPendingFanReversalIds())
	if caps == nil {
		go r.retryCT1Capabilities(sessionCtx, sender, logger)
	}
	defer func() {
		cancelSession()
		sender.Close()
		r.fanReplies.disconnect(sender)
	}()

	// Servers that predate keepalive leave the interval unset.
	var received chan struct{}
	if keepalive := first.GetAccepted().GetKeepaliveInterval().AsDuration(); keepalive > 0 {
		received = make(chan struct{}, 1)
		runControlKeepalive(sessionCtx, sender, received, max(keepalive, minControlKeepaliveInterval), cancelStream)
	}

	// Process-wide lanes owned by RunCmd:
	//   - discovery and pairing are heavy, report-bearing scans that share an
	//     exclusive slot, so a second concurrent scan is rejected BUSY rather than
	//     doubling the load.
	//   - ordinary commands share a broader pool, so they run concurrently and a
	//     long discovery never head-of-line-blocks them. Selected deferrable reads
	//     also draw from a smaller pool so they cannot consume every ordinary slot.
	// Both are non-blocking acquires: parking the receive loop would hide stream
	// drops behind in-flight work, so at capacity we ack BUSY.
	for {
		msg, err := stream.Receive()
		if err != nil {
			// Parent cancellation is daemon shutdown. Credential rotation or expiry
			// retires only this stream so the reconnect loop can open a replacement.
			if ctx.Err() != nil {
				return nil
			}
			if cause := context.Cause(streamCtx); cause != nil {
				return fmt.Errorf("control session ended: %w", cause)
			}
			if errors.Is(err, io.EOF) {
				return fmt.Errorf("control stream closed by server: %w", err)
			}
			return fmt.Errorf("recv: %w", err)
		}
		select {
		case received <- struct{}{}:
		default:
		}
		if cancel := msg.GetCancel(); cancel != nil {
			r.controlCancels.cancel(cancel.GetCommandId())
			continue
		}
		cmd := msg.GetCommand()
		if cmd == nil {
			continue
		}
		// Decode the envelope once here so we can pick a lane and handleCommand
		// need not re-parse the payload. A malformed payload is not report-bearing:
		// it takes the pool lane and handleCommand acks it BAD_REQUEST.
		env, parseErr := decodeAgentCommand(cmd.GetPayload())
		admissionClass, commandKind := fleetnodecontrol.AdmissionForCommand(env)
		var replyTo acker = sender
		if env.GetMinerCommand().GetRunDryCoolerFanReversal() != nil {
			replyTo = &r.fanReplies
		}
		releaseSlot, rejectReason, acquired := r.tryAcquireControlCommandSlotDetailed(admissionClass)
		if acquired {
			// Registered before the worker starts, so a cancel that follows the
			// command on the stream always finds it.
			workerCtx, forget := r.controlCancels.track(sessionCtx, cmd.GetCommandId(), fleetnodecontrol.CommandCancellable(env))
			r.controlWorkers.Add(1)
			// All loop-scoped values the handler needs are passed as arguments so each
			// goroutine releases exactly the permits acquired for that command class.
			go func(workerCtx context.Context, forget func(), c *pb.ControlCommand, e *pb.AgentCommand, pErr error, release func(), class controlCommandAdmissionClass, kind string) {
				defer r.controlWorkers.Done()
				defer forget()
				started := time.Now()
				r.operationMetrics.Started(sessionCtx, kind, string(class))
				workerAcker := &observedAcker{inner: replyTo}
				commandCtx, commandSpan := startFleetNodeCommandSpan(workerCtx, st.FleetNodeID, c, kind, class)
				defer commandSpan.End()
				defer func() {
					recordFleetNodeCommandResult(commandSpan, workerAcker.ack, workerAcker.sendErr)
					r.operationMetrics.Finished(sessionCtx, kind, string(class), nodeOperationResult(workerAcker.ack, workerAcker.sendErr), time.Since(started))
					release()
					sharedActive, deferrableActive, exclusiveActive := r.controlSlotOccupancy()
					attrs := []any{
						"command_id", c.GetCommandId(),
						"command_kind", kind,
						"admission_class", class,
						"duration_ms", time.Since(started).Milliseconds(),
						"shared_active", sharedActive,
						"deferrable_read_active", deferrableActive,
						"exclusive_active", exclusiveActive,
					}
					if workerAcker.ack != nil {
						attrs = append(attrs,
							"ack_code", workerAcker.ack.GetCode(),
							"ack_succeeded", workerAcker.ack.GetSucceeded(),
							"ack_send_failed", workerAcker.sendErr != nil,
						)
					}
					logger.Debug("control command completed", attrs...)
				}()
				r.handleCommand(commandCtx, client, workerAcker, c, e, pErr, logger)
			}(workerCtx, forget, cmd, env, parseErr, releaseSlot, admissionClass, commandKind)
		} else {
			sharedActive, deferrableActive, exclusiveActive := r.controlSlotOccupancy()
			logger.Warn("agent at capacity; rejecting command",
				"command_id", cmd.GetCommandId(),
				"command_kind", commandKind,
				"admission_class", admissionClass,
				"rejection_reason", rejectReason,
				"shared_active", sharedActive,
				"deferrable_read_active", deferrableActive,
				"exclusive_active", exclusiveActive,
			)
			_, commandSpan := startFleetNodeCommandSpan(sessionCtx, st.FleetNodeID, cmd, commandKind, admissionClass)
			workerAcker := &observedAcker{inner: replyTo}
			r.operationMetrics.Started(sessionCtx, commandKind, string(admissionClass))
			r.sendAck(workerAcker, cmd.GetCommandId(), pb.AckCode_ACK_CODE_BUSY, "agent at concurrency limit; retry shortly", logger)
			r.operationMetrics.Finished(sessionCtx, commandKind, string(admissionClass), nodeOperationResult(workerAcker.ack, workerAcker.sendErr), 0)
			recordFleetNodeCommandResult(commandSpan, workerAcker.ack, workerAcker.sendErr)
			commandSpan.End()
		}
	}
}

// Keep the control stream responsive while a slow plugin starts. A failed
// probe must not disable fan reversal for the lifetime of the connection.
func (r *RunCmd) retryCT1Capabilities(ctx context.Context, sender acker, logger *slog.Logger) {
	for delay := time.Second; ; delay = min(2*delay, time.Minute) {
		caps := r.probeCT1Capabilities(ctx, minerCommandTimeout)
		if caps != nil {
			if caps[sdk.CapabilityFanReversal] {
				ping := &pb.ControlPing{SupportsCt1FanReversal: true}
				if err := sender.Send(&pb.ControlStreamRequest{Kind: &pb.ControlStreamRequest_Ping{Ping: ping}}); err != nil && ctx.Err() == nil {
					logger.Warn("could not report CT1 fan reversal support", "error", err)
				}
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// runControlKeepalive pings fleetd every interval and retires the stream after
// fleetnodecontrol.KeepaliveMisses intervals with no server message, so a
// half-open connection reconnects in seconds rather than at a TCP timeout.
// The watchdog has its own goroutine so a ping blocked on a dead connection
// cannot delay it.
func runControlKeepalive(ctx context.Context, sender acker, received <-chan struct{}, interval time.Duration, cancelStream context.CancelCauseFunc) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		ping := &pb.ControlStreamRequest{Kind: &pb.ControlStreamRequest_Ping{Ping: &pb.ControlPing{}}}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if sender.Send(ping) != nil {
					return
				}
			}
		}
	}()
	go func() {
		deadline := fleetnodecontrol.KeepaliveMisses * interval
		timer := time.NewTimer(deadline)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-received:
				timer.Reset(deadline)
			case <-timer.C:
				cancelStream(errControlStreamSilent)
				return
			}
		}
	}()
}

func (r *RunCmd) beginControlSession(parent context.Context, st *bootstrap.State) (context.Context, func()) {
	r.stateMu.Lock()
	expiresAt := st.SessionExpiresAt

	deadlineCtx := parent
	cancelDeadline := func() {}
	if !expiresAt.IsZero() {
		deadlineCtx, cancelDeadline = context.WithDeadlineCause(parent, expiresAt, errControlSessionExpired)
	}
	sessionCtx, cancelSession := context.WithCancelCause(deadlineCtx)
	r.controlSessionCancel = cancelSession
	r.stateMu.Unlock()

	return sessionCtx, func() {
		cancelSession(context.Canceled)
		cancelDeadline()
		r.stateMu.Lock()
		r.controlSessionCancel = nil
		r.stateMu.Unlock()
	}
}

// decodeAgentCommand unmarshals the ControlCommand.payload envelope. The receive loop
// decodes once and hands the result to handleCommand so the payload is parsed a single
// time. Discovery and pairing are the heavy, report-bearing commands that take the
// exclusive single-flight slot; everything else, including a
// malformed payload, takes the per-miner command pool and is acked by handleCommand.
func decodeAgentCommand(payload []byte) (*pb.AgentCommand, error) {
	env := &pb.AgentCommand{}
	if err := proto.Unmarshal(payload, env); err != nil {
		return nil, fmt.Errorf("decode server-to-node command envelope: %w", err)
	}
	if env.SessionScope != nil {
		if err := protovalidate.Validate(env); err != nil {
			return nil, fmt.Errorf("validate scoped server-to-node command envelope: %w", err)
		}
	}
	return env, nil
}

func (r *RunCmd) tryAcquireControlCommandSlot(admissionClass controlCommandAdmissionClass) (func(), bool) {
	release, _, acquired := r.tryAcquireControlCommandSlotDetailed(admissionClass)
	return release, acquired
}

func (r *RunCmd) tryAcquireControlCommandSlotDetailed(admissionClass controlCommandAdmissionClass) (func(), controlAdmissionRejectReason, bool) {
	if admissionClass == controlCommandAdmissionExclusive {
		if !tryAcquireControlSlot(r.controlDiscoverySlot) {
			return nil, controlAdmissionRejectExclusive, false
		}
		return func() { <-r.controlDiscoverySlot }, "", true
	}
	if admissionClass.UsesNonReservedSlots() {
		if !tryAcquireControlSlot(r.controlDeferrableReadSlots) {
			return nil, controlAdmissionRejectDeferrable, false
		}
		if !tryAcquireControlSlot(r.controlCommandSlots) {
			<-r.controlDeferrableReadSlots
			return nil, controlAdmissionRejectShared, false
		}
		return func() {
			<-r.controlCommandSlots
			<-r.controlDeferrableReadSlots
		}, "", true
	}
	if !tryAcquireControlSlot(r.controlCommandSlots) {
		return nil, controlAdmissionRejectShared, false
	}
	return func() { <-r.controlCommandSlots }, "", true
}

func (r *RunCmd) controlSlotOccupancy() (shared, deferrable, exclusive int) {
	return len(r.controlCommandSlots), len(r.controlDeferrableReadSlots), len(r.controlDiscoverySlot)
}

func tryAcquireControlSlot(slot chan struct{}) bool {
	select {
	case slot <- struct{}{}:
		return true
	default:
		return false
	}
}

func (r *RunCmd) handleCommand(ctx context.Context, client gatewayClient, stream acker, cmd *pb.ControlCommand, env *pb.AgentCommand, parseErr error, logger *slog.Logger) {
	commandID := cmd.GetCommandId()
	// Drop silently if command_id is itself unsafe to echo in an ack; the
	// gateway would reject the ack and close the stream. Server retries.
	if vErr := protovalidate.Validate(cmd); vErr != nil {
		if commandID == "" || len(commandID) > 128 {
			logger.Warn("dropping inbound ControlCommand: command_id violates proto contract, cannot ack safely", "err", vErr)
			return
		}
		r.sendAck(stream, commandID, pb.AckCode_ACK_CODE_BAD_REQUEST, fmt.Sprintf("invalid ControlCommand: %v", vErr), logger)
		return
	}
	logger.Debug("control command received", "command_id", commandID, "payload_bytes", len(cmd.GetPayload()))

	if parseErr != nil {
		outcome := sdk.NewWriteEvidence(sdk.WriteNotDispatched, sdk.WriteStageValidation, sdk.WriteReasonInvalidRequest)
		r.sendAckWithWriteEvidence(stream, commandID, pb.AckCode_ACK_CODE_BAD_REQUEST, parseErr.Error(), nil, outcome, logger)
		return
	}
	switch k := env.GetCommand().(type) {
	case *pb.AgentCommand_Discover:
		r.handleDiscover(ctx, client, stream, commandID, k.Discover, logger)
	case *pb.AgentCommand_MinerWeb:
		r.handleMinerWeb(ctx, stream, commandID, k.MinerWeb, logger)
	case *pb.AgentCommand_MinerCommand:
		r.handleMinerCommand(ctx, client, stream, commandID, k.MinerCommand, env.GetSessionScope(), logger)
	case *pb.AgentCommand_Pair:
		r.handlePairCommand(ctx, client, stream, commandID, k.Pair, logger)
	case *pb.AgentCommand_Telemetry:
		r.handleTelemetryCommand(ctx, stream, commandID, k.Telemetry, env.GetSessionScope(), logger)
	case *pb.AgentCommand_RecoverMinerEndpoints:
		r.handleRecoverMinerEndpoints(ctx, stream, commandID, k.RecoverMinerEndpoints, logger)
	case *pb.AgentCommand_ExportCredentialKey:
		r.handleExportCredentialKey(stream, commandID, k.ExportCredentialKey, logger)
	case *pb.AgentCommand_InstallCredentialKey:
		r.handleInstallCredentialKey(stream, commandID, k.InstallCredentialKey, logger)
	default:
		if len(env.ProtoReflect().GetUnknown()) > 0 {
			r.sendAck(stream, commandID, pb.AckCode_ACK_CODE_UNIMPLEMENTED, "server-to-node command type is not supported", logger)
			return
		}
		r.sendAck(stream, commandID, pb.AckCode_ACK_CODE_BAD_REQUEST, "server-to-node command envelope has no recognized command type", logger)
	}
}

// handleDiscover scans the local network for the requested targets, streams the
// discovered devices back via ReportDiscoveredDevices, and acks OK/PARTIAL/failure.
func (r *RunCmd) handleDiscover(ctx context.Context, client gatewayClient, stream acker, commandID string, req *pairingpb.DiscoverRequest, logger *slog.Logger) {
	cmdCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	reports, truncated, scanErr := r.discoverForCommand(cmdCtx, req, logger)
	// Completed identification survives a late scan failure or deadline. Upload
	// on the live parent context, with one budget for the whole final phase.
	if err := r.streamReports(ctx, client, commandID, reports, logger); err != nil {
		r.sendAck(stream, commandID, pb.AckCode_ACK_CODE_REPORT_FAILED, err.Error(), logger)
		return
	}
	if scanErr != nil && !errors.Is(scanErr, context.DeadlineExceeded) && !errors.Is(scanErr, context.Canceled) {
		code := pb.AckCode_ACK_CODE_SCAN_FAILED
		var ce *commandError
		if errors.As(scanErr, &ce) {
			code = ce.code
		}
		r.sendAck(stream, commandID, code, scanErr.Error(), logger)
		return
	}
	// Two PARTIAL sources: cmdCtx deadline (commandTimeout) or fanOutProbes
	// supervisor (a probe ignored ctx). Either way reports already uploaded.
	if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) || errors.Is(scanErr, context.DeadlineExceeded) {
		message := fmt.Sprintf("scan exceeded command deadline (%s); %d partial report(s) uploaded", commandTimeout, len(reports))
		if req.GetNetworkScan() != nil {
			message += ". Retry to check other addresses, or narrow the range."
		}
		r.sendAck(stream, commandID, pb.AckCode_ACK_CODE_PARTIAL, message, logger)
		return
	}
	if truncated {
		r.sendAck(stream, commandID, pb.AckCode_ACK_CODE_PARTIAL, fmt.Sprintf("probe supervisor budget exceeded; %d report(s) uploaded, some endpoints not probed", len(reports)), logger)
		return
	}
	if errors.Is(scanErr, context.Canceled) {
		r.sendAck(stream, commandID, pb.AckCode_ACK_CODE_PARTIAL, fmt.Sprintf("scan canceled; %d report(s) uploaded", len(reports)), logger)
		return
	}
	r.sendAck(stream, commandID, pb.AckCode_ACK_CODE_OK, "", logger)
}

func (r *RunCmd) discoverForCommand(ctx context.Context, req *pairingpb.DiscoverRequest, logger *slog.Logger) ([]*pb.DiscoveredDeviceReport, bool, error) {
	if req.GetMode() == nil {
		return nil, false, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "discover request mode is required")
	}
	switch m := req.GetMode().(type) {
	case *pairingpb.DiscoverRequest_IpList:
		ips := m.IpList.GetIpAddresses()
		if len(ips) == 0 {
			return nil, false, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "ip_addresses must be non-empty")
		}
		if len(ips) > maxIPsPerCommand {
			return nil, false, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "too many ip_addresses: %d exceeds the limit of %d", len(ips), maxIPsPerCommand)
		}
		ports, err := r.resolveAndValidatePorts(ctx, m.IpList.GetPorts())
		if err != nil {
			return nil, false, err
		}
		normalized := make([]netip.Addr, 0, len(ips))
		seen := make(map[netip.Addr]struct{}, len(ips))
		var resolutionErr error
		for _, raw := range ips {
			addr, err := netscan.ResolveAddr(ctx, raw, r.resolver, true)
			if err != nil {
				if ctx.Err() != nil {
					return nil, false, fmt.Errorf("resolve IP list: %w", ctx.Err())
				}
				if resolutionErr == nil && isDNSResolutionError(err) {
					resolutionErr = err
				}
				logger.Debug("skipping ipList entry", "input", raw, "err", err)
				continue
			}
			if _, duplicate := seen[addr]; !duplicate {
				seen[addr] = struct{}{}
				normalized = append(normalized, addr)
			}
		}
		if len(normalized) == 0 {
			if resolutionErr != nil {
				return nil, false, cmdErr(pb.AckCode_ACK_CODE_SCAN_FAILED, "%s", resolutionErr)
			}
			return nil, false, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "no usable ip_addresses after normalization (non-private addresses, scoped/link-local IPv6, and unresolvable hostnames are skipped)")
		}
		targets, scopeErr := r.scopedDiscoveryTargets(slices.Values(normalized))
		if scopeErr != nil {
			return nil, false, scopeErr
		}
		reports, truncated, probeErr := r.probeTargets(ctx, targets, ports, logger)
		if resolutionErr != nil && !errors.Is(ctx.Err(), context.Canceled) {
			return reports, truncated, cmdErr(pb.AckCode_ACK_CODE_SCAN_FAILED, "%s", resolutionErr)
		}
		return reports, truncated, probeErr
	case *pairingpb.DiscoverRequest_IpRange:
		ports, err := r.resolveAndValidatePorts(ctx, m.IpRange.GetPorts())
		if err != nil {
			return nil, false, err
		}
		target, err := netscan.Range(m.IpRange.GetStartIp(), m.IpRange.GetEndIp())
		if err != nil {
			return nil, false, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "%s", err)
		}
		if target.Count() > maxIPsPerCommand {
			return nil, false, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "ip range expands to %d addresses, exceeds the limit of %d", target.Count(), maxIPsPerCommand)
		}
		targets, scopeErr := r.scopedDiscoveryTargets(target.Addresses())
		if scopeErr != nil {
			return nil, false, scopeErr
		}
		return r.probeTargets(ctx, targets, ports, logger)
	case *pairingpb.DiscoverRequest_NetworkScan:
		ports, err := r.resolveAndValidatePorts(ctx, m.NetworkScan.GetPorts())
		if err != nil {
			return nil, false, err
		}
		targets, err := r.networkScanTargets(ctx, m.NetworkScan)
		if err != nil {
			return nil, false, err
		}
		targets, err = r.scopedDiscoveryTargets(targets)
		if err != nil {
			return nil, false, err
		}
		return r.scanAndProbe(ctx, targets, ports, logger)
	case *pairingpb.DiscoverRequest_Mdns:
		return nil, false, cmdErr(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "mdns mode is not supported on the fleet node agent")
	default:
		return nil, false, cmdErr(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "agent does not support requested discover mode")
	}
}

func (r *RunCmd) resolveAndValidatePorts(ctx context.Context, supplied []string) ([]uint16, error) {
	var defaults []string
	if len(supplied) == 0 {
		defaults = r.discoverer.DefaultDiscoveryPorts(ctx)
	}
	ports, err := netscan.Ports(supplied, defaults)
	if err != nil {
		return nil, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "%s", err)
	}
	return ports, nil
}

// Returns (reports, truncated). Supervisor caps wg.Wait at perProbeTimeout*2
// so a plugin Probe that ignores ctx can't pin the agent; truncated=true
// lets the caller ack PARTIAL.
func fanOutProbes(ctx context.Context, endpoints iter.Seq[endpoint], concurrency int, probe func(context.Context, string, string) (*pb.DiscoveredDeviceReport, error), logger *slog.Logger) ([]*pb.DiscoveredDeviceReport, bool) {
	return fanOutEndpointWork(ctx, endpoints, concurrency, "probe", logger, func(probeCtx context.Context, e endpoint) (*pb.DiscoveredDeviceReport, bool) {
		report, err := probe(probeCtx, e.ip, e.port)
		if err != nil {
			logger.Debug("probe failed", "ip", e.ip, "port", e.port, "err", err)
			return nil, false
		}
		if report == nil || report.GetDeviceIdentifier() == "" {
			return nil, false
		}
		// Plugins can return any IpAddress/Port in their DiscoveredDevice;
		// a buggy or hostile plugin would otherwise let us upload a
		// spoofed endpoint and poison the server's discovery state.
		// Override with what we actually probed before validating.
		report.IpAddress = e.ip
		if report.DeviceClass != commonpb.DeviceClass_DEVICE_CLASS_CONTAINER || report.RpcPort <= 0 || strconv.Itoa(int(report.RpcPort)) != e.port {
			report.Port = e.port
			report.RpcPort = 0
			report.RpcTls = false
		}
		// One device that violates the gateway's buf-validate rules
		// (oversized model string, wrong url_scheme, etc.) would fail
		// the whole ReportDiscoveredDevices batch server-side and lose
		// every other device in it. Validate per-device here and drop
		// the bad one instead.
		if vErr := protovalidate.Validate(report); vErr != nil {
			logger.Warn("dropping device report that fails gateway validation",
				"ip", e.ip, "port", e.port,
				"device_id", report.GetDeviceIdentifier(),
				"err", vErr)
			return nil, false
		}
		return report, true
	})
}

func fanOutEndpointWork[E, T any](ctx context.Context, endpoints iter.Seq[E], concurrency int, noun string, logger *slog.Logger, work func(context.Context, E) (T, bool)) ([]T, bool) {
	var (
		mu      sync.Mutex
		results []T
		wg      sync.WaitGroup
	)
	sem := make(chan struct{}, concurrency)
	for e := range endpoints {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			out, _ := waitSupervisor(&wg, &mu, &results, perProbeTimeout*2, noun, logger)
			return out, true
		}
		wg.Add(1)
		go func(e E) {
			defer wg.Done()
			defer func() { <-sem }()
			probeCtx, cancel := context.WithTimeout(ctx, perProbeTimeout)
			defer cancel()
			result, ok := work(probeCtx, e)
			if !ok {
				return
			}
			mu.Lock()
			results = append(results, result)
			mu.Unlock()
		}(e)
	}
	return waitSupervisor(&wg, &mu, &results, perProbeTimeout*2, noun, logger)
}

// waitSupervisor caps wg.Wait at maxWait so a plugin call that ignores ctx can't
// pin the agent; truncated=true lets the caller ack PARTIAL. noun names the work
// for the budget-exceeded log line. Shared by the discovery and pair fan-outs.
func waitSupervisor[T any](wg *sync.WaitGroup, mu *sync.Mutex, results *[]T, maxWait time.Duration, noun string, logger *slog.Logger) ([]T, bool) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	truncated := false
	select {
	case <-done:
	case <-timer.C:
		truncated = true
		logger.Warn(noun+" wait exceeded supervisor budget; returning partial batch", "max_wait", maxWait.String())
	}
	mu.Lock()
	defer mu.Unlock()
	out := make([]T, len(*results))
	copy(out, *results)
	return out, truncated
}

func (r *RunCmd) streamReports(ctx context.Context, client gatewayClient, commandID string, reports []*pb.DiscoveredDeviceReport, logger *slog.Logger) error {
	callCtx, cancel := context.WithTimeout(ctx, discoveryReportTimeout)
	defer cancel()
	for chunk := range slices.Chunk(reports, maxDevicesPerReport) {
		_, err := client.ReportDiscoveredDevices(callCtx, connect.NewRequest(&pb.ReportDiscoveredDevicesRequest{
			CommandId: commandID,
			Devices:   chunk,
		}))
		if err != nil {
			logger.Error("report failed", "command_id", commandID, "err", err)
			return fmt.Errorf("report devices: %w", err)
		}
		logger.Info("report accepted", "command_id", commandID, "batch_size", len(chunk))
	}
	return nil
}

func (r *RunCmd) sendAck(stream acker, commandID string, code pb.AckCode, errMsg string, logger *slog.Logger) {
	r.sendAckWithPayload(stream, commandID, code, errMsg, nil, logger)
}

func (r *RunCmd) sendAckWithPayload(stream acker, commandID string, code pb.AckCode, errMsg string, payload []byte, logger *slog.Logger) {
	r.sendAckWithWriteEvidence(stream, commandID, code, errMsg, payload, nil, logger)
}

func (r *RunCmd) sendAckWithWriteEvidence(stream acker, commandID string, code pb.AckCode, errMsg string, payload []byte, evidence *errdetails.ErrorInfo, logger *slog.Logger) {
	r.sendControlAck(stream, &pb.ControlAck{
		CommandId:    commandID,
		ErrorMessage: errMsg,
		Code:         code,
		Payload:      payload,
		WriteOutcome: nodeWriteOutcome(evidence),
	}, logger)
}

func (r *RunCmd) sendControlAck(stream acker, ack *pb.ControlAck, logger *slog.Logger) {
	if len(ack.Payload) > maxAckPayloadBytes {
		originalBytes := len(ack.Payload)
		ack.Payload = nil
		if ack.Code == pb.AckCode_ACK_CODE_OK {
			ack.Code = pb.AckCode_ACK_CODE_INTERNAL
			ack.ErrorMessage = fmt.Sprintf("ack payload too large: %d bytes exceeds %d byte limit", originalBytes, maxAckPayloadBytes)
		} else if ack.ErrorMessage == "" {
			ack.ErrorMessage = fmt.Sprintf("ack payload too large: %d bytes exceeds %d byte limit", originalBytes, maxAckPayloadBytes)
		}
		logger.Warn("dropping oversized ack payload", "command_id", ack.CommandId, "payload_bytes", originalBytes, "max_payload_bytes", maxAckPayloadBytes)
	}
	ack.Succeeded = ack.Code == pb.AckCode_ACK_CODE_OK
	ack.ErrorMessage = truncateUTF8(ack.ErrorMessage, maxAckErrorMessageBytes)
	if err := stream.Send(&pb.ControlStreamRequest{Kind: &pb.ControlStreamRequest_Ack{Ack: ack}}); err != nil && !errors.Is(err, errControlSenderClosed) {
		logger.Warn("send ack failed", "command_id", ack.CommandId, "err", err)
	}
}

type pluginDiscoverer struct {
	multi *plugins.MultiTypeDiscoverer
	svc   *plugins.Service
	// fleetNodeID is folded into synthesized auto: identifiers (see synthesizeIdentifier).
	fleetNodeID int64
}

// newPluginComponents builds the discoverer, pairer, and telemetry fetcher over one shared manager
// so the node loads plugins only once. Cleanup cancels deviceHandles' retries with the plugins.
func newPluginComponents(parent context.Context, pluginsDir string, fleetNodeID int64, credentials *credentialCodec, deviceHandles *deviceHandlePool) (*pluginDiscoverer, *pluginPairer, *pluginTelemetryFetcher, func(), error) {
	if deviceHandles == nil {
		return nil, nil, nil, func() {}, errors.New("device handle pool is required")
	}
	manager := plugins.NewManager(&plugins.Config{
		Enabled:                    true,
		PluginsDir:                 pluginsDir,
		MaxStartupTimeSeconds:      30,
		ShutdownTimeoutSeconds:     10,
		ShutdownGracePeriodSeconds: 5,
		LogLevel:                   "info",
	})
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	if err := manager.LoadPlugins(ctx); err != nil {
		// LoadPlugins can leave partial subprocesses on error; reap them so
		// the agent doesn't exit with orphans behind it.
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = manager.Shutdown(shutdownCtx)
		shutdownCancel()
		return nil, nil, nil, func() {}, fmt.Errorf("load plugins: %w", err)
	}
	// Parent ctx is typically already cancelled by a signal when cleanup
	// runs; use a fresh background ctx bounded by the same 10s budget.
	cleanup := func() {
		deviceHandles.shutdown()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		_ = manager.Shutdown(shutdownCtx)
	}
	prr := newPluginPairer(manager, credentials)
	tf, err := newPluginTelemetryFetcher(manager, credentials, deviceHandles)
	if err != nil {
		cleanup()
		return nil, nil, nil, func() {}, fmt.Errorf("init telemetry fetcher: %w", err)
	}
	disc := &pluginDiscoverer{
		multi:       plugins.NewMultiTypeDiscoverer(manager),
		svc:         plugins.NewService(manager),
		fleetNodeID: fleetNodeID,
	}
	return disc, prr, tf, cleanup, nil
}

func (p *pluginDiscoverer) Probe(ctx context.Context, ipAddress, port string) (*pb.DiscoveredDeviceReport, error) {
	dev, err := p.multi.Discover(ctx, ipAddress, port)
	if err != nil {
		return nil, err
	}
	if dev == nil {
		return nil, nil
	}
	return reportFromDiscovered(dev, ipAddress, port, p.fleetNodeID), nil
}

func (p *pluginDiscoverer) ProbeRecovery(ctx context.Context, ipAddress, port string) (stableidentity.Identity, string, string, error) {
	dev, err := p.multi.Discover(ctx, ipAddress, port)
	if err != nil {
		return stableidentity.Identity{}, "", "", err
	}
	if dev == nil {
		return stableidentity.Identity{}, "", "", nil
	}
	return stableidentity.New(dev.GetSerialNumber(), dev.GetMacAddress()), dev.GetUrlScheme(), dev.GetDriverName(), nil
}

func (p *pluginDiscoverer) DefaultDiscoveryPorts(ctx context.Context) []string {
	return p.svc.GetDefaultDiscoveryPorts(ctx)
}

// SDK drivers often leave DeviceIdentifier empty; the agent has no DB so it
// synthesizes a stable identifier. ip/port are the trusted probed endpoint
// (what fanOutProbes also stamps onto the report). A CT1 RPC probe keeps its
// separate web port only when the reported RPC port matches the scanned port.
func reportFromDiscovered(dev *discoverymodels.DiscoveredDevice, ip, port string, fleetNodeID int64) *pb.DiscoveredDeviceReport {
	webPort := port
	if dev.GetDeviceClass() == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER && dev.GetRpcPort() > 0 && strconv.Itoa(int(dev.GetRpcPort())) == port {
		webPort = dev.GetPort()
	}
	deviceID := dev.GetDeviceIdentifier()
	if deviceID == "" {
		deviceID = synthesizeIdentifier(dev, ip, port, fleetNodeID)
	}
	return &pb.DiscoveredDeviceReport{
		DeviceIdentifier: deviceID,
		IpAddress:        ip,
		Port:             webPort,
		UrlScheme:        dev.GetUrlScheme(),
		RpcPort:          dev.GetRpcPort(),
		RpcTls:           dev.GetRpcTls(),
		Endpoints:        dev.GetEndpoints(),
		DriverName:       dev.GetDriverName(),
		Model:            truncateUTF8(dev.GetModel(), maxPairIdentityBytes),
		DeviceClass:      dev.GetDeviceClass(),
		Manufacturer:     truncateUTF8(dev.GetManufacturer(), maxPairIdentityBytes),
		FirmwareVersion:  truncateUTF8(dev.GetFirmwareVersion(), maxTelemetryFirmwareVersionBytes),
	}
}

// synthesizeIdentifier derives a stable identifier for a device the driver left
// unidentified. MAC/serial are preferred; absent both, it hashes the fleet node
// id + probed endpoint + type, so the same device re-keys identically across
// scans while distinct endpoints stay distinct (no duplicate rows, no
// server-side reconciliation). The fleet node id is in the hash so two nodes on
// overlapping RFC1918 space don't mint the same auto: key for distinct miners.
func synthesizeIdentifier(dev *discoverymodels.DiscoveredDevice, ip, port string, fleetNodeID int64) string {
	if identifier, err := deviceendpoints.NodeIdentifier(fleetNodeID, dev.DriverName, dev.Endpoints); err == nil && identifier != "" {
		return identifier
	}

	if dev.GetDeviceClass() == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER {
		// Without a plugin-defined endpoint group, retain the legacy container
		// identifier scoped to its scanned address.
		node := strconv.FormatInt(fleetNodeID, 10)
		sum := sha256.Sum256([]byte(strings.Join([]string{node, ip, dev.GetDriverName(), dev.GetModel()}, "\x00")))
		return "container:" + hex.EncodeToString(sum[:8])
	}
	if mac := dev.GetMacAddress(); mac != "" {
		return "mac:" + mac
	}
	if serial := dev.GetSerialNumber(); serial != "" {
		return "serial:" + serial
	}
	node := strconv.FormatInt(fleetNodeID, 10)
	sum := sha256.Sum256([]byte(strings.Join([]string{node, ip, port, dev.GetDriverName(), dev.GetModel()}, "\x00")))
	return "auto:" + hex.EncodeToString(sum[:8])
}

func nodeWriteOutcome(evidence *errdetails.ErrorInfo) *pb.DeviceWriteOutcome {
	if evidence == nil {
		return nil
	}
	return &pb.DeviceWriteOutcome{Outcome: evidence.Reason, Stage: evidence.Metadata["stage"], Reason: evidence.Metadata["reason"]}
}

// latestCommandProtocolVersion is the newest command protocol this node build
// knows. The node handles every action the generated gateway contract
// defines, so the hello advertises the newest enum value instead of a literal
// that each new protocol version would have to bump by hand.
var latestCommandProtocolVersion = func() pb.CommandProtocolVersion {
	var latest pb.CommandProtocolVersion
	for version := range pb.CommandProtocolVersion_name {
		latest = max(latest, pb.CommandProtocolVersion(version))
	}
	return latest
}()
