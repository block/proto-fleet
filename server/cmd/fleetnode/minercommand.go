package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/deviceendpoints"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	curtailmentpb "github.com/block/proto-fleet/server/generated/grpc/curtailment/v1"
	errorspb "github.com/block/proto-fleet/server/generated/grpc/errors/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	minercommandpb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	"github.com/block/proto-fleet/server/internal/admissionctx"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/commandresult"
	fleetnodecontrol "github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/curtailmentconfig"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/passwordupdate"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/poolconfig"
	"github.com/block/proto-fleet/server/internal/domain/miner/logformat"
	minermodels "github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/sv2"
	"github.com/block/proto-fleet/server/internal/fleetnode/bootstrap"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

var (
	// minerCommandTimeout bounds a short miner command. It must stay below the server's
	// WorkerExecutionTimeout (default 30s) minus ack slack, or a slow command can be
	// retried while the node still runs it (duplicate reboot/curtail). var so tests shrink it.
	minerCommandTimeout = 25 * time.Second
	// firmwareMinerCommandTimeout stays below the server-side firmware execution
	// budget (default 15m) so fleetd has time to poll install status and reboot
	// after the node finishes the artifact download and device upload.
	firmwareMinerCommandTimeout = 10 * time.Minute
)

const (
	supportedMiningPoolSlots       = 3
	maxSupportedMiningPoolPriority = supportedMiningPoolSlots - 1
	maxGetErrorsReports            = 512
	minerLogsArtifactFilename      = "miner-logs.csv"
	commandArtifactChunkSize       = 1 << 20

	firmwareArtifactTempDirName           = "firmware-artifacts"
	firmwareArtifactTempDirPrefix         = "download-"
	maxFleetNodeFirmwareArtifactSizeBytes = 500 * 1024 * 1024
	maxConcurrentFirmwareDownloads        = 1
	maxActiveFirmwareArtifactBytes        = maxFleetNodeFirmwareArtifactSizeBytes
	minFirmwareTempFreeBytes              = 64 * 1024 * 1024
)

var firmwareDownloadCapacity = newFirmwareDownloadLimiter(maxConcurrentFirmwareDownloads, maxActiveFirmwareArtifactBytes)

// driverGetter is the plugin-manager seam the executor needs; *plugins.Manager satisfies it.
type driverGetter interface {
	GetDriverByDriverName(driverName string) (sdk.Driver, error)
}

// secretProvider builds the auth bundle to reach a miner. Production decrypts the
// opaque descriptor credential with the node-local key; tests can inject an empty
// provider for no-secret drivers.
type secretProvider interface {
	SecretBundle(target *pb.MinerConnectionDescriptor) (sdk.SecretBundle, error)
	Seal(bundle sdk.SecretBundle) (*pb.EncryptedCredentials, error)
}

// nodeSecretProvider returns an empty bundle for tests and no-secret drivers.
type nodeSecretProvider struct{}

func (nodeSecretProvider) SecretBundle(_ *pb.MinerConnectionDescriptor) (sdk.SecretBundle, error) {
	return sdk.SecretBundle{}, nil
}

func (nodeSecretProvider) Seal(_ sdk.SecretBundle) (*pb.EncryptedCredentials, error) {
	return nil, cmdErr(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "fleet node has no credential sealer configured")
}

// The Proto driver identifies all CT1 containers with this model key.
// The command descriptor carries the device class but no model name.
func ct1Capabilities(ctx context.Context, driver sdk.Driver) sdk.Capabilities {
	provider, ok := driver.(sdk.ModelCapabilitiesProvider)
	if !ok {
		return sdk.Capabilities{}
	}
	return provider.GetCapabilitiesForModel(ctx, "Proto", "CT1")
}

// A nil result means the plugin did not answer. An empty map means unsupported.
func (r *RunCmd) probeCT1Capabilities(ctx context.Context, timeout time.Duration) sdk.Capabilities {
	if r.driverGetter == nil {
		return sdk.Capabilities{}
	}
	driver, err := r.driverGetter.GetDriverByDriverName(minermodels.DriverNameProto)
	if err != nil {
		return sdk.Capabilities{}
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return ct1Capabilities(probeCtx, driver)
}

func (r *RunCmd) handleMinerCommand(ctx context.Context, client gatewayClient, stream acker, commandID string, mc *pb.MinerCommand, sessionScope []byte, logger *slog.Logger) {
	reject := func(code pb.AckCode, message string, stage sdk.WriteStage, reason sdk.WriteReason) {
		r.sendAckWithWriteEvidence(stream, commandID, code, message, nil, sdk.NewWriteEvidence(sdk.WriteNotDispatched, stage, reason), logger)
	}
	if r.driverGetter == nil || r.minerSecrets == nil {
		reject(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "fleet node has no plugins loaded", sdk.WriteStageCapability, sdk.WriteReasonUnsupported)
		return
	}
	// handleCommand validated only the outer ControlCommand; validate the inner one here.
	if vErr := protovalidate.Validate(mc); vErr != nil {
		reject(pb.AckCode_ACK_CODE_BAD_REQUEST, fmt.Sprintf("invalid miner command: %v", vErr), sdk.WriteStageValidation, sdk.WriteReasonInvalidRequest)
		return
	}
	target := mc.GetTarget()
	if err := validateDialTarget(target); err != nil {
		reject(pb.AckCode_ACK_CODE_BAD_REQUEST, err.Error(), sdk.WriteStageValidation, sdk.WriteReasonInvalidRequest)
		return
	}
	port, err := sdk.ParsePort(target.GetPort())
	if err != nil {
		reject(pb.AckCode_ACK_CODE_BAD_REQUEST, fmt.Sprintf("invalid port: %v", err), sdk.WriteStageValidation, sdk.WriteReasonInvalidRequest)
		return
	}
	driver, err := r.driverGetter.GetDriverByDriverName(target.GetDriverName())
	if err != nil {
		reject(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, fmt.Sprintf("no plugin for driver %q: %v", target.GetDriverName(), err), sdk.WriteStageCapability, sdk.WriteReasonUnsupported)
		return
	}
	bundle, err := r.minerSecrets.SecretBundle(target)
	if err != nil {
		code, msg := classifyMinerCommandError("build secret bundle", err)
		reject(code, msg, sdk.WriteStageCredentials, sdk.WriteReasonMissingCredentials)
		return
	}
	passwordUpdate, err := newPasswordUpdateCommand(r.passwordUpdatePrivateKey, target, mc)
	if err != nil {
		code, msg := classifyMinerCommandError("decrypt password update", err)
		reject(code, msg, sdk.WriteStageCredentials, sdk.WriteReasonInvalidRequest)
		return
	}
	bundle = passwordUpdate.secretBundle(target, bundle)
	curtailmentConfig, err := newCurtailmentConfigCommand(r.passwordUpdatePrivateKey, target, mc)
	if err != nil {
		code, msg := classifyMinerCommandError("decrypt curtailment config", err)
		reject(code, msg, sdk.WriteStageCredentials, sdk.WriteReasonInvalidRequest)
		return
	}

	poolConfig, err := newPoolConfigCommand(r.passwordUpdatePrivateKey, target, mc)
	if err != nil {
		code, msg := classifyMinerCommandError("decrypt pool config", err)
		reject(code, msg, sdk.WriteStageCredentials, sdk.WriteReasonInvalidRequest)
		return
	}

	groups, err := newMiningGroupsCommand(r.passwordUpdatePrivateKey, target, mc)
	if err != nil {
		code, msg := classifyMinerCommandError("prepare mining groups", err)
		reject(code, msg, sdk.WriteStageValidation, sdk.WriteReasonInvalidRequest)
		return
	}
	cmdCtx, cancel := context.WithTimeout(ctx, minerCommandActionTimeout(mc))
	defer cancel()
	if mc.GetRunDryCoolerFanReversal() != nil {
		// A generic SDK client can expose the method even when its plugin is older.
		caps := ct1Capabilities(cmdCtx, driver)
		if caps == nil {
			reject(pb.AckCode_ACK_CODE_FAILED_PRECONDITION, "Fleet Node could not check fan reversal support. Try again.", sdk.WriteStageCapability, sdk.WriteReasonReadFailed)
			return
		}
		if !caps[sdk.CapabilityFanReversal] {
			reject(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "update the Proto plugin on this Fleet Node to run a fan reversal", sdk.WriteStageCapability, sdk.WriteReasonUnsupported)
			return
		}
	}
	if recoveryEvidenceRead(mc) {
		caps := ct1Capabilities(cmdCtx, driver)
		if caps == nil {
			reject(pb.AckCode_ACK_CODE_INTERNAL, "Fleet Node could not check recovery evidence support", sdk.WriteStageCapability, sdk.WriteReasonReadFailed)
			return
		}
		if !caps[sdk.CapabilityRecoveryEvidence] {
			reject(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "update the Proto plugin on this Fleet Node to read recovery evidence", sdk.WriteStageCapability, sdk.WriteReasonUnsupported)
			return
		}
	}
	if mc.GetStreamBoardAsicReadings() != nil {
		end, ok := r.boardASICStreams.start()
		if !ok {
			r.sendAckWithPayload(stream, commandID, pb.AckCode_ACK_CODE_BUSY, "live ASIC reading capacity reached", boardASICStreamAtCapacity(), logger)
			return
		}
		defer end()
	}

	pool := r.getDeviceHandlePool()
	class, _ := fleetnodecontrol.AdmissionForMinerCommand(mc)
	isRead := class == fleetnodecontrol.CommandAdmissionDeferrableRead
	acquire := pool.acquire
	if class.UsesNonReservedSlots() {
		acquire = pool.acquireRead
	}
	lease, err := acquire()
	if err != nil {
		code, msg := classifyMinerCommandError("reserve device handle", err)
		reject(code, msg, sdk.WriteStageDispatch, sdk.WriteReasonRejected)
		return
	}

	deviceInfo := sdk.DeviceInfo{
		DeviceClass:  sdk.DeviceClass(target.GetDeviceClass()),
		Host:         target.GetIpAddress(),
		Port:         port,
		URLScheme:    target.GetUrlScheme(),
		RPCPort:      target.GetRpcPort(),
		RPCTLS:       target.GetRpcTls(),
		Endpoints:    deviceendpoints.ToSDK(target.GetEndpoints()),
		SerialNumber: target.GetSerialNumber(),
		MacAddress:   target.GetMacAddress(),
	}
	// This action addresses the controller, never a derived module or a rig.
	if mc.GetRunDryCoolerFanReversal() != nil ||
		mc.GetContainerMining() != nil ||
		mc.GetSetContainerControl() != nil ||
		mc.GetSetTankMining() != nil ||
		mc.GetSetModuleMining() != nil ||
		mc.GetSetBoardIdentify() != nil ||
		mc.GetRunContainerAlarmAction() != nil ||
		mc.GetControllerRecords() != nil ||
		mc.GetContainerPowerFeed() != nil ||
		mc.GetMiningGroups() != nil ||
		mc.GetStreamBoardAsicReadings() != nil ||
		mc.GetFrigateUpdate() != nil {
		deviceInfo.DeviceClass = sdk.DeviceClassContainer
	}
	// Each operation owns its registration, even when the driver shares a session.
	handleID := "command-" + uuid.NewString()
	result, supported, err := openPluginDevice(cmdCtx, driver, handleID, deviceInfo, bundle, sdk.DeviceOpenOptions{
		SessionScope: sessionScope,
	})
	if !supported {
		if mc.GetGetMiningPools() != nil {
			if payload, handled, err := readProtoRigPools(cmdCtx, driver, target, deviceInfo, bundle); handled {
				defer lease.release()
				r.ackMinerAction(stream, commandID, mc, payload, err, logger)
				return
			}
		}
		result, err = driver.NewDevice(cmdCtx, handleID, deviceInfo, bundle)
	}
	if err != nil {
		lease.releaseAfterFailedCreation(cmdCtx, driver, handleID, err)
		code, msg := classifyMinerCommandError("connect to miner", err)
		reject(code, msg, sdk.WriteStageBackendSelection, sdk.WriteReasonTransportFailed)
		return
	}
	dev := result.Device
	if isRead {
		// The bounded handle pool owns cleanup. A completed read must not keep
		// its control slot waiting for Close after Fleet has received its ACK.
		// Shutdown may therefore cancel an in-flight read Close; built-in
		// drivers only release local state there.
		defer lease.close(dev)
	} else {
		defer lease.closeAndWait(dev)
	}

	caps, err := commandCapabilities(cmdCtx, driver, mc)
	if err != nil {
		code, msg := classifyMinerCommandError("load driver capabilities", err)
		reject(code, msg, sdk.WriteStageCapability, sdk.WriteReasonReadFailed)
		return
	}

	if action := mc.GetStreamBoardAsicReadings(); action != nil {
		code, message, payload := runBoardASICStream(cmdCtx, stream, commandID, dev, action, logger)
		r.sendAckWithPayload(stream, commandID, code, message, payload, logger)
		return
	}
	var payload []byte
	if passwordUpdate != nil {
		payload, err = passwordUpdate.run(cmdCtx, dev, bundle, r.minerSecrets)
	} else if groups != nil {
		payload, err = groups.run(cmdCtx, dev)
	} else if poolConfig != nil {
		payload, err = poolConfig.run(cmdCtx, dev)
	} else if curtailmentConfig != nil {
		payload, err = curtailmentConfig.run(cmdCtx, dev)
	} else {
		payload, err = runMinerAction(cmdCtx, client, commandID, r.firmwareTempRootForDownloads(), caps, dev, mc)
	}
	r.ackMinerAction(stream, commandID, mc, payload, err, logger)
}

func recoveryEvidenceRead(mc *pb.MinerCommand) bool {
	records := mc.GetControllerRecords()
	if records == nil {
		return false
	}
	req, err := sdk.DecodeControllerRecordsRequest(records.GetRequest())
	return err == nil && req.Evidence != nil
}

func (r *RunCmd) ackMinerAction(stream acker, commandID string, mc *pb.MinerCommand, payload []byte, err error, logger *slog.Logger) {
	if err != nil {
		code, msg := classifyMinerActionError("execute command", mc, err)
		r.sendAckWithWriteEvidence(stream, commandID, code, msg, nil, sdk.WriteEvidence(err), logger)
		return
	}
	r.sendAckWithPayload(stream, commandID, pb.AckCode_ACK_CODE_OK, "", payload, logger)
}

// An unsupported open has no registration and permits the legacy path. A
// transport failure may have created the handle and requires normal cleanup.
func openPluginDevice(ctx context.Context, driver sdk.Driver, id string, info sdk.DeviceInfo, bundle sdk.SecretBundle, options sdk.DeviceOpenOptions) (sdk.NewDeviceResult, bool, error) {
	opener, ok := driver.(sdk.DeviceOpener)
	if !ok {
		return sdk.NewDeviceResult{}, false, nil
	}
	result, err := opener.OpenDevice(ctx, id, info, bundle, options)
	var unsupported sdk.SDKError
	if grpcstatus.Code(err) == codes.Unimplemented ||
		(errors.As(err, &unsupported) && unsupported.Code == sdk.ErrCodeUnsupportedCapability) {
		return sdk.NewDeviceResult{}, false, nil
	}
	return result, true, err
}

// readProtoRigPools skips the NewDevice status poll. handled is false when the
// command must fall back to NewDevice, including for plugins without the RPC.
func readProtoRigPools(ctx context.Context, driver sdk.Driver, target *pb.MinerConnectionDescriptor, info sdk.DeviceInfo, secret sdk.SecretBundle) (payload []byte, handled bool, err error) {
	if target.GetDriverName() != minermodels.DriverNameProto || info.DeviceClass != sdk.DeviceClassRig || (info.SerialNumber == "" && info.MacAddress == "") {
		return nil, false, nil
	}
	reader, ok := driver.(sdk.DriverPoolReader)
	if !ok {
		return nil, false, nil
	}
	pools, err := reader.ReadMiningPools(ctx, info, secret)
	if grpcstatus.Code(err) == codes.Unimplemented {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	payload, err = getMiningPoolsResultPayload(pools)
	return payload, true, err
}

type poolConfigCommand struct {
	pools    []sdk.MiningPoolConfig
	clearAll bool
}

func newPoolConfigCommand(privateKey []byte, target *pb.MinerConnectionDescriptor, mc *pb.MinerCommand) (*poolConfigCommand, error) {
	action := mc.GetUpdateMiningPools()
	if action == nil {
		return nil, nil
	}
	if len(privateKey) == 0 {
		return nil, cmdErr(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "fleet node has no pool config decryption key configured")
	}
	config, err := poolconfig.Decrypt(privateKey, action.GetEncryptedConfig(), target.GetDeviceIdentifier())
	if err != nil {
		return nil, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "%s", err.Error())
	}
	return &poolConfigCommand{pools: toSDKMiningPoolConfigs(config.GetPools()), clearAll: config.GetClearAll()}, nil
}

func (c *poolConfigCommand) run(ctx context.Context, dev sdk.Device) ([]byte, error) {
	if c.clearAll {
		_, caps, err := dev.DescribeDevice(ctx)
		if err != nil {
			return nil, sdk.WriteRefused(err, sdk.WriteStageConfigurationRead, sdk.WriteReasonReadFailed)
		}
		if !caps[sdk.CapabilityPoolClear] {
			return nil, sdk.InvalidWriteRequest(fmt.Errorf("this firmware does not support clearing all pools"))
		}
	}
	return nil, dev.UpdateMiningPools(ctx, c.pools)
}

type curtailmentConfigCommand struct {
	config sdk.CurtailmentConfig
}

func newCurtailmentConfigCommand(privateKey []byte, target *pb.MinerConnectionDescriptor, mc *pb.MinerCommand) (*curtailmentConfigCommand, error) {
	action := mc.GetApplyCurtailmentConfig()
	if action == nil {
		return nil, nil
	}
	if len(privateKey) == 0 {
		return nil, cmdErr(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "fleet node has no curtailment config decryption key configured")
	}
	config, err := curtailmentconfig.Decrypt(privateKey, action.GetEncryptedConfig(), target.GetDeviceIdentifier())
	if err != nil {
		return nil, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "%s", err.Error())
	}
	return &curtailmentConfigCommand{config: config}, nil
}

func (c *curtailmentConfigCommand) run(ctx context.Context, dev sdk.Device) ([]byte, error) {
	configurator, ok := dev.(sdk.DeviceCurtailmentConfigurator)
	if !ok {
		return nil, sdk.UnsupportedWrite("curtailment configuration")
	}
	return nil, configurator.ApplyCurtailmentConfig(ctx, c.config)
}

type passwordUpdateCommand struct {
	secret passwordupdate.Secret
}

func newPasswordUpdateCommand(privateKey []byte, target *pb.MinerConnectionDescriptor, mc *pb.MinerCommand) (*passwordUpdateCommand, error) {
	update := mc.GetUpdateMinerPassword()
	if update == nil {
		return nil, nil
	}
	secret, err := decryptUpdateMinerPasswordSecret(privateKey, target, update)
	if err != nil {
		return nil, err
	}
	return &passwordUpdateCommand{secret: secret}, nil
}

func (u *passwordUpdateCommand) secretBundle(target *pb.MinerConnectionDescriptor, bundle sdk.SecretBundle) sdk.SecretBundle {
	if u == nil {
		return bundle
	}
	if current, ok := bundle.Kind.(sdk.UsernamePassword); ok {
		return sdk.SecretBundle{
			Version: bundle.Version,
			Kind: sdk.UsernamePassword{
				Username: current.Username,
				Password: u.secret.CurrentPassword,
			},
		}
	}
	if bundle.Kind != nil {
		return bundle
	}
	if target.GetDriverName() != minermodels.DriverNameProto {
		return bundle
	}
	return sdk.SecretBundle{
		Version: credentialPayloadVersion,
		Kind: sdk.UsernamePassword{
			Username: minermodels.ProtoDefaultUsername,
			Password: u.secret.CurrentPassword,
		},
	}
}

func (u *passwordUpdateCommand) run(ctx context.Context, dev sdk.Device, bundle sdk.SecretBundle, sealer secretProvider) ([]byte, error) {
	if u == nil {
		return nil, sdk.InvalidWriteRequest(cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "encrypted password update is required"))
	}
	payload, err := updateMinerPasswordResultPayload(bundle, u.secret.NewPassword, sealer)
	if err != nil {
		return nil, sdk.WriteRefused(err, sdk.WriteStageCredentials, sdk.WriteReasonInvalidRequest)
	}
	if err := dev.UpdateMinerPassword(ctx, u.secret.CurrentPassword, u.secret.NewPassword); err != nil {
		return nil, err
	}
	return payload, nil
}

func minerCommandActionTimeout(mc *pb.MinerCommand) time.Duration {
	if mc.GetFirmwareUpdate() != nil {
		return firmwareMinerCommandTimeout
	}
	// A package copy downloads and uploads like a firmware update. Fleet waits
	// for this budget plus a margin before it sends the stage again.
	if mc.GetFrigateUpdate().GetStage() != nil {
		return firmwareMinerCommandTimeout
	}
	if mc.GetStreamBoardAsicReadings() != nil {
		return boardASICStreamNodeLifetime
	}
	return minerCommandTimeout
}

// validateDialTarget rejects descriptors the node should never dial: a non-IP, public,
// or link-local address, or a scheme the drivers can't dial. Loopback is allowed for the
// dev virtual driver; mirrors the discovery path's private-address policy.
func validateDialTarget(t *pb.MinerConnectionDescriptor) error {
	if err := validateTargetAddresses(t.GetIpAddress(), t.GetEndpoints()); err != nil {
		return err
	}
	// Restrict to schemes the dial path accepts (networking.ProtocolFromString); rejects empty/unknown.
	if _, err := networking.ProtocolFromString(t.GetUrlScheme()); err != nil {
		return fmt.Errorf("unsupported url_scheme %q", t.GetUrlScheme())
	}
	return nil
}

// Pairing and command targets share the same endpoint and private-address checks.
func validateTargetAddresses(ipAddress string, endpoints []*commonpb.DeviceEndpoint) error {
	if _, err := deviceendpoints.Key(endpoints); err != nil {
		return err
	}
	for _, controller := range endpoints {
		addr, err := netip.ParseAddr(controller.GetHost())
		if err != nil || (!addr.Unmap().IsPrivate() && !addr.Unmap().IsLoopback()) {
			return fmt.Errorf("device endpoint must use a private or loopback IP")
		}
	}

	addr, err := netip.ParseAddr(ipAddress)
	if err != nil {
		return fmt.Errorf("ip_address %q is not a valid IP", ipAddress)
	}
	if a := addr.Unmap(); !a.IsPrivate() && !a.IsLoopback() {
		return fmt.Errorf("ip_address %q is not a private or loopback address", ipAddress)
	}
	return nil
}

func commandCapabilities(ctx context.Context, driver sdk.Driver, mc *pb.MinerCommand) (sdk.Capabilities, error) {
	if _, ok := mc.GetAction().(*pb.MinerCommand_DownloadLogs); !ok {
		return nil, nil
	}
	_, caps, err := driver.DescribeDriver(ctx)
	return caps, err
}

func (r *RunCmd) firmwareTempRootForDownloads() string {
	if r.firmwareTempRoot != "" {
		return r.firmwareTempRoot
	}
	return filepath.Join(os.TempDir(), "proto-fleet-firmware")
}

func runMinerAction(ctx context.Context, client gatewayClient, commandID, firmwareTempRoot string, caps sdk.Capabilities, dev sdk.Device, mc *pb.MinerCommand) ([]byte, error) {
	switch a := mc.GetAction().(type) {
	case *pb.MinerCommand_ContainerMining:
		controller, ok := dev.(sdk.DeviceContainerMining)
		if !ok {
			return nil, sdk.UnsupportedWrite(sdk.CapabilityContainerMining)
		}
		req, err := sdk.DecodeContainerMiningRequest(a.ContainerMining.Request)
		if err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		result, err := controller.ContainerMining(ctx, req)
		if err != nil {
			return nil, err
		}
		if err := result.Validate(req); err != nil {
			return nil, err
		}
		data, err := json.Marshal(result)
		if err != nil {
			return nil, fmt.Errorf("encode container mining result: %w", err)
		}
		return data, nil
	case *pb.MinerCommand_ContainerPowerFeed:
		controller, ok := dev.(sdk.DeviceContainerPowerFeed)
		if !ok {
			return nil, sdk.UnsupportedWrite(sdk.CapabilityContainerPowerFeed)
		}
		req, err := sdk.DecodeContainerPowerFeedRequest(a.ContainerPowerFeed.Request)
		if err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		result, err := controller.ContainerPowerFeed(ctx, req)
		if err != nil {
			return nil, err
		}
		if err := result.Validate(req); err != nil {
			return nil, err
		}
		data, err := json.Marshal(result)
		if err != nil {
			return nil, fmt.Errorf("encode container power feed result: %w", err)
		}
		return data, nil
	case *pb.MinerCommand_ControllerRecords:
		reader, ok := dev.(sdk.DeviceControllerRecords)
		if !ok {
			return nil, sdk.UnsupportedWrite(sdk.CapabilityControllerRecords)
		}
		req, err := sdk.DecodeControllerRecordsRequest(a.ControllerRecords.Request)
		if err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		result, err := reader.ControllerRecords(ctx, req)
		if err != nil {
			return nil, err
		}
		result = sdk.BoundControllerRecords(result)
		if err := result.Validate(req); err != nil {
			return nil, err
		}
		data, err := sdk.EncodeControllerRecords(result)
		if err != nil {
			return nil, fmt.Errorf("encode controller records result: %w", err)
		}
		return data, nil
	case *pb.MinerCommand_SetTankMining:
		controller, ok := dev.(sdk.DeviceTankMiner)
		if !ok {
			return nil, sdk.UnsupportedWrite(sdk.CapabilityTankMining)
		}
		req := sdk.TankMiningRequest{Positions: a.SetTankMining.Positions, Mining: a.SetTankMining.Mining}
		if err := req.Validate(); err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		return nil, controller.SetTankMining(ctx, req)
	case *pb.MinerCommand_SetModuleMining:
		controller, ok := dev.(sdk.DeviceModuleMiner)
		if !ok {
			return nil, sdk.UnsupportedWrite(sdk.CapabilityModuleMining)
		}
		req := sdk.ModuleMiningRequest{Mining: a.SetModuleMining.Mining}
		for _, m := range a.SetModuleMining.Modules {
			if m == nil {
				return nil, sdk.InvalidWriteRequest(fmt.Errorf("missing module"))
			}
			req.Modules = append(req.Modules, sdk.ModuleMiningTarget{Tank: m.Tank, Module: m.Module, ReportedID: m.ReportedId})
		}
		if err := req.Validate(); err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		return nil, controller.SetModuleMining(ctx, req)
	case *pb.MinerCommand_SetBoardIdentify:
		controller, ok := dev.(sdk.DeviceBoardIdentifier)
		if !ok {
			return nil, sdk.UnsupportedWrite(sdk.CapabilityBoardIdentify)
		}
		req := sdkBoardIdentifyRequest(a.SetBoardIdentify)
		if err := req.Validate(); err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		return nil, controller.SetBoardIdentify(ctx, req)
	case *pb.MinerCommand_RunDryCoolerFanReversal:
		controller, ok := dev.(sdk.DeviceFanReverser)
		if !ok {
			return nil, sdk.UnsupportedWrite(sdk.CapabilityFanReversal)
		}
		minutes := a.RunDryCoolerFanReversal.GetDurationMinutes()
		if err := sdk.ValidateFanReversalMinutes(minutes); err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		if err := ctx.Err(); err != nil {
			return nil, sdk.WriteRefused(err, sdk.WriteStageDispatch, sdk.WriteReasonTransportFailed)
		}
		runCtx, cancel := sdk.FanReversalRunContext(ctx, sdk.FanReversalPluginTimeout(minutes))
		defer cancel()
		defer admissionctx.WatchShutdown(ctx, cancel)()
		result, err := controller.RunDryCoolerFanReversal(runCtx, minutes)
		return []byte(result), err
	case *pb.MinerCommand_RunContainerAlarmAction:
		controller, ok := dev.(sdk.DeviceContainerAlarmController)
		if !ok {
			return nil, sdk.UnsupportedWrite(sdk.CapabilityContainerAlarm)
		}
		req := sdk.ContainerAlarmRequest{Action: a.RunContainerAlarmAction.GetAction()}
		if err := req.Validate(); err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		return nil, controller.RunContainerAlarmAction(ctx, req)
	case *pb.MinerCommand_SetContainerControl:
		controller, ok := dev.(sdk.DeviceContainerController)
		if !ok {
			return nil, sdk.UnsupportedWrite(sdk.CapabilityContainerControl)
		}
		req := sdk.ContainerControlRequest{Name: a.SetContainerControl.GetName(), Enabled: a.SetContainerControl.Enabled}
		if err := req.Validate(); err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		return nil, controller.SetContainerControl(ctx, req)
	case *pb.MinerCommand_Reboot:
		return nil, dev.Reboot(ctx)
	case *pb.MinerCommand_StartMining:
		return nil, dev.StartMining(ctx)
	case *pb.MinerCommand_StopMining:
		return nil, dev.StopMining(ctx)
	case *pb.MinerCommand_BlinkLed:
		return nil, dev.BlinkLED(ctx)
	case *pb.MinerCommand_Curtail:
		level, err := toSDKCurtailLevel(a.Curtail.GetLevel())
		if err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		curtailer, ok := dev.(sdk.DeviceCurtailment)
		if !ok {
			return nil, sdk.UnsupportedWrite("curtailment")
		}
		return nil, curtailer.Curtail(ctx, sdk.CurtailRequest{Level: level})
	case *pb.MinerCommand_Uncurtail:
		curtailer, ok := dev.(sdk.DeviceCurtailment)
		if !ok {
			return nil, sdk.UnsupportedWrite("curtailment")
		}
		return nil, curtailer.Uncurtail(ctx, sdk.UncurtailRequest{})
	case *pb.MinerCommand_SetCoolingMode:
		mode, err := toSDKCoolingMode(a.SetCoolingMode.GetMode())
		if err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		return nil, dev.SetCoolingMode(ctx, mode)
	case *pb.MinerCommand_GetCoolingMode:
		mode, err := dev.GetCoolingMode(ctx)
		if err != nil {
			return nil, err
		}
		return getCoolingModeResultPayload(toProtoCoolingMode(mode))
	case *pb.MinerCommand_SetPowerTarget:
		mode, err := toSDKPerformanceMode(a.SetPowerTarget.GetPerformanceMode())
		if err != nil {
			return nil, sdk.InvalidWriteRequest(err)
		}
		return nil, dev.SetPowerTarget(ctx, mode)
	case *pb.MinerCommand_UpdateMiningPools:
		return nil, sdk.InvalidWriteRequest(cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "pool config must be decrypted before device execution"))
	case *pb.MinerCommand_VerifyPoolsCleared:
		return verifyPoolsClearedPayload(ctx, dev)
	case *pb.MinerCommand_GetMiningPools:
		pools, err := dev.GetMiningPools(ctx)
		if err != nil {
			// Firmware errors can contain private pool configuration.
			code, _ := classifyMinerCommandError("read mining pools", err)
			return nil, cmdErr(code, "get mining pools failed")
		}
		payload, err := getMiningPoolsResultPayload(pools)
		if err != nil {
			return nil, err
		}
		return payload, nil
	case *pb.MinerCommand_GetErrors:
		deviceErrors, err := dev.GetErrors(ctx)
		if err != nil {
			return nil, err
		}
		return getErrorsResultPayload(mc.GetTarget().GetDeviceIdentifier(), deviceErrors)
	case *pb.MinerCommand_DownloadLogs:
		logData, moreData, err := dev.DownloadLogs(ctx, nil, a.DownloadLogs.GetBatchLogUuid())
		if err != nil {
			return nil, err
		}
		payload, err := minerLogsArtifactPayload(logData, caps[sdk.CapabilityLogLevels])
		if err != nil {
			return nil, err
		}
		if _, err := uploadMinerLogsArtifact(ctx, client, commandID, mc.GetTarget().GetDeviceIdentifier(), payload); err != nil {
			return nil, err
		}
		if moreData {
			return nil, cmdErr(pb.AckCode_ACK_CODE_PARTIAL, "uploaded partial miner log data; retry after partial log pagination is supported")
		}
		return nil, nil
	case *pb.MinerCommand_FirmwareUpdate:
		return nil, runFirmwareUpdateAction(ctx, client, commandID, mc.GetTarget().GetDeviceIdentifier(), firmwareTempRoot, dev, a.FirmwareUpdate)
	case *pb.MinerCommand_GetFirmwareUpdateStatus:
		return getFirmwareUpdateStatusResultPayload(ctx, dev)
	case *pb.MinerCommand_FrigateUpdate:
		return runFrigateUpdateAction(ctx, client, commandID, mc.GetTarget().GetDeviceIdentifier(), firmwareTempRoot, dev, a.FrigateUpdate)
	default:
		return nil, sdk.InvalidWriteRequest(cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "unrecognized miner command action"))
	}
}

func uploadMinerLogsArtifact(ctx context.Context, client gatewayClient, commandID string, deviceIdentifier string, payload []byte) (*pb.CommandArtifactRef, error) {
	if client == nil {
		return nil, fmt.Errorf("gateway client unavailable for miner log upload")
	}
	sum := sha256.Sum256(payload)
	sha := hex.EncodeToString(sum[:])

	stream := client.UploadCommandArtifact(ctx)
	if stream == nil {
		return nil, fmt.Errorf("gateway client returned nil command artifact upload stream")
	}
	if err := stream.Send(&pb.UploadCommandArtifactRequest{Part: &pb.UploadCommandArtifactRequest_Header{
		Header: &pb.CommandArtifactUploadHeader{
			CommandId:        commandID,
			Purpose:          pb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
			Filename:         minerLogsArtifactFilename,
			SizeBytes:        int64(len(payload)),
			Sha256:           sha,
			DeviceIdentifier: deviceIdentifier,
		},
	}}); err != nil {
		return nil, fmt.Errorf("upload miner logs header: %w", err)
	}
	for offset := 0; offset < len(payload); offset += commandArtifactChunkSize {
		end := offset + commandArtifactChunkSize
		if end > len(payload) {
			end = len(payload)
		}
		if err := stream.Send(&pb.UploadCommandArtifactRequest{Part: &pb.UploadCommandArtifactRequest_Chunk{
			Chunk: &pb.CommandArtifactChunk{Data: payload[offset:end]},
		}}); err != nil {
			return nil, fmt.Errorf("upload miner logs chunk: %w", err)
		}
	}
	resp, err := stream.CloseAndReceive()
	if err != nil {
		return nil, fmt.Errorf("finish miner logs upload: %w", err)
	}
	if resp == nil || resp.Msg == nil || resp.Msg.GetArtifact() == nil {
		return nil, fmt.Errorf("miner logs upload returned no artifact")
	}
	ref := resp.Msg.GetArtifact()
	if ref.GetPurpose() != pb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS {
		return nil, fmt.Errorf("miner logs upload returned artifact purpose %s", ref.GetPurpose())
	}
	if ref.GetSizeBytes() != int64(len(payload)) {
		return nil, fmt.Errorf("miner logs upload returned size %d, want %d", ref.GetSizeBytes(), len(payload))
	}
	if ref.GetSha256() != sha {
		return nil, fmt.Errorf("miner logs upload returned sha256 %q, want %q", ref.GetSha256(), sha)
	}
	return ref, nil
}

func minerLogsArtifactPayload(logData string, includeType bool) ([]byte, error) {
	if int64(len(logData)) > logformat.MaxArtifactBytes {
		return nil, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "miner log data exceeds %d byte download limit", logformat.MaxArtifactBytes)
	}
	payload := &limitedBuffer{limit: logformat.MaxArtifactBytes}
	if err := logformat.WriteTextToCSV(payload, logData, includeType); err != nil {
		return nil, err
	}
	return payload.Bytes(), nil
}

type limitedBuffer struct {
	bytes.Buffer
	limit int64
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if int64(b.Len()+len(p)) > b.limit {
		return 0, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "miner log artifact exceeds %d byte download limit", b.limit)
	}
	n, _ := b.Buffer.Write(p)
	return n, nil
}

func decryptUpdateMinerPasswordSecret(privateKey []byte, target *pb.MinerConnectionDescriptor, action *pb.UpdateMinerPasswordAction) (passwordupdate.Secret, error) {
	if len(privateKey) == 0 {
		return passwordupdate.Secret{}, cmdErr(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "fleet node has no password update decryption key configured")
	}
	secret, err := passwordupdate.Decrypt(privateKey, action.GetEncryptedPasswordUpdate(), target.GetDeviceIdentifier())
	if err != nil {
		return passwordupdate.Secret{}, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "%s", err.Error())
	}
	return secret, nil
}

func decodePasswordUpdatePrivateKey(st *bootstrap.State) ([]byte, error) {
	if st == nil || st.EncryptionPrivateKeyHex == "" {
		return nil, fmt.Errorf("state has no password update encryption private key; re-enroll the fleet node")
	}
	privateKey, err := hex.DecodeString(st.EncryptionPrivateKeyHex)
	if err != nil {
		return nil, fmt.Errorf("decode password update encryption private key: %w", err)
	}
	if len(privateKey) != 32 {
		return nil, fmt.Errorf("password update encryption private key must be 32 bytes, got %d", len(privateKey))
	}
	return privateKey, nil
}

func updateMinerPasswordResultPayload(bundle sdk.SecretBundle, newPassword string, sealer secretProvider) ([]byte, error) {
	current, ok := bundle.Kind.(sdk.UsernamePassword)
	if !ok {
		return nil, cmdErr(pb.AckCode_ACK_CODE_UNAUTHENTICATED, "target credentials are required to update miner password")
	}
	encrypted, err := sealer.Seal(sdk.SecretBundle{
		Version: bundle.Version,
		Kind: sdk.UsernamePassword{
			Username: current.Username,
			Password: newPassword,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("seal updated miner password credentials: %w", err)
	}
	result := &pb.UpdateMinerPasswordResult{EncryptedCredentials: encrypted}
	if err := commandresult.ValidateUpdateMinerPassword(result); err != nil {
		return nil, err
	}
	payload, err := proto.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("marshal update miner password result: %w", err)
	}
	return payload, nil
}

func runFirmwareUpdateAction(ctx context.Context, client gatewayClient, commandID, deviceIdentifier, firmwareTempRoot string, dev sdk.Device, action *pb.FirmwareUpdateAction) error {
	ref := action.GetArtifact()
	if ref == nil {
		return cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "firmware artifact is required")
	}
	if err := checkCommandArtifact(ref, pb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD, "firmware artifact"); err != nil {
		return err
	}
	file, done, err := openCommandArtifact(ctx, client, commandID, deviceIdentifier, firmwareTempRoot, ref)
	if err != nil {
		return err
	}
	defer done()

	return dev.FirmwareUpdate(ctx, sdk.FirmwareFile{
		Reader:    file,
		ID:        ref.GetArtifactId(),
		Filename:  ref.GetFilename(),
		Size:      ref.GetSizeBytes(),
		SHA256:    ref.GetSha256(),
		FilePath:  file.Name(),
		RequestID: action.GetRequestId(),
	})
}

// checkCommandArtifact applies the fleet node download limits to the artifact
// of a command. name names the artifact in the error messages.
func checkCommandArtifact(ref *pb.CommandArtifactRef, purpose pb.CommandArtifactPurpose, name string) error {
	if ref.GetPurpose() != purpose {
		return cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "%s has wrong purpose: %s", name, ref.GetPurpose())
	}
	if ref.GetSizeBytes() <= 0 {
		return cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "%s size is required", name)
	}
	if ref.GetSizeBytes() > maxFleetNodeFirmwareArtifactSizeBytes {
		return cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "%s size %d exceeds fleet node limit %d", name, ref.GetSizeBytes(), maxFleetNodeFirmwareArtifactSizeBytes)
	}
	return nil
}

// openCommandArtifact downloads a checked artifact into the firmware temporary
// space and opens it. It holds download capacity until the caller calls done,
// which also closes and removes the file.
func openCommandArtifact(ctx context.Context, client gatewayClient, commandID, deviceIdentifier, firmwareTempRoot string, ref *pb.CommandArtifactRef) (*os.File, func(), error) {
	if client == nil {
		return nil, nil, cmdErr(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "fleet node gateway client is unavailable")
	}
	releaseDownload, ok := firmwareDownloadCapacity.acquire(ref.GetSizeBytes())
	if !ok {
		return nil, nil, cmdErr(pb.AckCode_ACK_CODE_BUSY, "firmware download capacity exhausted; retry shortly")
	}
	tmpPath, cleanup, err := downloadFirmwareArtifact(ctx, client, commandID, deviceIdentifier, firmwareTempRoot, ref)
	if err != nil {
		releaseDownload()
		return nil, nil, err
	}
	file, err := os.Open(tmpPath)
	if err != nil {
		cleanup()
		releaseDownload()
		return nil, nil, fmt.Errorf("open downloaded firmware: %w", err)
	}
	return file, func() {
		_ = file.Close()
		cleanup()
		releaseDownload()
	}, nil
}

type firmwareDownloadLimiter struct {
	slots       chan struct{}
	maxBytes    int64
	mu          sync.Mutex
	activeBytes int64
}

func newFirmwareDownloadLimiter(maxConcurrent int, maxBytes int64) *firmwareDownloadLimiter {
	return &firmwareDownloadLimiter{
		slots:    make(chan struct{}, maxConcurrent),
		maxBytes: maxBytes,
	}
}

func (l *firmwareDownloadLimiter) acquire(size int64) (func(), bool) {
	select {
	case l.slots <- struct{}{}:
	default:
		return nil, false
	}

	l.mu.Lock()
	if l.activeBytes+size > l.maxBytes {
		l.mu.Unlock()
		<-l.slots
		return nil, false
	}
	l.activeBytes += size
	l.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.activeBytes -= size
			l.mu.Unlock()
			<-l.slots
		})
	}, true
}

func prepareFirmwareArtifactTempRoot(root string) error {
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("remove firmware temp dir: %w", err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return fmt.Errorf("create firmware temp dir: %w", err)
	}
	return nil
}

func ensureFirmwareTempSpace(root string, artifactSize int64) error {
	freeBytes, err := firmwareTempFreeBytes(root)
	if err != nil {
		return fmt.Errorf("check firmware temp space: %w", err)
	}
	needed := artifactSize + minFirmwareTempFreeBytes
	if freeBytes < needed {
		return cmdErr(pb.AckCode_ACK_CODE_BUSY, "insufficient firmware temp space: need %d bytes, have %d bytes", needed, freeBytes)
	}
	return nil
}

func downloadFirmwareArtifact(ctx context.Context, client gatewayClient, commandID, deviceIdentifier, firmwareTempRoot string, ref *pb.CommandArtifactRef) (string, func(), error) {
	if firmwareTempRoot == "" {
		firmwareTempRoot = filepath.Join(os.TempDir(), "proto-fleet-firmware")
	}
	if err := os.MkdirAll(firmwareTempRoot, 0700); err != nil {
		return "", nil, fmt.Errorf("prepare firmware temp dir: %w", err)
	}
	if err := ensureFirmwareTempSpace(firmwareTempRoot, ref.GetSizeBytes()); err != nil {
		return "", nil, err
	}

	stream, err := client.DownloadCommandArtifact(ctx, connect.NewRequest(&pb.DownloadCommandArtifactRequest{
		CommandId:        commandID,
		Artifact:         ref,
		DeviceIdentifier: deviceIdentifier,
	}))
	if err != nil {
		return "", nil, fmt.Errorf("download firmware artifact: %w", err)
	}
	defer stream.Close()
	if !stream.Receive() {
		return "", nil, commandArtifactStreamErr(stream, "receive firmware artifact header")
	}
	if got := stream.Msg().GetHeader(); got == nil || !commandArtifactRefsEqual(got.GetArtifact(), ref) {
		return "", nil, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "firmware artifact header does not match command")
	}

	tmpDir, err := os.MkdirTemp(firmwareTempRoot, firmwareArtifactTempDirPrefix)
	if err != nil {
		return "", nil, fmt.Errorf("create firmware temp dir: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }
	filename := filepath.Base(ref.GetFilename())
	if filename == "" || filename == "." || filename == string(filepath.Separator) {
		filename = "firmware.bin"
	}
	tmpPath := filepath.Join(tmpDir, filename)
	file, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("create firmware temp file: %w", err)
	}
	fail := func(err error) (string, func(), error) {
		_ = file.Close()
		cleanup()
		return "", nil, err
	}

	hasher := sha256.New()
	var written int64
	for stream.Receive() {
		chunk := stream.Msg().GetChunk()
		if chunk == nil {
			return fail(cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "firmware artifact stream contained non-chunk message after header"))
		}
		data := chunk.GetData()
		if len(data) == 0 {
			return fail(cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "firmware artifact chunk is empty"))
		}
		n, err := file.Write(data)
		if err != nil {
			return fail(fmt.Errorf("write firmware temp file: %w", err))
		}
		if n != len(data) {
			return fail(io.ErrShortWrite)
		}
		if _, err := hasher.Write(data); err != nil {
			return fail(fmt.Errorf("hash firmware chunk: %w", err))
		}
		written += int64(len(data))
		if written > ref.GetSizeBytes() {
			return fail(cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "firmware artifact is larger than declared"))
		}
	}
	if err := commandArtifactStreamErr(stream, "receive firmware artifact chunk"); err != nil && !errors.Is(err, io.EOF) {
		return fail(err)
	}
	if err := file.Close(); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("close firmware temp file: %w", err)
	}
	if written != ref.GetSizeBytes() {
		cleanup()
		return "", nil, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "firmware artifact size mismatch: declared %d bytes, received %d bytes", ref.GetSizeBytes(), written)
	}
	if actual := hex.EncodeToString(hasher.Sum(nil)); actual != ref.GetSha256() {
		cleanup()
		return "", nil, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "firmware artifact sha256 mismatch")
	}
	return tmpPath, cleanup, nil
}

func commandArtifactStreamErr(stream *connect.ServerStreamForClient[pb.DownloadCommandArtifactResponse], stage string) error {
	if err := stream.Err(); err != nil {
		return fmt.Errorf("%s: %w", stage, err)
	}
	return io.EOF
}

func commandArtifactRefsEqual(a, b *pb.CommandArtifactRef) bool {
	return a.GetArtifactId() == b.GetArtifactId() &&
		a.GetPurpose() == b.GetPurpose() &&
		a.GetFilename() == b.GetFilename() &&
		a.GetSizeBytes() == b.GetSizeBytes() &&
		a.GetSha256() == b.GetSha256()
}

func toSDKMiningPoolConfigs(pools []*pb.MiningPoolWriteConfig) []sdk.MiningPoolConfig {
	sdkPools := make([]sdk.MiningPoolConfig, 0, len(pools))
	for _, pool := range pools {
		sdkPools = append(sdkPools, sdk.MiningPoolConfig{
			Priority:   pool.GetPriority(),
			URL:        pool.GetUrl(),
			WorkerName: pool.GetUsername(),
			Password:   pool.GetPassword(),
		})
	}
	return sdkPools
}

func getMiningPoolsResultPayload(pools []sdk.ConfiguredPool) ([]byte, error) {
	result := &pb.GetMiningPoolsResult{Pools: miningPoolConfigsFromSDK(pools)}
	if err := validateGetMiningPoolsResult(result); err != nil {
		return nil, err
	}
	payload, err := proto.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("marshal get mining pools result: %w", err)
	}
	return payload, nil
}

func validateGetMiningPoolsResult(result *pb.GetMiningPoolsResult) error {
	if err := protovalidate.Validate(result); err != nil {
		return fmt.Errorf("invalid get mining pools result: %w", err)
	}
	for _, pool := range result.GetPools() {
		if err := sv2.ValidatePoolURL(pool.GetUrl()); err != nil {
			return fmt.Errorf("invalid get mining pools result: %w", err)
		}
	}
	return nil
}

func getCoolingModeResultPayload(mode commonpb.CoolingMode) ([]byte, error) {
	result := &pb.GetCoolingModeResult{Mode: mode}
	if err := protovalidate.Validate(result); err != nil {
		return nil, fmt.Errorf("invalid get cooling mode result: %w", err)
	}
	payload, err := proto.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("marshal get cooling mode result: %w", err)
	}
	return payload, nil
}

func getFirmwareUpdateStatusResultPayload(ctx context.Context, dev sdk.Device) ([]byte, error) {
	provider, ok := dev.(sdk.FirmwareUpdateStatusProvider)
	if !ok {
		return nil, nil
	}
	status, err := provider.GetFirmwareUpdateStatus(ctx)
	if err != nil {
		return nil, err
	}
	if status == nil {
		return nil, nil
	}
	result, err := firmwareUpdateStatusResultFromSDK(status)
	if err != nil {
		return nil, err
	}
	if err := protovalidate.Validate(result); err != nil {
		return nil, fmt.Errorf("invalid firmware update status result: %w", err)
	}
	payload, err := proto.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("marshal firmware update status result: %w", err)
	}
	return payload, nil
}

func firmwareUpdateStatusResultFromSDK(status *sdk.FirmwareUpdateStatus) (*pb.FirmwareUpdateStatusResult, error) {
	result := &pb.FirmwareUpdateStatusResult{
		State: status.State,
		Error: status.Error,
	}
	if status.Progress != nil {
		const (
			minInt32 = -1 << 31
			maxInt32 = 1<<31 - 1
		)
		if *status.Progress < minInt32 || *status.Progress > maxInt32 {
			return nil, fmt.Errorf("firmware update progress %d is outside int32 range", *status.Progress)
		}
		progress := int32(*status.Progress)
		result.Progress = &progress
	}
	return result, nil
}

func miningPoolConfigsFromSDK(pools []sdk.ConfiguredPool) []*pb.MiningPoolConfig {
	var defaultPool, backup1Pool, backup2Pool *pb.MiningPoolConfig
	for _, pool := range pools {
		config := &pb.MiningPoolConfig{
			Priority: pool.Priority,
			Url:      pool.URL,
			Username: pool.Username,
		}
		switch pool.Priority {
		case 0:
			if defaultPool == nil {
				defaultPool = config
			}
		case 1:
			if backup1Pool == nil {
				backup1Pool = config
			}
		case 2:
			if backup2Pool == nil {
				backup2Pool = config
			}
		default:
			if pool.Priority > maxSupportedMiningPoolPriority {
				continue
			}
			return []*pb.MiningPoolConfig{config}
		}
	}

	configured := make([]*pb.MiningPoolConfig, 0, supportedMiningPoolSlots)
	for _, pool := range []*pb.MiningPoolConfig{defaultPool, backup1Pool, backup2Pool} {
		if pool != nil {
			configured = append(configured, pool)
		}
	}
	return configured
}

func getErrorsResultPayload(targetDeviceID string, deviceErrors sdk.DeviceErrors) ([]byte, error) {
	result, err := getErrorsResultFromSDK(targetDeviceID, deviceErrors)
	if err != nil {
		return nil, err
	}
	if err := protovalidate.Validate(result); err != nil {
		return nil, fmt.Errorf("invalid get errors result: %w", err)
	}
	payload, err := proto.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("marshal get errors result: %w", err)
	}
	if len(payload) <= maxCommandResultPayloadBytes {
		return payload, nil
	}
	return truncateGetErrorsResultPayload(result)
}

func getErrorsResultFromSDK(targetDeviceID string, deviceErrors sdk.DeviceErrors) (*pb.GetErrorsResult, error) {
	pluginErrors := deviceErrors.Errors
	omittedReports := 0
	if len(pluginErrors) > maxGetErrorsReports {
		omittedReports = len(pluginErrors) - maxGetErrorsReports
		pluginErrors = pluginErrors[:maxGetErrorsReports]
	}
	result := &pb.GetErrorsResult{
		DeviceId:           targetDeviceID,
		Errors:             make([]*pb.MinerErrorReport, 0, len(pluginErrors)),
		Truncated:          omittedReports > 0,
		OmittedReportCount: uint32(omittedReports), // #nosec G115 -- omittedReports <= len(pluginErrors), bounded by memory.
	}
	for _, sdkErr := range pluginErrors {
		report := &pb.MinerErrorReport{
			MinerError:        errorspb.MinerError(sdkErr.MinerError),
			CauseSummary:      sdkErr.CauseSummary,
			RecommendedAction: sdkErr.RecommendedAction,
			Severity:          errorspb.Severity(sdkErr.Severity),
			VendorAttributes:  sdkErr.VendorAttributes,
			DeviceId:          targetDeviceID,
			ComponentId:       sdkErr.ComponentID,
			Impact:            sdkErr.Impact,
			Summary:           sdkErr.Summary,
			ComponentType:     errorspb.ComponentType(sdkErr.ComponentType),
		}
		if !sdkErr.FirstSeenAt.IsZero() {
			report.FirstSeenAt = timestamppb.New(sdkErr.FirstSeenAt)
		}
		if !sdkErr.LastSeenAt.IsZero() {
			report.LastSeenAt = timestamppb.New(sdkErr.LastSeenAt)
		}
		if sdkErr.ClosedAt != nil && !sdkErr.ClosedAt.IsZero() {
			report.ClosedAt = timestamppb.New(*sdkErr.ClosedAt)
		}
		result.Errors = append(result.Errors, report)
	}
	return result, nil
}

func truncateGetErrorsResultPayload(result *pb.GetErrorsResult) ([]byte, error) {
	originalCount := len(result.GetErrors()) + int(result.GetOmittedReportCount())
	low, high := 0, len(result.GetErrors())
	var best []byte
	for low <= high {
		mid := (low + high) / 2
		candidate := &pb.GetErrorsResult{
			DeviceId:           result.GetDeviceId(),
			Errors:             result.GetErrors()[:mid],
			Truncated:          mid < originalCount,
			OmittedReportCount: uint32(originalCount - mid), // #nosec G115 -- originalCount is bounded by the plugin response slice length.
		}
		payload, err := proto.Marshal(candidate)
		if err != nil {
			return nil, fmt.Errorf("marshal truncated get errors result: %w", err)
		}
		if len(payload) <= maxCommandResultPayloadBytes {
			best = payload
			low = mid + 1
			continue
		}
		high = mid - 1
	}
	if best == nil {
		empty := &pb.GetErrorsResult{
			DeviceId:           result.GetDeviceId(),
			Truncated:          true,
			OmittedReportCount: uint32(originalCount), // #nosec G115 -- originalCount is bounded by the plugin response slice length.
		}
		payload, err := proto.Marshal(empty)
		if err != nil {
			return nil, fmt.Errorf("marshal empty get errors result: %w", err)
		}
		if len(payload) > maxCommandResultPayloadBytes {
			return nil, cmdErr(pb.AckCode_ACK_CODE_PARTIAL, "get errors result metadata exceeds ack payload limit")
		}
		return payload, nil
	}
	return best, nil
}

// Reject undefined / non-actionable (UNSPECIFIED) enum values with BAD_REQUEST rather
// than casting them to a plugin. if/else (not switch) to sidestep the exhaustive linter.
func toSDKCoolingMode(m commonpb.CoolingMode) (sdk.CoolingMode, error) {
	if m == commonpb.CoolingMode_COOLING_MODE_AIR_COOLED {
		return sdk.CoolingModeAirCooled, nil
	}
	if m == commonpb.CoolingMode_COOLING_MODE_IMMERSION_COOLED {
		return sdk.CoolingModeImmersionCooled, nil
	}
	if m == commonpb.CoolingMode_COOLING_MODE_MANUAL {
		return sdk.CoolingModeManual, nil
	}
	return sdk.CoolingModeUnspecified, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "unsupported cooling mode: %s", m)
}

func toProtoCoolingMode(m sdk.CoolingMode) commonpb.CoolingMode {
	switch m {
	case sdk.CoolingModeAirCooled:
		return commonpb.CoolingMode_COOLING_MODE_AIR_COOLED
	case sdk.CoolingModeImmersionCooled:
		return commonpb.CoolingMode_COOLING_MODE_IMMERSION_COOLED
	case sdk.CoolingModeManual:
		return commonpb.CoolingMode_COOLING_MODE_MANUAL
	case sdk.CoolingModeUnspecified:
		return commonpb.CoolingMode_COOLING_MODE_UNSPECIFIED
	default:
		return commonpb.CoolingMode_COOLING_MODE_UNSPECIFIED
	}
}

func toSDKPerformanceMode(m minercommandpb.PerformanceMode) (sdk.PerformanceMode, error) {
	if m == minercommandpb.PerformanceMode_PERFORMANCE_MODE_MAXIMUM_HASHRATE {
		return sdk.PerformanceModeMaximumHashrate, nil
	}
	if m == minercommandpb.PerformanceMode_PERFORMANCE_MODE_EFFICIENCY {
		return sdk.PerformanceModeEfficiency, nil
	}
	return sdk.PerformanceModeUnspecified, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "unsupported performance mode: %s", m)
}

func toSDKCurtailLevel(l curtailmentpb.CurtailmentLevel) (sdk.CurtailLevel, error) {
	if l == curtailmentpb.CurtailmentLevel_CURTAILMENT_LEVEL_EFFICIENCY {
		return sdk.CurtailLevelEfficiency, nil
	}
	if l == curtailmentpb.CurtailmentLevel_CURTAILMENT_LEVEL_FULL {
		return sdk.CurtailLevelFull, nil
	}
	return sdk.CurtailLevelUnspecified, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "unsupported curtail level: %s", l)
}

// classifyMinerCommandError maps an SDK/plugin error to an ack code so the server reacts
// right (evict on auth, permanent-fail on unimplemented). if/else to dodge the exhaustive linter.
func classifyMinerCommandError(stage string, err error) (pb.AckCode, string) {
	msg := fmt.Sprintf("%s: %v", stage, err)
	// A typed command error (e.g. an undefined enum) carries its own ack code.
	var ce *commandError
	if errors.As(err, &ce) {
		return ce.code, msg
	}
	var sdkErr sdk.SDKError
	if errors.As(err, &sdkErr) {
		if sdkErr.Code == sdk.ErrCodeAuthenticationFailed {
			return pb.AckCode_ACK_CODE_UNAUTHENTICATED, msg
		}
		if sdkErr.Code == sdk.ErrCodeUnsupportedCapability || sdkErr.Code == sdk.ErrCodeCurtailCapabilityNotSupported {
			return pb.AckCode_ACK_CODE_UNIMPLEMENTED, msg
		}
	}
	if st, ok := grpcstatus.FromError(err); ok {
		if st.Code() == codes.Unauthenticated {
			return pb.AckCode_ACK_CODE_UNAUTHENTICATED, msg
		}
		if st.Code() == codes.Unimplemented {
			return pb.AckCode_ACK_CODE_UNIMPLEMENTED, msg
		}
	}
	return pb.AckCode_ACK_CODE_INTERNAL, msg
}

func classifyMinerActionError(stage string, mc *pb.MinerCommand, err error) (pb.AckCode, string) {
	code, msg := classifyMinerCommandError(stage, err)
	st, ok := grpcstatus.FromError(err)
	if !ok {
		return code, msg
	}
	// Keep the controller's reason when it confirms that a command did not start.
	refused := sdk.WriteEvidence(err).GetReason() == sdk.WriteNotDispatched
	if code == pb.AckCode_ACK_CODE_INTERNAL && mc.GetRunDryCoolerFanReversal() != nil && refused {
		if st.Code() == codes.InvalidArgument {
			return pb.AckCode_ACK_CODE_BAD_REQUEST, "Choose a duration from 3 to 10 minutes."
		}
		if st.Code() == codes.PermissionDenied {
			return pb.AckCode_ACK_CODE_FORBIDDEN, "The controller denied the fan reversal request."
		}
		if st.Code() == codes.FailedPrecondition {
			return pb.AckCode_ACK_CODE_FAILED_PRECONDITION, sdk.FanReversalRefusal(st.Message())
		}
	}
	if code == pb.AckCode_ACK_CODE_INTERNAL && st.Code() == codes.FailedPrecondition {
		if mc.GetContainerPowerFeed() != nil && refused {
			return pb.AckCode_ACK_CODE_FAILED_PRECONDITION, "container power feed: " + st.Message()
		}
		if mc.GetContainerMining() != nil && refused {
			return pb.AckCode_ACK_CODE_FAILED_PRECONDITION, "container mining: " + st.Message()
		}
		if mc.GetUpdateMinerPassword() != nil {
			return pb.AckCode_ACK_CODE_UNAUTHENTICATED, msg
		}
	}
	return code, msg
}

// This observation must never use the ordinary gateway pool projection: that
// projection truncates slots and intentionally omits private stored credentials.
func verifyPoolsClearedPayload(ctx context.Context, dev sdk.Device) ([]byte, error) {
	reader, ok := dev.(sdk.DeviceStoredPoolReader)
	if !ok {
		return nil, sdk.NewErrUnsupportedCapability("complete stored pool readback")
	}
	stored, err := reader.GetStoredMiningPools(ctx)
	if err != nil {
		return nil, poolClearingObservationError(err)
	}
	runtime, err := dev.GetMiningPools(ctx)
	if err != nil {
		return nil, poolClearingObservationError(err)
	}
	cleared := true
	for _, pool := range stored {
		if pool.URL != "" || pool.Username != "" || pool.Password != nil && *pool.Password != "" {
			cleared = false
			continue
		}
		if pool.Password == nil {
			return nil, cmdErr(pb.AckCode_ACK_CODE_INTERNAL, "stored pool credentials could not be verified")
		}
	}
	for _, pool := range runtime {
		if pool.URL != "" || pool.Username != "" {
			cleared = false
		}
	}
	payload, err := proto.Marshal(&pb.VerifyPoolsClearedResult{Cleared: &cleared})
	if err != nil {
		return nil, fmt.Errorf("marshal pool clearing observation: %w", err)
	}
	return payload, nil
}

func poolClearingObservationError(err error) error {
	// Driver errors can echo credentials. Preserve classification, never text.
	code, _ := classifyMinerCommandError("pool clearing observation", err)
	return cmdErr(code, "complete pool clearing observation is unavailable")
}
