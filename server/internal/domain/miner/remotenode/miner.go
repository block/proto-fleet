// Package remotenode provides the remote-node Miner adapter: an interfaces.Miner
// whose control commands are marshaled and dispatched to a fleet node over the
// ControlStream rather than dialed directly. The fleet node reconstructs a local
// device and executes the command against the LAN miner.
package remotenode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"time"
	"unicode/utf8"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	curtailmentpb "github.com/block/proto-fleet/server/generated/grpc/curtailment/v1"
	errorspb "github.com/block/proto-fleet/server/generated/grpc/errors/v1"
	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/admissionctx"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/diagnostics/models"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/commandresult"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/poolconfig"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/miner/logformat"
	minermodels "github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/sv2"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/id"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// CommandSender dispatches a ControlCommand to a fleet node and blocks for its
// terminal ack. *control.Registry satisfies it.
type CommandSender interface {
	SendCommand(ctx context.Context, fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion, cmd *gatewaypb.ControlCommand) (*gatewaypb.ControlAck, error)
}

type ArtifactCommandSender interface {
	SendCommandWithArtifactResults(ctx context.Context, fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion, cmd *gatewaypb.ControlCommand, artifacts []control.ArtifactExpectation) (*gatewaypb.ControlAck, []*gatewaypb.CommandArtifactRef, error)
}

type LogArtifactSaver interface {
	SaveCommandArtifactLog(batchLogUUID string, macAddress string, artifactID string) (string, error)
	DeleteCommandArtifact(artifactID string) error
}

// Config carries everything the adapter needs to address a fleet-node-paired miner.
type Config struct {
	DeviceClass commonpb.DeviceClass
	Endpoints   []*commonpb.DeviceEndpoint
	RPCPort     int32
	RPCTLS      bool
	WriteGate   interfaces.MinerWriteGate
	// EncryptionPublicKey resolves the current node key for each pool write.
	EncryptionPublicKey func(context.Context) ([]byte, error)
	Sender              CommandSender
	FleetNodeID         int64
	OrgID               int64
	SiteID              int64
	LogArtifacts        LogArtifactSaver
	// Gate, if set, bounds concurrent commands the server has in flight to this
	// fleet node so a large batch paces rather than oversubscribing the node.
	Gate Gate
	// DeferrableReadGate includes the non-reserved and shared permits for
	// routine reads and long procedures, matching Fleet Node admission.
	DeferrableReadGate Gate
	// LogDownloadGate, if set, further bounds concurrent log downloads to this
	// fleet node so artifact uploads stay within gateway admission capacity.
	LogDownloadGate Gate

	SessionScope     []byte
	DeviceIdentifier string
	DriverName       string
	IPAddress        string
	Port             string
	URLScheme        string
	SerialNumber     string
	MacAddress       string
	// CredentialUsername and CredentialPassword are the miner credentials encrypted
	// separately by the fleet node and decrypted just-in-time there. Empty for
	// no-secret drivers.
	CredentialUsername []byte
	CredentialPassword []byte
}

// Miner routes interfaces.Miner control commands to a fleet node. It is a pure
// value (no live connection), so caching the handle is safe; stream liveness is
// resolved per command by the registry.
type Miner struct {
	writeGate           interfaces.MinerWriteGate
	encryptionPublicKey func(context.Context) ([]byte, error)
	sender              CommandSender
	gate                Gate
	deferrableReadGate  Gate
	logGate             Gate
	logArtifacts        LogArtifactSaver
	fleetNodeID         int64
	orgID               int64
	siteID              int64
	sessionScope        []byte
	desc                *gatewaypb.MinerConnectionDescriptor
	connInfo            networking.ConnectionInfo
}

var _ interfaces.Miner = (*Miner)(nil)
var _ interfaces.PoolClearVerifier = (*Miner)(nil)
var _ interfaces.FirmwareUpdateStatusProvider = (*Miner)(nil)
var _ interfaces.MinerCurtailmentConfigurator = (*Miner)(nil)

// Keep the remote diagnostics wait aligned with the cloud command worker budget
// and above the fleet node's minerCommandTimeout, while still bounding callers
// such as telemetry error polling that use a long-lived worker context.
var remoteGetErrorsCommandTimeout = 30 * time.Second

// Keep each firmware install-status poll short so a hung node/plugin can't hold
// the per-node command gate for the full firmware update worker budget.
var remoteFirmwareStatusCommandTimeout = 30 * time.Second

// Keep each cooling-mode read short so UI prefill does not hold a per-node
// command slot behind a hung node/plugin until the caller context expires.
var remoteGetCoolingModeCommandTimeout = 30 * time.Second

const maxErrorColumnStringLen = 255

// New builds a remote-node miner. It returns an error only if the connection
// coordinates are malformed (bad port/scheme), matching the direct PluginMiner.
func New(cfg Config) (*Miner, error) {
	scheme, err := networking.ProtocolFromString(cfg.URLScheme)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("remote-node miner: parse scheme: %v", err)
	}
	connInfo, err := networking.NewConnectionInfo(cfg.IPAddress, cfg.Port, scheme)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("remote-node miner: connection info: %v", err)
	}
	return &Miner{
		writeGate:           cfg.WriteGate,
		sender:              cfg.Sender,
		encryptionPublicKey: cfg.EncryptionPublicKey,
		gate:                cfg.Gate,
		deferrableReadGate:  cfg.DeferrableReadGate,
		logGate:             cfg.LogDownloadGate,
		logArtifacts:        cfg.LogArtifacts,
		fleetNodeID:         cfg.FleetNodeID,
		orgID:               cfg.OrgID,
		siteID:              cfg.SiteID,
		sessionScope:        cfg.SessionScope,
		desc: &gatewaypb.MinerConnectionDescriptor{
			DeviceIdentifier:   cfg.DeviceIdentifier,
			DeviceClass:        cfg.DeviceClass,
			DriverName:         cfg.DriverName,
			IpAddress:          cfg.IPAddress,
			Port:               cfg.Port,
			UrlScheme:          cfg.URLScheme,
			RpcPort:            cfg.RPCPort,
			RpcTls:             cfg.RPCTLS,
			Endpoints:          cfg.Endpoints,
			SerialNumber:       cfg.SerialNumber,
			MacAddress:         cfg.MacAddress,
			CredentialUsername: cfg.CredentialUsername,
			CredentialPassword: cfg.CredentialPassword,
		},
		connInfo: *connInfo,
	}, nil
}

func (m *Miner) GetDriverName() string { return m.desc.GetDriverName() }
func (m *Miner) GetID() minermodels.DeviceIdentifier {
	return minermodels.DeviceIdentifier(m.desc.GetDeviceIdentifier())
}
func (m *Miner) GetOrgID() int64                              { return m.orgID }
func (m *Miner) GetSiteID() int64                             { return m.siteID }
func (m *Miner) GetSerialNumber() string                      { return m.desc.GetSerialNumber() }
func (m *Miner) GetConnectionInfo() networking.ConnectionInfo { return m.connInfo }

// GetWebViewURL returns nil: a fleet-node miner sits on the node's LAN and has no
// URL the cloud can link to directly.
func (m *Miner) GetWebViewURL() *url.URL { return nil }

func (m *Miner) Reboot(ctx context.Context) error {
	return m.dispatch(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_Reboot{Reboot: &gatewaypb.RebootAction{}}})
}

func (m *Miner) StartMining(ctx context.Context) error {
	return m.dispatch(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_StartMining{StartMining: &gatewaypb.StartMiningAction{}}})
}

func (m *Miner) StopMining(ctx context.Context) error {
	return m.dispatch(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_StopMining{StopMining: &gatewaypb.StopMiningAction{}}})
}

func (m *Miner) BlinkLED(ctx context.Context) error {
	return m.dispatch(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_BlinkLed{BlinkLed: &gatewaypb.BlinkLedAction{}}})
}

func (m *Miner) Curtail(ctx context.Context, req sdk.CurtailRequest) error {
	return m.dispatch(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_Curtail{
		Curtail: &gatewaypb.CurtailAction{Level: curtailmentpb.CurtailmentLevel(req.Level)},
	}})
}

func (m *Miner) Uncurtail(ctx context.Context, _ sdk.UncurtailRequest) error {
	return m.dispatch(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_Uncurtail{Uncurtail: &gatewaypb.UncurtailAction{}}})
}

// ApplyCurtailmentConfig forwards the device-bound encrypted config to its
// FleetNode. Plaintext is never accepted on the node transport.
func (m *Miner) ApplyCurtailmentConfig(ctx context.Context, payload dto.ApplyCurtailmentConfigPayload) error {
	if payload.EncryptedConfig == nil {
		return devicewrite.NotDispatched(fleeterror.NewFailedPreconditionError("encrypted curtailment config is required for fleet-node miner"))
	}
	return m.dispatch(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_ApplyCurtailmentConfig{
		ApplyCurtailmentConfig: &gatewaypb.ApplyCurtailmentConfigAction{
			EncryptedConfig: dtoNodeEncryptedPayloadToProto(payload.EncryptedConfig),
		},
	}})
}

func (m *Miner) SetCoolingMode(ctx context.Context, payload dto.CoolingModePayload) error {
	return m.dispatch(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_SetCoolingMode{
		SetCoolingMode: &gatewaypb.SetCoolingModeAction{Mode: payload.Mode},
	}})
}

func (m *Miner) SetPowerTarget(ctx context.Context, payload dto.PowerTargetPayload) error {
	return m.dispatch(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_SetPowerTarget{
		SetPowerTarget: &gatewaypb.SetPowerTargetAction{PerformanceMode: payload.PerformanceMode},
	}})
}

func (m *Miner) dispatch(ctx context.Context, mc *gatewaypb.MinerCommand) error {
	ack, err := m.send(ctx, mc)
	if err != nil {
		return err
	}
	return ackToError(ack)
}

func (m *Miner) dispatchWithArtifacts(ctx context.Context, mc *gatewaypb.MinerCommand, artifacts []control.ArtifactExpectation) error {
	release, err := m.acquireGate(ctx, mc)
	if err != nil {
		return err
	}
	defer release()
	_, _, err = m.sendInSlotWithArtifactResults(ctx, mc, artifacts)
	return err
}

func (m *Miner) send(ctx context.Context, mc *gatewaypb.MinerCommand) (*gatewaypb.ControlAck, error) {
	release, err := m.acquireGate(ctx, mc)
	if err != nil {
		return nil, err
	}
	defer release()
	return m.sendInSlot(ctx, mc)
}

func (m *Miner) sendWithCommandTimeout(ctx context.Context, timeout time.Duration, mc *gatewaypb.MinerCommand) (*gatewaypb.ControlAck, error) {
	release, err := m.acquireGate(ctx, mc)
	if err != nil {
		return nil, err
	}

	// The initial queue wait retains its existing budget. Once admitted, every
	// attempt, backoff, and subsequent queue wait shares this one deadline.
	commandCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	send := func(ctx context.Context) (*gatewaypb.ControlAck, error) { return m.sendInSlot(ctx, mc) }
	var ack *gatewaypb.ControlAck
	// Only an explicit pre-dispatch rejection of a deferrable read proves it is
	// safe to submit a fresh command. Transport errors are ambiguous.
	if class, _ := control.AdmissionForMinerCommand(mc); class == control.CommandAdmissionDeferrableRead {
		acquire := func(ctx context.Context) (func(), error) { return m.acquireGate(ctx, mc) }
		ack, err = RetryRejectedBusy(commandCtx, release, busyRetryMinRemaining, acquire, send,
			"fleet_node_id", m.fleetNodeID, "device_identifier", m.desc.GetDeviceIdentifier())
	} else {
		ack, err = sendThenRelease(commandCtx, release, send)
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return nil, fleeterror.NewConnectionError(m.desc.GetDeviceIdentifier(), err)
	}
	return ack, err
}

func (m *Miner) acquireGate(ctx context.Context, command *gatewaypb.MinerCommand) (func(), error) {
	gate := m.gate
	class, _ := control.AdmissionForMinerCommand(command)
	if class == control.CommandAdmissionProcedure {
		// A manual start must not wait in line for another procedure to finish.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	if class.UsesNonReservedSlots() && m.deferrableReadGate != nil {
		gate = m.deferrableReadGate
	}
	return acquireFleetNodeGate(ctx, gate, m.fleetNodeID, "fleet node command")
}

func (m *Miner) acquireLogDownloadGate(ctx context.Context) (func(), error) {
	return acquireFleetNodeGate(ctx, m.logGate, m.fleetNodeID, "fleet node log download")
}

func acquireFleetNodeGate(ctx context.Context, gate Gate, fleetNodeID int64, slotName string) (func(), error) {
	if gate == nil {
		return func() {}, nil
	}
	// Pace per fleet node so a large batch can't oversubscribe the node (-> BUSY);
	// the DB command queue holds the backlog while this worker waits for a slot.
	release, err := gate.Acquire(ctx, fleetNodeID)
	if err != nil {
		// Admission failed before any command was submitted to the node.
		return nil, devicewrite.NotDispatched(fleeterror.NewPlainError(
			fmt.Sprintf("timed out waiting for a %s slot: %v", slotName, err),
			connect.CodeResourceExhausted,
		))
	}
	return release, nil
}

func (m *Miner) sendInSlot(ctx context.Context, mc *gatewaypb.MinerCommand) (*gatewaypb.ControlAck, error) {
	cmd, err := m.controlCommandForMiner(id.GenerateID(), mc)
	if err != nil {
		return nil, devicewrite.NotDispatched(err)
	}
	version, err := minimumCommandProtocolVersion(mc)
	if err != nil {
		return nil, devicewrite.NotDispatched(err)
	}
	var ack *gatewaypb.ControlAck
	err = m.withPhysicalWriteAdmission(ctx, mc, func(ctx context.Context) (*gatewaypb.ControlAck, error) {
		if run := mc.GetRunDryCoolerFanReversal(); run != nil {
			if err := ctx.Err(); err != nil {
				return nil, devicewrite.NotDispatched(err)
			}
			runCtx, cancel := sdk.FanReversalRunContext(ctx, sdk.FanReversalFleetTimeout(run.GetDurationMinutes()))
			defer cancel()
			defer admissionctx.WatchShutdown(ctx, cancel)()
			ctx = runCtx
		}
		var err error
		ack, err = m.sender.SendCommand(ctx, m.fleetNodeID, version, cmd)
		return ack, err
	})
	return ack, err
}

// minimumCommandProtocolVersion is the oldest command protocol whose nodes run
// mc. An older node never receives the command.
func minimumCommandProtocolVersion(mc *gatewaypb.MinerCommand) (gatewaypb.CommandProtocolVersion, error) {
	version := gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1
	container := mc.GetTarget().GetDeviceClass() == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER
	if mc.GetRunDryCoolerFanReversal() != nil {
		version = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22
	} else if mc.GetRunContainerAlarmAction() != nil {
		version = ContainerAlarmCommandProtocolVersion
	} else if feed := mc.GetContainerPowerFeed(); feed != nil {
		// Inspection and writes have separate minimums; an undecodable request
		// takes the newer one so an older node never sees it.
		version = PowerFeedWriteCommandProtocolVersion
		if r, err := sdk.DecodeContainerPowerFeedRequest(feed.Request); err == nil && r.ReadOnly() {
			version = PowerFeedInspectCommandProtocolVersion
		}
	} else if records := mc.GetControllerRecords(); records != nil {
		version = controllerRecordsCommandVersion(records)
	} else if mc.GetSetBoardIdentify() != nil {
		version = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V10
	} else if mc.GetVerifyPoolsCleared() != nil {
		version = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V9
	} else if mining := mc.GetContainerMining(); mining != nil {
		// An undecodable request takes the newer minimum.
		version = ContainerRestoreCommandProtocolVersion
		if r, err := sdk.DecodeContainerMiningRequest(mining.Request); err == nil {
			version = ContainerMiningCommandVersion(r)
		}
	} else if container && mc.GetCurtail() != nil {
		version = ContainerCurtailCommandProtocolVersion
	} else if container && mc.GetUncurtail() != nil {
		version = ContainerRestoreCommandProtocolVersion
	} else if mc.GetMiningGroups() != nil {
		request, err := sdk.DecodeMiningGroupRequest(mc.GetMiningGroups().Request)
		if err != nil {
			return version, err
		}
		version = miningGroupCommandVersion(request)
	} else if mc.GetSetModuleMining() != nil {
		version = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V5
	} else if mc.GetSetTankMining() != nil {
		version = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V4
	} else if mc.GetUpdateMiningPools() != nil {
		version = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V3
	} else if mc.GetSetContainerControl() != nil {
		version = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V2
	} else if mc.GetFrigateUpdate() != nil {
		version = FrigateUpdateCommandProtocolVersion
	}
	return version, nil
}

func (m *Miner) sendInSlotWithArtifactResults(ctx context.Context, mc *gatewaypb.MinerCommand, artifacts []control.ArtifactExpectation) (*gatewaypb.ControlAck, []*gatewaypb.CommandArtifactRef, error) {
	sender, ok := m.sender.(ArtifactCommandSender)
	if !ok {
		return nil, nil, devicewrite.NotDispatched(fleeterror.NewInternalError("fleet node command sender does not support artifact results"))
	}
	cmd, err := m.controlCommandForMiner(id.GenerateID(), mc)
	if err != nil {
		return nil, nil, devicewrite.NotDispatched(err)
	}
	version, err := minimumCommandProtocolVersion(mc)
	if err != nil {
		return nil, nil, devicewrite.NotDispatched(err)
	}
	var ack *gatewaypb.ControlAck
	var refs []*gatewaypb.CommandArtifactRef
	err = m.withPhysicalWriteAdmission(ctx, mc, func(ctx context.Context) (*gatewaypb.ControlAck, error) {
		var err error
		ack, refs, err = sender.SendCommandWithArtifactResults(ctx, m.fleetNodeID, version, cmd, artifacts)
		return ack, err
	})
	return ack, refs, err
}

func (m *Miner) controlCommandForMiner(commandID string, mc *gatewaypb.MinerCommand) (*gatewaypb.ControlCommand, error) {
	mc.Target = m.desc
	env := &gatewaypb.AgentCommand{
		SessionScope: m.sessionScope,
		Command:      &gatewaypb.AgentCommand_MinerCommand{MinerCommand: mc},
	}
	if err := protovalidate.Validate(env); err != nil {
		return nil, fleeterror.NewInvalidArgumentErrorf("invalid fleet node miner command: %v", err)
	}
	payload, err := proto.Marshal(env)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("marshal miner command: %v", err)
	}
	return &gatewaypb.ControlCommand{
		CommandId: commandID,
		Payload:   payload,
	}, nil
}

func mapSendCommandError(err error) error {
	notDispatched := control.IsCommandNotEnqueued(err) || control.IsCommandRejectedBeforeDispatch(err)
	if errors.Is(err, control.ErrNoActiveStream) {
		// Retryable, not permanent (Unavailable is not in the queue's permanent-fail
		// set), so a node mid-reconnect re-attempts rather than dropping the command.
		err = fleeterror.NewUnavailableErrorf("fleet node has no active control stream; retry shortly")
	}
	if notDispatched {
		return devicewrite.NotDispatched(err)
	}
	return err
}

// maxAckReasonBytes mirrors the node's send-side cap so a buggy/hostile node can't
// bloat logs or the queue with an oversized ack message.
const maxAckReasonBytes = 4096

// clampAckReason truncates an untrusted ack message to maxAckReasonBytes on a UTF-8
// rune boundary so it stays valid when persisted.
func clampAckReason(s string) string {
	if len(s) <= maxAckReasonBytes {
		return s
	}
	cut := maxAckReasonBytes - 3
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// ackToError maps a terminal ack to an error (nil = success). The AckCode drives the
// error category so the execution service reacts right: evict on auth failure,
// permanent-fail on unimplemented, retry on busy.
func ackToError(ack *gatewaypb.ControlAck) error {
	if ack.GetCode() == gatewaypb.AckCode_ACK_CODE_OK && ack.GetSucceeded() {
		return nil
	}
	// Node-supplied: the gateway protovalidates inbound acks, but clamp here too
	// (defense-in-depth) before it's persisted.
	reason := clampAckReason(ack.GetErrorMessage())
	if reason == "" {
		reason = "code " + ack.GetCode().String()
	}
	// if/else (not switch) so the exhaustive linter doesn't demand a case per code.
	code := ack.GetCode()
	if code == gatewaypb.AckCode_ACK_CODE_BAD_REQUEST {
		return fleeterror.NewInvalidArgumentErrorf("fleet node rejected command: %s", reason)
	}
	if code == gatewaypb.AckCode_ACK_CODE_UNAUTHENTICATED {
		return fleeterror.NewUnauthenticatedErrorf("miner authentication failed: %s", reason)
	}
	if code == gatewaypb.AckCode_ACK_CODE_FORBIDDEN {
		return fleeterror.NewForbiddenError(reason)
	}
	if code == gatewaypb.AckCode_ACK_CODE_UNIMPLEMENTED || code == gatewaypb.AckCode_ACK_CODE_AGENT_INCAPABLE {
		return fleeterror.NewUnimplementedErrorf("command not supported: %s", reason)
	}
	if code == gatewaypb.AckCode_ACK_CODE_BUSY {
		// Retryable, not permanent: ResourceExhausted stays out of the permanent-fail
		// set, so a momentarily-saturated node re-attempts rather than dropping the batch.
		err := fleeterror.NewPlainError(
			fmt.Sprintf("fleet node busy; retry shortly: %s", reason),
			connect.CodeResourceExhausted,
		)
		if IsRejectedBusy(ack) {
			// The node rejects BUSY commands before device dispatch.
			return devicewrite.NotDispatched(err)
		}
		return err
	}
	if code == gatewaypb.AckCode_ACK_CODE_FAILED_PRECONDITION {
		// The device's own refusal, already worded for the operator.
		return fleeterror.NewFailedPreconditionError(reason)
	}
	return fleeterror.NewInternalErrorf("fleet node reported command failure: %s", reason)
}

func (m *Miner) UpdateMiningPools(ctx context.Context, payload dto.UpdateMiningPoolsPayload) error {
	pools, err := miningPoolConfigsFromPayload(payload)
	if err != nil {
		return devicewrite.NotDispatched(err)
	}
	if m.encryptionPublicKey == nil {
		return devicewrite.NotDispatched(fleeterror.NewFailedPreconditionError("fleet node pool config encryption key is unavailable"))
	}
	command := &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_UpdateMiningPools{UpdateMiningPools: &gatewaypb.UpdateMiningPoolsAction{}}}
	release, err := m.acquireGate(ctx, command)
	if err != nil {
		return err
	}
	defer release()
	key, err := m.encryptionPublicKey(ctx)
	if err != nil {
		return devicewrite.NotDispatched(err)
	}
	encrypted, err := poolconfig.Encrypt(key, m.desc.GetDeviceIdentifier(), &gatewaypb.MiningPoolWriteConfiguration{Pools: pools, ClearAll: payload.ClearAll})
	if err != nil {
		return devicewrite.NotDispatched(fleeterror.NewInvalidArgumentErrorf("seal fleet node pool config: %v", err))
	}
	command.GetUpdateMiningPools().EncryptedConfig = encrypted
	_, err = m.sendInSlot(ctx, command)
	return err
}

func (m *Miner) UpdateMinerPassword(ctx context.Context, payload dto.UpdateMinerPasswordPayload) error {
	_, err := m.UpdateMinerPasswordWithCredentials(ctx, payload)
	return err
}

func (m *Miner) UpdateMinerPasswordWithCredentials(ctx context.Context, payload dto.UpdateMinerPasswordPayload) (*gatewaypb.EncryptedCredentials, error) {
	if payload.EncryptedPasswordUpdate == nil {
		return nil, devicewrite.NotDispatched(fleeterror.NewFailedPreconditionError("encrypted password update payload is required for fleet-node miner"))
	}
	ack, err := m.send(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_UpdateMinerPassword{
		UpdateMinerPassword: &gatewaypb.UpdateMinerPasswordAction{
			EncryptedPasswordUpdate: dtoNodeEncryptedPayloadToProto(payload.EncryptedPasswordUpdate),
		},
	}})
	if err != nil {
		return nil, err
	}

	var result gatewaypb.UpdateMinerPasswordResult
	if err := proto.Unmarshal(ack.GetPayload(), &result); err != nil {
		return nil, fleeterror.NewFailedPreconditionErrorf("unmarshal update miner password result: %v", err)
	}
	if err := validateUpdateMinerPasswordResult(&result); err != nil {
		return nil, err
	}

	return cloneEncryptedCredentials(result.GetEncryptedCredentials()), nil
}

func dtoNodeEncryptedPayloadToProto(payload *dto.NodeEncryptedPayload) *gatewaypb.NodeEncryptedPayload {
	if payload == nil {
		return nil
	}
	return &gatewaypb.NodeEncryptedPayload{
		Algorithm:       payload.Algorithm,
		EphemeralPubkey: append([]byte(nil), payload.EphemeralPubkey...),
		Nonce:           append([]byte(nil), payload.Nonce...),
		Ciphertext:      append([]byte(nil), payload.Ciphertext...),
	}
}

func (m *Miner) DownloadLogs(ctx context.Context, batchLogUUID string) error {
	if m.logArtifacts == nil {
		return fleeterror.NewInternalError("remote-node miner log artifact saver is not configured")
	}
	releaseLogDownload, err := m.acquireLogDownloadGate(ctx)
	if err != nil {
		return err
	}
	defer releaseLogDownload()
	command := &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_DownloadLogs{
		DownloadLogs: &gatewaypb.DownloadLogsAction{BatchLogUuid: batchLogUUID},
	}}
	release, err := m.acquireGate(ctx, command)
	if err != nil {
		return err
	}
	defer release()

	ack, refs, err := m.sendInSlotWithArtifactResults(ctx, command, []control.ArtifactExpectation{{
		Direction:        control.ArtifactDirectionUpload,
		Purpose:          gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		DeviceIdentifier: m.desc.GetDeviceIdentifier(),
		MaxSizeBytes:     logformat.MaxArtifactBytes,
	}})
	if err != nil {
		return err
	}
	ackErr := ackToError(ack)
	code := ack.GetCode()
	if code == gatewaypb.AckCode_ACK_CODE_BAD_REQUEST {
		return logDownloadRejectedError(ack)
	}
	if code != gatewaypb.AckCode_ACK_CODE_OK && code != gatewaypb.AckCode_ACK_CODE_PARTIAL {
		return ackErr
	}

	ref, ok := minerLogsArtifactRef(refs)
	if !ok {
		if code == gatewaypb.AckCode_ACK_CODE_PARTIAL {
			return partialLogDownloadError(ack)
		}
		if ackErr != nil {
			return ackErr
		}
		return fleeterror.NewInternalError("fleet node reported log download success without uploaded log artifact")
	}
	if _, err := m.logArtifacts.SaveCommandArtifactLog(batchLogUUID, m.desc.GetMacAddress(), ref.GetArtifactId()); err != nil {
		if fleeterror.IsFailedPreconditionError(err) {
			m.deleteRejectedLogArtifact(ref.GetArtifactId())
			return fleeterror.NewFailedPreconditionErrorf("failed to save fleet node miner logs: %v", err)
		}
		return fleeterror.NewInternalErrorf("failed to save fleet node miner logs: %v", err)
	}
	if code == gatewaypb.AckCode_ACK_CODE_PARTIAL {
		return partialLogDownloadError(ack)
	}
	return ackErr
}

func (m *Miner) deleteRejectedLogArtifact(artifactID string) {
	if err := m.logArtifacts.DeleteCommandArtifact(artifactID); err != nil {
		slog.Warn("failed to delete rejected fleet node miner log artifact", "artifact_id", artifactID, "error", err)
	}
}

func partialLogDownloadError(ack *gatewaypb.ControlAck) error {
	reason := clampAckReason(ack.GetErrorMessage())
	if reason == "" {
		reason = "fleet node reported partial miner log data"
	}
	return fleeterror.NewFailedPreconditionErrorf("fleet node uploaded incomplete miner logs: %s", reason)
}

func logDownloadRejectedError(ack *gatewaypb.ControlAck) error {
	reason := clampAckReason(ack.GetErrorMessage())
	if reason == "" {
		reason = "fleet node rejected miner log download"
	}
	return fleeterror.NewFailedPreconditionErrorf("fleet node rejected miner log download: %s", reason)
}

func (m *Miner) FirmwareUpdate(ctx context.Context, firmware sdk.FirmwareFile) error {
	if firmware.ID == "" {
		return devicewrite.NotDispatched(fleeterror.NewInternalError("firmware file ID is required for fleet-node firmware update"))
	}
	if firmware.Filename == "" {
		return devicewrite.NotDispatched(fleeterror.NewInternalError("firmware filename is required for fleet-node firmware update"))
	}
	if firmware.Size <= 0 {
		return devicewrite.NotDispatched(fleeterror.NewInternalError("firmware size is required for fleet-node firmware update"))
	}
	if firmware.SHA256 == "" {
		return devicewrite.NotDispatched(fleeterror.NewInternalError("firmware sha256 is required for fleet-node firmware update"))
	}
	ref := &gatewaypb.CommandArtifactRef{
		ArtifactId: firmware.ID,
		Purpose:    gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD,
		Filename:   firmware.Filename,
		SizeBytes:  firmware.Size,
		Sha256:     firmware.SHA256,
	}
	expectation := control.ArtifactExpectation{
		Direction:        control.ArtifactDirectionDownload,
		Purpose:          ref.GetPurpose(),
		ArtifactID:       ref.GetArtifactId(),
		DeviceIdentifier: m.desc.GetDeviceIdentifier(),
	}
	return m.dispatchWithArtifacts(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_FirmwareUpdate{
		FirmwareUpdate: &gatewaypb.FirmwareUpdateAction{Artifact: ref, RequestId: firmware.RequestID},
	}}, []control.ArtifactExpectation{expectation})
}

func (m *Miner) GetFirmwareUpdateStatus(ctx context.Context) (*sdk.FirmwareUpdateStatus, error) {
	ack, err := m.sendWithCommandTimeout(ctx, remoteFirmwareStatusCommandTimeout, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_GetFirmwareUpdateStatus{
		GetFirmwareUpdateStatus: &gatewaypb.GetFirmwareUpdateStatusAction{},
	}})
	if err != nil {
		return nil, err
	}
	if err := ackToError(ack); err != nil {
		return nil, err
	}
	if len(ack.GetPayload()) == 0 {
		return nil, nil
	}

	var result gatewaypb.FirmwareUpdateStatusResult
	if err := proto.Unmarshal(ack.GetPayload(), &result); err != nil {
		return nil, fleeterror.NewInternalErrorf("unmarshal firmware update status result: %v", err)
	}
	if err := protovalidate.Validate(&result); err != nil {
		return nil, fleeterror.NewInternalErrorf("invalid firmware update status result: %v", err)
	}
	if result.GetState() == "" {
		return nil, nil
	}
	status := &sdk.FirmwareUpdateStatus{
		State: result.GetState(),
		Error: result.Error,
	}
	if result.Progress != nil {
		progress := int(result.GetProgress())
		status.Progress = &progress
	}
	return status, nil
}

func (m *Miner) Unpair(_ context.Context) error {
	return errUnsupported("Unpair")
}

func (m *Miner) GetDeviceMetrics(_ context.Context) (modelsV2.DeviceMetrics, error) {
	return modelsV2.DeviceMetrics{}, errUnsupported("GetDeviceMetrics")
}

func (m *Miner) GetDeviceStatus(_ context.Context) (minermodels.MinerStatus, error) {
	return minermodels.MinerStatusUnknown, errUnsupported("GetDeviceStatus")
}

func (m *Miner) GetErrors(ctx context.Context) (models.DeviceErrors, error) {
	ack, err := m.sendWithCommandTimeout(ctx, remoteGetErrorsCommandTimeout, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_GetErrors{
		GetErrors: &gatewaypb.GetErrorsAction{},
	}})
	if err != nil {
		return models.DeviceErrors{}, err
	}
	if err := ackToError(ack); err != nil {
		return models.DeviceErrors{}, err
	}

	var result gatewaypb.GetErrorsResult
	if err := proto.Unmarshal(ack.GetPayload(), &result); err != nil {
		return models.DeviceErrors{}, fleeterror.NewInternalErrorf("unmarshal get errors result: %v", err)
	}
	if err := protovalidate.Validate(&result); err != nil {
		return models.DeviceErrors{}, fleeterror.NewInternalErrorf("invalid get errors result: %v", err)
	}
	if result.GetDeviceId() != m.desc.GetDeviceIdentifier() {
		return models.DeviceErrors{}, fleeterror.NewInternalErrorf(
			"invalid get errors result: device_id %q does not match requested device %q",
			result.GetDeviceId(), m.desc.GetDeviceIdentifier())
	}
	deviceErrors, err := deviceErrorsFromResult(&result)
	if err != nil {
		return models.DeviceErrors{}, err
	}
	return deviceErrors, nil
}

func (m *Miner) GetCoolingMode(ctx context.Context) (commonpb.CoolingMode, error) {
	ack, err := m.sendWithCommandTimeout(ctx, remoteGetCoolingModeCommandTimeout, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_GetCoolingMode{
		GetCoolingMode: &gatewaypb.GetCoolingModeAction{},
	}})
	if err != nil {
		return commonpb.CoolingMode_COOLING_MODE_UNSPECIFIED, err
	}
	if err := ackToError(ack); err != nil {
		return commonpb.CoolingMode_COOLING_MODE_UNSPECIFIED, err
	}

	var result gatewaypb.GetCoolingModeResult
	if err := proto.Unmarshal(ack.GetPayload(), &result); err != nil {
		return commonpb.CoolingMode_COOLING_MODE_UNSPECIFIED, fleeterror.NewInternalErrorf("unmarshal get cooling mode result: %v", err)
	}
	if err := protovalidate.Validate(&result); err != nil {
		return commonpb.CoolingMode_COOLING_MODE_UNSPECIFIED, fleeterror.NewInternalErrorf("invalid get cooling mode result: %v", err)
	}
	return result.GetMode(), nil
}

func (m *Miner) GetMiningPools(ctx context.Context) ([]interfaces.MinerConfiguredPool, error) {
	ack, err := m.send(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_GetMiningPools{
		GetMiningPools: &gatewaypb.GetMiningPoolsAction{},
	}})
	if err != nil {
		return nil, err
	}
	if err := ackToError(ack); err != nil {
		return nil, err
	}

	var result gatewaypb.GetMiningPoolsResult
	if err := proto.Unmarshal(ack.GetPayload(), &result); err != nil {
		return nil, fleeterror.NewInternalErrorf("unmarshal get mining pools result: %v", err)
	}
	if err := protovalidate.Validate(&result); err != nil {
		return nil, fleeterror.NewInternalErrorf("invalid get mining pools result: %v", err)
	}
	for _, pool := range result.GetPools() {
		if err := sv2.ValidatePoolURL(pool.GetUrl()); err != nil {
			return nil, fleeterror.NewInternalErrorf("invalid get mining pools result: %v", err)
		}
	}

	pools := make([]interfaces.MinerConfiguredPool, 0, len(result.GetPools()))
	for _, pool := range result.GetPools() {
		pools = append(pools, interfaces.MinerConfiguredPool{
			Priority: pool.GetPriority(),
			URL:      pool.GetUrl(),
			Username: pool.GetUsername(),
		})
	}
	return pools, nil
}

func errUnsupported(op string) error {
	return fleeterror.NewUnimplementedErrorf("%s is not yet supported for fleet-node-paired miners", op)
}

func minerLogsArtifactRef(refs []*gatewaypb.CommandArtifactRef) (*gatewaypb.CommandArtifactRef, bool) {
	for _, ref := range refs {
		if ref.GetPurpose() == gatewaypb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS && ref.GetArtifactId() != "" {
			return ref, true
		}
	}
	return nil, false
}

func deviceErrorsFromResult(result *gatewaypb.GetErrorsResult) (models.DeviceErrors, error) {
	deviceID := result.GetDeviceId()
	out := models.DeviceErrors{
		DeviceID:           deviceID,
		Errors:             make([]models.ErrorMessage, 0, len(result.GetErrors())),
		Partial:            result.GetTruncated(),
		OmittedReportCount: result.GetOmittedReportCount(),
	}
	for _, report := range result.GetErrors() {
		if report.GetDeviceId() != deviceID {
			return models.DeviceErrors{}, fleeterror.NewInternalErrorf(
				"invalid get errors result: error device_id %q does not match result device_id %q",
				report.GetDeviceId(), deviceID)
		}
		// #nosec G115 -- protovalidate enforces a defined non-negative enum before conversion.
		minerError := models.MinerError(report.GetMinerError())
		errMsg := models.ErrorMessage{
			MinerError:        minerError,
			CauseSummary:      report.GetCauseSummary(),
			RecommendedAction: report.GetRecommendedAction(),
			Severity:          severityFromResult(report.GetSeverity(), minerError, deviceID),
			VendorAttributes:  report.GetVendorAttributes(),
			DeviceID:          report.GetDeviceId(),
			ComponentID:       report.ComponentId,
			ComponentType:     componentTypeFromResult(report.GetComponentType()),
			Impact:            report.GetImpact(),
			Summary:           report.GetSummary(),
			VendorCode:        clampErrorColumnValue(report.GetVendorAttributes()["vendor_code"]),
			Firmware:          clampErrorColumnValue(report.GetVendorAttributes()["firmware"]),
		}
		if report.GetFirstSeenAt() != nil {
			errMsg.FirstSeenAt = report.GetFirstSeenAt().AsTime()
		}
		if report.GetLastSeenAt() != nil {
			errMsg.LastSeenAt = report.GetLastSeenAt().AsTime()
		}
		if report.GetClosedAt() != nil {
			closedAt := report.GetClosedAt().AsTime()
			errMsg.ClosedAt = &closedAt
		}
		out.Errors = append(out.Errors, errMsg)
	}
	return out, nil
}

func severityFromResult(value errorspb.Severity, minerError models.MinerError, deviceID string) models.Severity {
	// #nosec G115 -- protovalidate enforces a defined non-negative enum before conversion.
	severity := models.Severity(value)
	if severity != models.SeverityUnspecified {
		return severity
	}
	if info, ok := models.GetMinerErrorInfo()[minerError]; ok {
		severity = info.DefaultSeverity
	} else {
		severity = models.SeverityInfo
	}
	slog.Warn("plugin emitted error with SeverityUnspecified; normalized to default severity",
		"device_id", deviceID,
		"miner_error", minerError,
		"normalized_severity", severity,
	)
	return severity
}

func clampErrorColumnValue(value string) string {
	if utf8.RuneCountInString(value) <= maxErrorColumnStringLen {
		return value
	}
	count := 0
	for i := range value {
		if count == maxErrorColumnStringLen {
			return value[:i]
		}
		count++
	}
	return value
}

func componentTypeFromResult(value errorspb.ComponentType) models.ComponentType {
	switch value {
	case errorspb.ComponentType_COMPONENT_TYPE_UNSPECIFIED:
		return models.ComponentTypeUnspecified
	case errorspb.ComponentType_COMPONENT_TYPE_PSU:
		return models.ComponentTypePSU
	case errorspb.ComponentType_COMPONENT_TYPE_HASH_BOARD:
		return models.ComponentTypeHashBoards
	case errorspb.ComponentType_COMPONENT_TYPE_FAN:
		return models.ComponentTypeFans
	case errorspb.ComponentType_COMPONENT_TYPE_CONTROL_BOARD:
		return models.ComponentTypeControlBoard
	case errorspb.ComponentType_COMPONENT_TYPE_EEPROM, errorspb.ComponentType_COMPONENT_TYPE_IO_MODULE:
		return models.ComponentTypeUnspecified
	default:
		return models.ComponentTypeUnspecified
	}
}

func validateUpdateMinerPasswordResult(result *gatewaypb.UpdateMinerPasswordResult) error {
	if err := commandresult.ValidateUpdateMinerPassword(result); err != nil {
		return fleeterror.NewFailedPreconditionErrorf("%v", err)
	}
	return nil
}

func cloneEncryptedCredentials(creds *gatewaypb.EncryptedCredentials) *gatewaypb.EncryptedCredentials {
	if creds == nil {
		return nil
	}
	return &gatewaypb.EncryptedCredentials{
		Username: append([]byte(nil), creds.GetUsername()...),
		Password: append([]byte(nil), creds.GetPassword()...),
	}
}

func miningPoolConfigsFromPayload(payload dto.UpdateMiningPoolsPayload) ([]*gatewaypb.MiningPoolWriteConfig, error) {
	if payload.ClearAll {
		if payload.DefaultPool != (dto.MiningPool{}) || payload.Backup1Pool != nil || payload.Backup2Pool != nil || payload.ReapplyCurrentPoolsWithStoredWorkerName || payload.DesiredWorkerName != "" {
			return nil, fleeterror.NewInvalidArgumentError("clearing pools cannot include pool settings")
		}
		return nil, nil
	}
	pools := make([]*gatewaypb.MiningPoolWriteConfig, 0, 3)

	pool, err := miningPoolConfigFromDTO(payload.DefaultPool, "default")
	if err != nil {
		return nil, err
	}
	pools = append(pools, pool)

	if payload.Backup1Pool != nil {
		pool, err := miningPoolConfigFromDTO(*payload.Backup1Pool, "backup1")
		if err != nil {
			return nil, err
		}
		pools = append(pools, pool)
	}
	if payload.Backup2Pool != nil {
		pool, err := miningPoolConfigFromDTO(*payload.Backup2Pool, "backup2")
		if err != nil {
			return nil, err
		}
		pools = append(pools, pool)
	}
	return pools, nil
}

func miningPoolConfigFromDTO(pool dto.MiningPool, poolName string) (*gatewaypb.MiningPoolWriteConfig, error) {
	if pool.Priority > math.MaxInt32 {
		return nil, fleeterror.NewInvalidArgumentErrorf(
			"%s pool priority %d exceeds int32 maximum", poolName, pool.Priority)
	}
	return &gatewaypb.MiningPoolWriteConfig{
		Priority: int32(pool.Priority), //nolint:gosec // G115: Priority validated above to fit in int32.
		Url:      pool.URL,
		Username: pool.Username,
		Password: proto.String(pool.Password),
	}, nil
}

// VerifyPoolsCleared keeps private firmware credentials on the node and accepts
// only an explicit, complete observation from a compatible command protocol.
func (m *Miner) VerifyPoolsCleared(ctx context.Context) (bool, error) {
	ack, err := m.send(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_VerifyPoolsCleared{
		VerifyPoolsCleared: &gatewaypb.VerifyPoolsClearedAction{},
	}})
	if err != nil {
		return false, err
	}
	if err := ackToError(ack); err != nil {
		return false, err
	}
	var result gatewaypb.VerifyPoolsClearedResult
	if err := proto.Unmarshal(ack.GetPayload(), &result); err != nil {
		return false, fleeterror.NewInternalError("invalid pool clearing observation")
	}
	if err := protovalidate.Validate(&result); err != nil {
		return false, fleeterror.NewInternalError("incomplete pool clearing observation")
	}
	return result.GetCleared(), nil
}
