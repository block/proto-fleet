/*
Package control is the in-memory registry of active ControlStream connections.
Single-instance fleetd only; HA would need a distributed queue.

# Mental model

Goroutines meet at one connection (fields guarded by Registry.mu) and hand off
through channels; neither touches the other's goroutine:

	agent ControlStream    ── Register()     ─►  *Stream   (fleetnode/gateway)
	operator Discover RPC  ── Send()         ─►  *Session  (fleetnode/admin)
	command worker         ── SendCommand()  ─►  blocks for the terminal ack

	connection
	  outgoing  ──►  commands to the agent       (buffered, never closed)
	  done      ──►  disconnect, wakes everyone  (closed once on evict)
	  cmds      ─►  command_id → inflightCommand (many concurrent)
	         events  ◄──  batches + terminal ack  (report-bearing; buffered, never closed)
	         ack     ◄──  the terminal ack        (ack-only; cap 1, never closed)
	         done    ──►  command end             (closed once)

A command is one of two shapes, told apart by which result channel it carries:
  - report-bearing (discovery, and the pairing effort's pair): streams device
    batches plus a terminal ack on `events`, and admits reports against
    `scope`/`reported` quota.
  - ack-only (per-miner command): just the terminal ack on `ack`; no reports.

Invariant: data channels (outgoing, events, ack) are never closed, only GC'd; done
channels are closed once, by their owner (teardown closes connection.done + every
cmd.done; Session.Close / SendCommand free their own cmd via removeCmd). A command is
freed by pointer identity (removeCmd) so a stale Close/timeout can't drop a newer
command that reused its command_id.
*/
package control

import (
	"context"
	"errors"
	"sync"
	"time"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/internal/domain/discoverylimits"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
)

// commandEventBuffer sizes a report-bearing command's event channel; overflow drops
// the event (logged) rather than blocking the gateway RPC.
const commandEventBuffer = 64

// outgoingBuffer sizes the per-connection outbound command queue. It comfortably
// exceeds the node's command worker-pool ceiling so concurrent Send/SendCommand to
// one node enqueue without serializing behind the gateway's single drain loop.
const outgoingBuffer = 1024

// KeepaliveMisses is how many negotiated keepalive intervals of silence either
// end of a V7 ControlStream tolerates before closing it.
const KeepaliveMisses = 3

// MaxConcurrentCommandArtifactUploadsPerFleetNode bounds upload streams before
// their first message can be matched to a command expectation.
const MaxConcurrentCommandArtifactUploadsPerFleetNode = 2

const maxConcurrentCommandArtifactDownloadsPerFleetNode = 2

const maxCommandArtifactTransferAttempts = 3

// maxReportsPerCommand caps devices reported per command at the scan ceiling
// (targets × ports): a broad scan isn't truncated, a runaway agent is bounded.
const maxReportsPerCommand = discoverylimits.MaxScanTargets * discoverylimits.MaxPortsPerIP

var (
	// ErrNoActiveStream: no ControlStream for the fleet_node (callers map to FailedPrecondition).
	ErrNoActiveStream = errors.New("no active control stream for fleet_node")

	// ErrCommandProtocolUpgradeRequired marks a server-side rejection before
	// enqueue, so callers can surface an upgrade diagnostic without trusting node text.
	ErrCommandProtocolUpgradeRequired = errors.New("upgrade Fleet Node")

	// errSessionInvalidated: the authenticated session was replaced or revoked
	// before its ControlStream could register.
	errSessionInvalidated = errors.New("fleet_node session was replaced or revoked")

	// errNoInFlightCommand: AdmitReport's command_id isn't an in-flight report-bearing
	// command. Unexported; callers map it to FailedPrecondition like any non-quota admit failure.
	errNoInFlightCommand = errors.New("no in-flight command for fleet_node")

	// ErrReportQuotaExceeded: a report would exceed the command's report quota.
	ErrReportQuotaExceeded = errors.New("report quota exceeded for command")

	// ErrEmptyReport: a pair report carried no results (consumes no quota);
	// callers map it to InvalidArgument.
	ErrEmptyReport = errors.New("report carried no results")

	// ErrArtifactNotExpected: a command artifact transfer did not match the
	// server-issued command's declared transfer expectations.
	ErrArtifactNotExpected = errors.New("artifact transfer not expected for command")

	// ErrArtifactAlreadyTransferred: an artifact expectation is already in progress or completed.
	ErrArtifactAlreadyTransferred = errors.New("artifact transfer already in progress or completed for command")

	// ErrArtifactTransferLimitExceeded: the fleet_node already has the maximum
	// allowed concurrent command artifact transfer streams.
	ErrArtifactTransferLimitExceeded = errors.New("artifact transfer concurrency limit exceeded for fleet_node")

	// ErrArtifactTransferAttemptsExceeded: an in-flight command has exhausted
	// retry attempts for one artifact expectation.
	ErrArtifactTransferAttemptsExceeded = errors.New("artifact transfer attempts exceeded for command")

	// ErrArtifactTooLarge: an artifact transfer exceeds the in-flight command's
	// purpose-specific size expectation.
	ErrArtifactTooLarge = errors.New("artifact transfer exceeds command size expectation")

	// errDuplicateCommandID: a command_id is already in flight for the fleet_node.
	// id.GenerateID() makes this practically impossible; callers map it to Internal.
	errDuplicateCommandID = errors.New("duplicate command_id in flight for fleet_node")
)

// CommandEvent is one message of a command's result stream: exactly one of Batch,
// PairResults, or Ack is set.
type CommandEvent struct {
	Batch       *pairingpb.DiscoverResponse
	PairResults []*gatewaypb.FleetNodePairResult
	Ack         *gatewaypb.ControlAck
}

// ReportScope reports whether a device discovered at (ipAddress, port) falls
// within the scan scope an in-flight command requested. The caller supplies it
// to Send; the report path checks every device against it so a node can't report
// devices outside what it was asked to scan. A nil ReportScope is unconstrained.
type ReportScope func(ipAddress, port string) bool

// ReportKind tags a report-bearing command so a discovery command_id admits only
// discovered-device reports and a pair command_id only pair results -- otherwise an
// authenticated node could poison inventory across the wrong command.
type ReportKind int

const (
	ReportKindDiscovery ReportKind = iota
	ReportKindPair
)

// PairMeta is the operator context a pair command carries so the gateway can
// persist results authoritatively, scope them to the dispatched targets, and bound
// the report quota. nil for discovery.
type PairMeta struct {
	OrgID      int64
	AssignedBy *int64                                    // operator user id; nullable end-to-end
	Targets    map[string]struct{}                       // dispatched device identifiers; also the report quota
	Snapshots  map[string]*pairingpb.FleetNodePairTarget // immutable dispatch targets, retained for persistence retries
}

// ArtifactDirection indicates which side of a command artifact transfer owns the bytes.
type ArtifactDirection int

const (
	ArtifactDirectionUpload ArtifactDirection = iota
	ArtifactDirectionDownload
)

// ArtifactExpectation is attached to an in-flight command before dispatch. Gateway
// upload/download RPCs must match one of these expectations before bytes move.
type ArtifactExpectation struct {
	Direction        ArtifactDirection
	Purpose          gatewaypb.CommandArtifactPurpose
	ArtifactID       string
	DeviceIdentifier string
	SizeBytes        int64
	MaxSizeBytes     int64
}

type artifactExpectation struct {
	ArtifactExpectation
	inProgress bool
	completed  bool
	attempts   int
	uploadRef  *gatewaypb.CommandArtifactRef
}

// connection is the server's view of one agent ControlStream. It can hold many
// concurrent in-flight commands keyed by command_id. Fields guarded by Registry.mu.
type connection struct {
	discoveryConfig           *gatewaypb.DiscoveryConfig
	outgoing                  chan *gatewaypb.ControlCommand // commands to the ControlStream handler (buffered, never closed)
	queuedFanReversals        map[*gatewaypb.ControlCommand]struct{}
	cancels                   chan string                 // command_ids to cancel on the node (buffered, never closed)
	done                      chan struct{}               // closed once on evict/Unregister; wakes the handler and blocked senders
	cmds                      map[string]*inflightCommand // in-flight commands by command_id
	maxCommandProtocolVersion gatewaypb.CommandProtocolVersion
	supportsCT1FanReversal    bool
	connectedAt               time.Time
}

// inflightCommand is the operator/worker side of one in-flight command. Its result
// channel determines its shape: report-bearing commands carry `events` (plus
// scope/reported); ack-only commands carry `ack`.
type inflightCommand struct {
	dispatchedAt     time.Time
	dispatchObserved bool
	id               string

	// report-bearing (events != nil): discovery/pairing batches + terminal ack.
	kind          ReportKind                    // which gateway report RPC may admit reports for this command
	scope         ReportScope                   // admits only reported devices within the requested scope; nil = unconstrained
	events        chan CommandEvent             // buffered, never closed
	reported      int                           // cumulative admitted device count, for quota
	maxReports    int                           // per-command report quota: scan ceiling for discovery, target count for pair
	requestBudget *discoverylimits.ReportBudget // server-owned aggregate discovery quota

	// pair-only: gateway persistence metadata, scoped to the dispatched targets
	// (consuming each to bar replay). nil for discovery/ack-only commands.
	pair *PairMeta

	// ack-only (ack != nil): the terminal ack for a per-miner command.
	ack         chan *gatewaypb.ControlAck // cap 1, never closed
	fanReversal *fanReversalDispatch

	artifacts []artifactExpectation
	web       *minerWebResult // only for a restricted miner-web command; guarded by Registry.mu
	// frames holds the newest unread frame of a streaming command. nil for
	// every other command.
	frames *commandFrames

	done chan struct{} // closed once on teardown/free; wakes the waiter
}

// reportBearing is true for commands that stream device reports (discovery, pairing)
// and receive their terminal ack on `events`; false for ack-only per-miner commands.
func (c *inflightCommand) reportBearing() bool { return c.events != nil }

type fanReversalKey struct {
	nodeID    int64
	commandID string
}

type Registry struct {
	dispatchObserver func(context.Context, string, string, string, time.Duration)
	protocolObserver func(bool)

	minerWebSlots            chan struct{}
	mu                       sync.Mutex
	conns                    map[int64]*connection
	fanReversals             map[fanReversalKey]*inflightCommand
	sessionFences            map[int64]sessionFence
	commandArtifactUploads   map[int64]int
	commandArtifactDownloads map[int64]int
	started                  time.Time
	disconnectedAt           map[int64]time.Time
}

type sessionFence struct {
	fingerprint string
	revoked     bool
}

func NewRegistry() *Registry {
	return &Registry{
		minerWebSlots:            make(chan struct{}, MaxConcurrentMinerWebRequests),
		conns:                    make(map[int64]*connection),
		fanReversals:             make(map[fanReversalKey]*inflightCommand),
		sessionFences:            make(map[int64]sessionFence),
		commandArtifactUploads:   make(map[int64]int),
		commandArtifactDownloads: make(map[int64]int),
		started:                  time.Now(),
		disconnectedAt:           make(map[int64]time.Time),
	}
}

// WithProtocolObserver installs a bounded compatibility outcome callback before use.
func (r *Registry) WithProtocolObserver(observe func(bool)) *Registry {
	r.protocolObserver = observe
	return r
}

// Connected reports whether fleetNodeID has an active ControlStream.
func (r *Registry) Connected(fleetNodeID int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conns[fleetNodeID] != nil
}

// ConnectedSince reports when fleetNodeID's current ControlStream registered.
// ok is false while the node is disconnected.
func (r *Registry) ConnectedSince(fleetNodeID int64) (since time.Time, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if conn := r.conns[fleetNodeID]; conn != nil {
		return conn.connectedAt, true
	}
	return time.Time{}, false
}

// DisconnectedSince reports when fleetNodeID's last ControlStream ended. A node
// that has not connected since this registry started counts as disconnected
// since then. ok is false while the node is connected.
func (r *Registry) DisconnectedSince(fleetNodeID int64) (since time.Time, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conns[fleetNodeID] != nil {
		return time.Time{}, false
	}
	if since, ok := r.disconnectedAt[fleetNodeID]; ok {
		return since, true
	}
	return r.started, true
}

// ConnectedFleetNodeIDs returns the fleet_node IDs with an active ControlStream
// right now. Used by fan-out discovery to target only nodes the server can reach;
// callers intersect this with the org's CONFIRMED nodes. Order is unspecified.
func (r *Registry) ConnectedFleetNodeIDs() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]int64, 0, len(r.conns))
	for id := range r.conns {
		ids = append(ids, id)
	}
	return ids
}

// CommandProtocolUpgradeRequired reports whether an active connection cannot
// process baseline V1 commands, including discovery.
func (r *Registry) CommandProtocolUpgradeRequired(fleetNodeID int64) bool {
	return r.commandProtocolBelow(fleetNodeID, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1)
}

// Protocol versions are monotonic. New enum versions advance recommendations
// without changing any command's minimum supported version.
var latestCommandProtocolVersion = func() gatewaypb.CommandProtocolVersion {
	var latest gatewaypb.CommandProtocolVersion
	for version := range gatewaypb.CommandProtocolVersion_name {
		latest = max(latest, gatewaypb.CommandProtocolVersion(version))
	}
	return latest
}()

// CommandProtocolUpgradeRecommended reports whether a connected node is behind
// the server's latest protocol. It must not be used to gate commands.
func (r *Registry) CommandProtocolUpgradeRecommended(fleetNodeID int64) bool {
	return r.commandProtocolBelow(fleetNodeID, latestCommandProtocolVersion)
}

func (r *Registry) commandProtocolBelow(fleetNodeID int64, version gatewaypb.CommandProtocolVersion) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	conn := r.conns[fleetNodeID]
	return conn != nil && conn.maxCommandProtocolVersion < version
}

// CommandProtocolUpgradeRequiredForVersion reports whether a connected node
// needs an upgrade for a specific command. Disconnected nodes retain their
// existing connection handling.
func (r *Registry) CommandProtocolUpgradeRequiredForVersion(fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion) bool {
	return r.commandProtocolBelow(fleetNodeID, minimumCommandProtocolVersion)
}

// CommandProtocolUpgradeRequiredForDispatch records an early rejection when a
// connected node needs an upgrade. Disconnected nodes retain their usual handling.
func (r *Registry) CommandProtocolUpgradeRequiredForDispatch(fleetNodeID int64, minimum gatewaypb.CommandProtocolVersion) bool {
	connected, compatible := r.checkDispatchProtocol(fleetNodeID, minimum)
	return connected && !compatible
}

// SupportsCommandProtocolVersion checks for a live, compatible node before
// workflow admission and records early protocol rejections.
func (r *Registry) SupportsCommandProtocolVersion(fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion) bool {
	_, compatible := r.checkDispatchProtocol(fleetNodeID, minimumCommandProtocolVersion)
	return compatible
}

func (r *Registry) checkDispatchProtocol(fleetNodeID int64, minimum gatewaypb.CommandProtocolVersion) (connected, compatible bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	conn := r.conns[fleetNodeID]
	if conn == nil {
		return false, false
	}
	compatible = conn.maxCommandProtocolVersion >= minimum
	// Only record early rejections. addCmd records the check for commands that
	// reach dispatch.
	if !compatible && r.protocolObserver != nil {
		r.protocolObserver(false)
	}
	return true, compatible
}

// teardown closes connection.done and every in-flight command's done. Caller holds
// Registry.mu and must then remove/replace the conn so teardown can't run twice.
func teardown(conn *connection) {
	close(conn.done)
	for id, c := range conn.cmds {
		close(c.done)
		delete(conn.cmds, id)
	}
}

// inflightFor returns the command in flight for (fleetNodeID, commandID), or nil.
// Caller holds Registry.mu.
func (r *Registry) inflightFor(fleetNodeID int64, commandID string) *inflightCommand {
	conn := r.conns[fleetNodeID]
	if conn == nil {
		return nil
	}
	return conn.cmds[commandID] // nil if absent
}

// addCmd registers c under its command_id, returning ErrNoActiveStream if the node
// has no connection, FailedPrecondition if its command protocol is too old, or
// errDuplicateCommandID on a colliding id. On success it also returns the
// connection's outgoing/done channels so the caller can enqueue without re-locking.
// Caller must NOT hold Registry.mu.
func (r *Registry) addCmd(fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion, c *inflightCommand) (chan *gatewaypb.ControlCommand, chan struct{}, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	conn, ok := r.conns[fleetNodeID]
	if !ok {
		return nil, nil, ErrNoActiveStream
	}
	if r.protocolObserver != nil {
		r.protocolObserver(conn.maxCommandProtocolVersion >= minimumCommandProtocolVersion)
	}
	if conn.maxCommandProtocolVersion < minimumCommandProtocolVersion {
		return nil, nil, fleeterror.NewFailedPreconditionErrorf(
			"fleet node command protocol version %d does not support this command; requires version %d; %w",
			conn.maxCommandProtocolVersion,
			minimumCommandProtocolVersion,
			ErrCommandProtocolUpgradeRequired,
		)
	}
	key := fanReversalKey{fleetNodeID, c.id}
	if conn.cmds[c.id] != nil || r.fanReversals[key] != nil {
		return nil, nil, errDuplicateCommandID
	}
	if c.requestBudget != nil && c.requestBudget.Exhausted() {
		return nil, nil, ErrReportQuotaExceeded
	}
	if c.web != nil {
		count := 0
		for _, pending := range conn.cmds {
			if pending.web != nil {
				count++
			}
		}
		if count >= MaxConcurrentMinerWebRequestsPerNode {
			return nil, nil, fleeterror.NewUnavailableErrorf("fleet node embedded view capacity reached")
		}
	}
	if c.frames != nil && commandStreamsLocked(conn) >= MaxConcurrentCommandStreamsPerNode {
		return nil, nil, ErrCommandStreamCapacity
	}
	if fan := c.fanReversal; fan != nil {
		if _, exists := conn.queuedFanReversals[fan.command]; exists {
			return nil, nil, errDuplicateCommandID
		}
		if conn.queuedFanReversals == nil {
			conn.queuedFanReversals = make(map[*gatewaypb.ControlCommand]struct{})
		}
		// Keep this entry until dequeue, even if the caller stops waiting first.
		conn.queuedFanReversals[fan.command] = struct{}{}
	}
	c.dispatchedAt = time.Now()
	conn.cmds[c.id] = c
	return conn.outgoing, conn.done, nil
}

// removeCmd deletes c from its connection iff the stored pointer is still c (identity
// guard so a stale Close/timeout can't drop a newer command that reused the id) and
// closes c.done. Idempotent: a no-op if teardown already freed it.
func (r *Registry) removeCmd(fleetNodeID int64, c *inflightCommand) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c.fanReversal != nil {
		key := fanReversalKey{fleetNodeID, c.id}
		if r.fanReversals[key] == c {
			delete(r.fanReversals, key)
		}
	}
	conn := r.conns[fleetNodeID]
	if conn == nil {
		return
	}
	if cur, ok := conn.cmds[c.id]; ok && cur == c {
		delete(conn.cmds, c.id)
		close(c.done)
	}
}

// ConnectionCount returns a cheap point-in-time count of authenticated streams.
// It is diagnostic process state; expected inventory and heartbeat health are
// evaluated independently from persisted state.
func (r *Registry) ConnectionCount() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return int64(len(r.conns))
}
