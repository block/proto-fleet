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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	curtailmentpb "github.com/block/proto-fleet/server/generated/grpc/curtailment/v1"
	errorspb "github.com/block/proto-fleet/server/generated/grpc/errors/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1/fleetnodegatewayv1connect"
	minercommandpb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/curtailmentconfig"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/passwordupdate"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/poolconfig"
	"github.com/block/proto-fleet/server/internal/domain/miner/logformat"
	minermodels "github.com/block/proto-fleet/server/internal/domain/miner/models"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	sdkerrors "github.com/block/proto-fleet/server/sdk/v1/errors"
	"github.com/block/proto-fleet/server/sdk/v1/mocks"
)

type captureAcker struct {
	mu   sync.Mutex
	acks []*pb.ControlAck
}

func (c *captureAcker) Send(req *pb.ControlStreamRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if a := req.GetAck(); a != nil {
		c.acks = append(c.acks, a)
	}
	return nil
}

func (c *captureAcker) only(t *testing.T) *pb.ControlAck {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	require.Len(t, c.acks, 1, "expected exactly one ack")
	return c.acks[0]
}

type fakeDriverGetter struct {
	d   sdk.Driver
	err error
}

func (f fakeDriverGetter) GetDriverByDriverName(string) (sdk.Driver, error) { return f.d, f.err }

type failingSealProvider struct {
	bundle sdk.SecretBundle
}

func (f failingSealProvider) SecretBundle(*pb.MinerConnectionDescriptor) (sdk.SecretBundle, error) {
	return f.bundle, nil
}

func (f failingSealProvider) Seal(sdk.SecretBundle) (*pb.EncryptedCredentials, error) {
	return nil, errors.New("seal failed")
}

type firmwareStatusDevice struct {
	sdk.Device
	status *sdk.FirmwareUpdateStatus
	err    error
}

func (d firmwareStatusDevice) GetFirmwareUpdateStatus(context.Context) (*sdk.FirmwareUpdateStatus, error) {
	return d.status, d.err
}

type curtailmentConfigDevice struct {
	sdk.Device
	config sdk.CurtailmentConfig
}

func (d *curtailmentConfigDevice) ApplyCurtailmentConfig(_ context.Context, config sdk.CurtailmentConfig) error {
	d.config = config
	return nil
}

// withTarget stamps a standard descriptor onto a command built with just an action.
func withTarget(mc *pb.MinerCommand) *pb.MinerCommand {
	mc.Target = &pb.MinerConnectionDescriptor{
		DeviceIdentifier: "dev-1", DriverName: "virtual",
		IpAddress: "10.0.0.5", Port: "4028", UrlScheme: "http",
	}
	return mc
}

func firmwareRef(id, filename string, payload []byte) *pb.CommandArtifactRef {
	sum := sha256.Sum256(payload)
	return &pb.CommandArtifactRef{
		ArtifactId: id,
		Purpose:    pb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_FIRMWARE_PAYLOAD,
		Filename:   filename,
		SizeBytes:  int64(len(payload)),
		Sha256:     hex.EncodeToString(sum[:]),
	}
}

type firmwareDownloadGateway struct {
	fleetnodegatewayv1connect.UnimplementedFleetNodeGatewayServiceHandler
	ref      *pb.CommandArtifactRef
	payload  []byte
	request  *pb.DownloadCommandArtifactRequest
	sendData []byte
}

func (g *firmwareDownloadGateway) DownloadCommandArtifact(_ context.Context, req *connect.Request[pb.DownloadCommandArtifactRequest], stream *connect.ServerStream[pb.DownloadCommandArtifactResponse]) error {
	g.request = req.Msg
	if err := stream.Send(&pb.DownloadCommandArtifactResponse{Part: &pb.DownloadCommandArtifactResponse_Header{
		Header: &pb.CommandArtifactDownloadHeader{Artifact: g.ref},
	}}); err != nil {
		return fmt.Errorf("send firmware artifact header: %w", err)
	}
	data := g.payload
	if g.sendData != nil {
		data = g.sendData
	}
	if err := stream.Send(&pb.DownloadCommandArtifactResponse{Part: &pb.DownloadCommandArtifactResponse_Chunk{
		Chunk: &pb.CommandArtifactChunk{Data: data},
	}}); err != nil {
		return fmt.Errorf("send firmware artifact chunk: %w", err)
	}
	return nil
}

func newFirmwareDownloadClient(t *testing.T, h *firmwareDownloadGateway) gatewayClient {
	t.Helper()
	path, handler := fleetnodegatewayv1connect.NewFleetNodeGatewayServiceHandler(h)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return fleetnodegatewayv1connect.NewFleetNodeGatewayServiceClient(srv.Client(), srv.URL)
}

func TestMinerCommandActionTimeoutUsesFirmwareBudget(t *testing.T) {
	assert.Equal(t, minerCommandTimeout, minerCommandActionTimeout(withTarget(&pb.MinerCommand{
		Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}},
	})))
	assert.Equal(t, firmwareMinerCommandTimeout, minerCommandActionTimeout(withTarget(&pb.MinerCommand{
		Action: &pb.MinerCommand_FirmwareUpdate{FirmwareUpdate: &pb.FirmwareUpdateAction{Artifact: firmwareRef("firmware-1", "update.swu", []byte("firmware"))}},
	})))
	assert.LessOrEqual(t, firmwareMinerCommandTimeout+5*time.Minute, 15*time.Minute)
}

func TestHandleMinerCommand_ExecutesAndAcksOK(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().Reboot(gomock.Any()).Return(nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}}}), nil, discardLogger(t))

	// Assert
	got := ack.only(t)
	assert.Equal(t, "cmd-1", got.GetCommandId())
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	assert.True(t, got.GetSucceeded())
}

func TestHandleMinerCommand_DecryptsTargetCredential(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().Reboot(gomock.Any()).Return(nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	codec := &credentialCodec{key: bytes.Repeat([]byte{2}, credentialKeySize)}
	encrypted, err := codec.Seal(sdk.SecretBundle{
		Version: "v1",
		Kind:    sdk.UsernamePassword{Username: "root", Password: "hunter2"},
	})
	require.NoError(t, err)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ sdk.DeviceInfo, secret sdk.SecretBundle) (sdk.NewDeviceResult, error) {
			assert.Equal(t, sdk.UsernamePassword{Username: "root", Password: "hunter2"}, secret.Kind)
			return sdk.NewDeviceResult{Device: dev}, nil
		})
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: codec}
	ack := &captureAcker{}
	mc := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}}})
	mc.Target.CredentialUsername = encrypted.GetUsername()
	mc.Target.CredentialPassword = encrypted.GetPassword()

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1", mc, nil, discardLogger(t))

	// Assert
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, ack.only(t).GetCode())
}

func TestHandleMinerCommand_InvalidTargetCredentialAcksUnauthenticated(t *testing.T) {
	// Arrange: the credential bytes cannot be decrypted with this node's key.
	ctrl := gomock.NewController(t)
	r := &RunCmd{
		driverGetter: fakeDriverGetter{d: mocks.NewMockDriver(ctrl)},
		minerSecrets: &credentialCodec{key: bytes.Repeat([]byte{3}, credentialKeySize)},
	}
	ack := &captureAcker{}
	mc := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}}})
	mc.Target.CredentialUsername = []byte("not-a-valid-credential")
	mc.Target.CredentialPassword = []byte("not-a-valid-credential")

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1", mc, nil, discardLogger(t))

	// Assert: rejected before the driver is dialed.
	assert.Equal(t, pb.AckCode_ACK_CODE_UNAUTHENTICATED, ack.only(t).GetCode())
}

func TestHandleMinerCommand_WrongKeyTargetCredentialAcksUnauthenticated(t *testing.T) {
	// Arrange: the credential bytes are well-formed, but sealed by another node key.
	ctrl := gomock.NewController(t)
	sealingCodec := &credentialCodec{key: bytes.Repeat([]byte{4}, credentialKeySize)}
	encrypted, err := sealingCodec.Seal(sdk.SecretBundle{
		Version: "v1",
		Kind:    sdk.UsernamePassword{Username: "root", Password: "hunter2"},
	})
	require.NoError(t, err)
	r := &RunCmd{
		driverGetter: fakeDriverGetter{d: mocks.NewMockDriver(ctrl)},
		minerSecrets: &credentialCodec{key: bytes.Repeat([]byte{5}, credentialKeySize)},
	}
	ack := &captureAcker{}
	mc := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}}})
	mc.Target.CredentialUsername = encrypted.GetUsername()
	mc.Target.CredentialPassword = encrypted.GetPassword()

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1", mc, nil, discardLogger(t))

	// Assert: rejected before the driver is dialed.
	assert.Equal(t, pb.AckCode_ACK_CODE_UNAUTHENTICATED, ack.only(t).GetCode())
}

func TestHandleMinerCommand_ConvertsCoolingMode(t *testing.T) {
	// Arrange: the proto cooling enum must map to the matching SDK value.
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().SetCoolingMode(gomock.Any(), sdk.CoolingModeImmersionCooled).Return(nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_SetCoolingMode{SetCoolingMode: &pb.SetCoolingModeAction{Mode: commonpb.CoolingMode_COOLING_MODE_IMMERSION_COOLED}}}), nil, discardLogger(t))

	// Assert
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, ack.only(t).GetCode())
}

func TestHandleMinerCommand_GetsCoolingMode(t *testing.T) {
	// Arrange: the SDK cooling enum must map back to the shared proto value.
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().GetCoolingMode(gomock.Any()).Return(sdk.CoolingModeImmersionCooled, nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetCoolingMode{GetCoolingMode: &pb.GetCoolingModeAction{}}}), nil, discardLogger(t))

	require.Eventually(t, func() bool { return len(r.getDeviceHandlePool().slots) == 0 }, time.Second, time.Millisecond)

	// Assert
	got := ack.only(t)
	require.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	var result pb.GetCoolingModeResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	assert.Equal(t, commonpb.CoolingMode_COOLING_MODE_IMMERSION_COOLED, result.GetMode())
}

func TestHandleMinerCommand_UpdatesMiningPools(t *testing.T) {
	// Arrange
	poolPassword := fmt.Sprintf("pool-credential-%s", t.Name())
	public, private, err := passwordupdate.GenerateKeypair()
	require.NoError(t, err)
	encrypted, err := poolconfig.Encrypt(public, "dev-1", &pb.MiningPoolWriteConfiguration{Pools: []*pb.MiningPoolWriteConfig{
		{Priority: 0, Url: "stratum+tcp://pool1.example.com:3333", Username: "worker1", Password: proto.String(poolPassword)},
		{Priority: 1, Url: "stratum+tcp://pool2.example.com:3333", Username: "worker2", Password: proto.String("")},
	}})
	require.NoError(t, err)
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().
		UpdateMiningPools(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, pools []sdk.MiningPoolConfig) error {
			require.Len(t, pools, 2)
			assert.Equal(t, int32(0), pools[0].Priority)
			assert.Equal(t, "stratum+tcp://pool1.example.com:3333", pools[0].URL)
			assert.Equal(t, "worker1", pools[0].WorkerName)
			assert.Equal(t, poolPassword, pools[0].Password)
			assert.Equal(t, int32(1), pools[1].Priority)
			assert.Equal(t, "stratum+tcp://pool2.example.com:3333", pools[1].URL)
			assert.Equal(t, "worker2", pools[1].WorkerName)
			assert.Empty(t, pools[1].Password)
			for _, format := range []string{"%v", "%+v", "%#v"} {
				assert.NotContains(t, fmt.Sprintf(format, pools), poolPassword)
			}
			encoded, err := json.Marshal(pools)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), poolPassword)
			var output strings.Builder
			slog.New(slog.NewJSONHandler(&output, nil)).Info("pool write", "pools", pools)
			assert.NotContains(t, output.String(), poolPassword)
			return nil
		})
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}, passwordUpdatePrivateKey: private}
	ack := &captureAcker{}
	var output strings.Builder
	logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMiningPools{UpdateMiningPools: &pb.UpdateMiningPoolsAction{
			EncryptedConfig: encrypted,
		}}}), nil, logger)

	// Assert
	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	assert.True(t, got.GetSucceeded())
	assert.Empty(t, got.GetPayload())
	assert.NotContains(t, output.String(), poolPassword)
}

func TestHandleMinerCommand_UpdateMinerPasswordReturnsEncryptedCredentials(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().
		UpdateMinerPassword(gomock.Any(), "old-password", "new-password").
		Return(nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	codec := &credentialCodec{key: bytes.Repeat([]byte{6}, credentialKeySize)}
	encrypted, err := codec.Seal(sdk.SecretBundle{
		Version: "v1",
		Kind:    sdk.UsernamePassword{Username: "root", Password: "old-password"},
	})
	require.NoError(t, err)

	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	action, privateKey := encryptedPasswordUpdateAction(t, "old-password", "new-password")
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: codec, passwordUpdatePrivateKey: privateKey}
	ack := &captureAcker{}
	mc := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMinerPassword{
		UpdateMinerPassword: action,
	}})
	mc.Target.CredentialUsername = encrypted.GetUsername()
	mc.Target.CredentialPassword = encrypted.GetPassword()

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1", mc, nil, discardLogger(t))

	// Assert
	got := ack.only(t)
	require.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	var result pb.UpdateMinerPasswordResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	bundle, err := codec.Open(result.GetEncryptedCredentials())
	require.NoError(t, err)
	assert.Equal(t, sdk.UsernamePassword{Username: "root", Password: "new-password"}, bundle.Kind)
}

func TestHandleMinerCommand_UpdateMinerPasswordDialsWithCurrentPassword(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().
		UpdateMinerPassword(gomock.Any(), "current-password", "new-password").
		Return(nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	codec := &credentialCodec{key: bytes.Repeat([]byte{4}, credentialKeySize)}
	encrypted, err := codec.Seal(sdk.SecretBundle{
		Version: "v1",
		Kind:    sdk.UsernamePassword{Username: "root", Password: "stale-stored-password"},
	})
	require.NoError(t, err)

	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().
		NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ sdk.DeviceInfo, secret sdk.SecretBundle) (sdk.NewDeviceResult, error) {
			assert.Equal(t, sdk.UsernamePassword{Username: "root", Password: "current-password"}, secret.Kind)
			return sdk.NewDeviceResult{Device: dev}, nil
		})
	action, privateKey := encryptedPasswordUpdateAction(t, "current-password", "new-password")
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: codec, passwordUpdatePrivateKey: privateKey}
	ack := &captureAcker{}
	mc := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMinerPassword{
		UpdateMinerPassword: action,
	}})
	mc.Target.CredentialUsername = encrypted.GetUsername()
	mc.Target.CredentialPassword = encrypted.GetPassword()

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1", mc, nil, discardLogger(t))

	// Assert
	got := ack.only(t)
	require.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	var result pb.UpdateMinerPasswordResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	bundle, err := codec.Open(result.GetEncryptedCredentials())
	require.NoError(t, err)
	assert.Equal(t, sdk.UsernamePassword{Username: "root", Password: "new-password"}, bundle.Kind)
}

func TestHandleMinerCommand_UpdateMinerPasswordAllowsPasswordOnlyCredentials(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().
		UpdateMinerPassword(gomock.Any(), "old-password", "new-password").
		Return(nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	codec := &credentialCodec{key: bytes.Repeat([]byte{9}, credentialKeySize)}
	encrypted, err := codec.Seal(sdk.SecretBundle{
		Version: "v1",
		Kind:    sdk.UsernamePassword{Password: "old-password"},
	})
	require.NoError(t, err)

	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	action, privateKey := encryptedPasswordUpdateAction(t, "old-password", "new-password")
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: codec, passwordUpdatePrivateKey: privateKey}
	ack := &captureAcker{}
	mc := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMinerPassword{
		UpdateMinerPassword: action,
	}})
	mc.Target.CredentialUsername = encrypted.GetUsername()
	mc.Target.CredentialPassword = encrypted.GetPassword()

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1", mc, nil, discardLogger(t))

	// Assert
	got := ack.only(t)
	require.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	var result pb.UpdateMinerPasswordResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	bundle, err := codec.Open(result.GetEncryptedCredentials())
	require.NoError(t, err)
	assert.Equal(t, sdk.UsernamePassword{Password: "new-password"}, bundle.Kind)
}

func TestHandleMinerCommand_UpdateMinerPasswordUsesCurrentPasswordWhenProtoCredentialsMissing(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().
		UpdateMinerPassword(gomock.Any(), "old-password", "new-password").
		Return(nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	codec := &credentialCodec{key: bytes.Repeat([]byte{7}, credentialKeySize)}
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().
		NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ sdk.DeviceInfo, secret sdk.SecretBundle) (sdk.NewDeviceResult, error) {
			assert.Equal(t, sdk.UsernamePassword{Username: minermodels.ProtoDefaultUsername, Password: "old-password"}, secret.Kind)
			return sdk.NewDeviceResult{Device: dev}, nil
		})
	action, privateKey := encryptedPasswordUpdateAction(t, "old-password", "new-password")
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: codec, passwordUpdatePrivateKey: privateKey}
	ack := &captureAcker{}
	mc := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMinerPassword{
		UpdateMinerPassword: action,
	}})
	mc.Target.DriverName = minermodels.DriverNameProto

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1", mc, nil, discardLogger(t))

	// Assert
	got := ack.only(t)
	require.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	var result pb.UpdateMinerPasswordResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	bundle, err := codec.Open(result.GetEncryptedCredentials())
	require.NoError(t, err)
	assert.Equal(t, sdk.UsernamePassword{Username: minermodels.ProtoDefaultUsername, Password: "new-password"}, bundle.Kind)
}

func TestHandleMinerCommand_UpdateMinerPasswordSealsBeforeUpdatingDevice(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)

	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{
		driverGetter:             fakeDriverGetter{d: drv},
		passwordUpdatePrivateKey: nil,
		minerSecrets: failingSealProvider{
			bundle: sdk.SecretBundle{
				Version: "v1",
				Kind:    sdk.UsernamePassword{Username: "root", Password: "old-password"},
			},
		},
	}
	action, privateKey := encryptedPasswordUpdateAction(t, "old-password", "new-password")
	r.passwordUpdatePrivateKey = privateKey
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMinerPassword{
			UpdateMinerPassword: action,
		}}), nil, discardLogger(t))

	// Assert: gomock fails the test if UpdateMinerPassword is called.
	assert.Equal(t, pb.AckCode_ACK_CODE_INTERNAL, ack.only(t).GetCode())
	require.NotNil(t, ack.only(t).GetWriteOutcome())
	assert.Equal(t, sdk.WriteNotDispatched, ack.only(t).GetWriteOutcome().GetOutcome())
	assert.Equal(t, "credentials", ack.only(t).GetWriteOutcome().GetStage())
}

func TestHandleMinerCommand_OversizedPasswordIsNotDispatched(t *testing.T) {
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	driver := mocks.NewMockDriver(ctrl)
	driver.EXPECT().NewDevice(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	codec := &credentialCodec{key: bytes.Repeat([]byte{6}, credentialKeySize)}
	credentials, err := codec.Seal(sdk.SecretBundle{Version: "v1", Kind: sdk.UsernamePassword{Username: "root", Password: "old-password"}})
	require.NoError(t, err)
	action, privateKey := encryptedPasswordUpdateAction(t, "old-password", strings.Repeat("x", maxCredentialBlobBytes))
	command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMinerPassword{UpdateMinerPassword: action}})
	command.Target.CredentialUsername = credentials.Username
	command.Target.CredentialPassword = credentials.Password
	r := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: codec, passwordUpdatePrivateKey: privateKey}
	ack := &captureAcker{}

	r.handleMinerCommand(t.Context(), nil, ack, "oversized-password", command, nil, discardLogger(t))

	// No UpdateMinerPassword expectation: any device write fails the test.
	got := ack.only(t)
	require.False(t, got.Succeeded)
	require.Contains(t, got.ErrorMessage, "encrypted credential exceeds")
	require.NotNil(t, got.WriteOutcome)
	require.Equal(t, sdk.WriteNotDispatched, got.WriteOutcome.Outcome)
	require.Equal(t, string(sdk.WriteStageCredentials), got.WriteOutcome.Stage)
	require.Equal(t, string(sdk.WriteReasonInvalidRequest), got.WriteOutcome.Reason)
}

func TestHandleMinerCommand_UpdateMinerPasswordFailedPreconditionAcksUnauthenticated(t *testing.T) {
	// Arrange: plugin reports an incorrect current password as FailedPrecondition.
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().
		UpdateMinerPassword(gomock.Any(), "old-password", "new-password").
		Return(grpcstatus.Error(codes.FailedPrecondition, "bad current password"))
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	codec := &credentialCodec{key: bytes.Repeat([]byte{8}, credentialKeySize)}
	encrypted, err := codec.Seal(sdk.SecretBundle{
		Version: "v1",
		Kind:    sdk.UsernamePassword{Username: "root", Password: "old-password"},
	})
	require.NoError(t, err)

	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	action, privateKey := encryptedPasswordUpdateAction(t, "old-password", "new-password")
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: codec, passwordUpdatePrivateKey: privateKey}
	ack := &captureAcker{}
	mc := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMinerPassword{
		UpdateMinerPassword: action,
	}})
	mc.Target.CredentialUsername = encrypted.GetUsername()
	mc.Target.CredentialPassword = encrypted.GetPassword()

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1", mc, nil, discardLogger(t))

	// Assert
	assert.Equal(t, pb.AckCode_ACK_CODE_UNAUTHENTICATED, ack.only(t).GetCode())
}

func encryptedPasswordUpdateAction(t *testing.T, currentPassword, newPassword string) (*pb.UpdateMinerPasswordAction, []byte) {
	t.Helper()
	publicKey, privateKey, err := passwordupdate.GenerateKeypair()
	require.NoError(t, err)
	encrypted, err := passwordupdate.Encrypt(publicKey, passwordupdate.Secret{
		DeviceIdentifier: "dev-1",
		CurrentPassword:  currentPassword,
		NewPassword:      newPassword,
	})
	require.NoError(t, err)
	return &pb.UpdateMinerPasswordAction{EncryptedPasswordUpdate: encrypted}, privateKey
}

func TestNewCurtailmentConfigCommandDecryptsDeviceBoundConfig(t *testing.T) {
	publicKey, privateKey, err := passwordupdate.GenerateKeypair()
	require.NoError(t, err)
	want := sdk.CurtailmentConfig{
		Enabled:    true,
		FailPolicy: "closed",
		NATSURL:    "nats://localhost:4222",
		Providers:  []sdk.CurtailmentProviderConfig{{Name: "maestro", Enabled: true}},
	}
	encrypted, err := curtailmentconfig.Encrypt(publicKey, "dev-1", want)
	require.NoError(t, err)
	command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_ApplyCurtailmentConfig{
		ApplyCurtailmentConfig: &pb.ApplyCurtailmentConfigAction{EncryptedConfig: encrypted},
	}})

	got, err := newCurtailmentConfigCommand(privateKey, command.GetTarget(), command)
	require.NoError(t, err)
	device := &curtailmentConfigDevice{}
	_, err = got.run(t.Context(), device)
	require.NoError(t, err)
	assert.Equal(t, want, device.config)

	command.Target.DeviceIdentifier = "other-device"
	_, err = newCurtailmentConfigCommand(privateKey, command.GetTarget(), command)
	require.Error(t, err)
}

func TestNewCurtailmentConfigCommandRequiresDecryptionKey(t *testing.T) {
	command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_ApplyCurtailmentConfig{
		ApplyCurtailmentConfig: &pb.ApplyCurtailmentConfigAction{EncryptedConfig: &pb.NodeEncryptedPayload{}},
	}})

	_, err := newCurtailmentConfigCommand(nil, command.GetTarget(), command)
	require.Error(t, err)
}

func TestCurtailmentConfigCommandRejectsUnsupportedDevice(t *testing.T) {
	device := mocks.NewMockDevice(gomock.NewController(t))
	command := &curtailmentConfigCommand{}

	_, err := command.run(t.Context(), device)
	require.Error(t, err)
}

func TestHandleMinerCommand_FirmwareUpdateDownloadsArtifactAndCallsDevice(t *testing.T) {
	ctrl := gomock.NewController(t)
	payload := []byte("firmware image")
	ref := firmwareRef("firmware-1", "update.swu", payload)
	gateway := &firmwareDownloadGateway{ref: ref, payload: payload}
	client := newFirmwareDownloadClient(t, gateway)
	firmwareTempRoot := t.TempDir()
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().FirmwareUpdate(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, firmware sdk.FirmwareFile) error {
			assert.Equal(t, ref.GetArtifactId(), firmware.ID)
			assert.Equal(t, ref.GetFilename(), firmware.Filename)
			assert.Equal(t, ref.GetSizeBytes(), firmware.Size)
			assert.Equal(t, ref.GetSha256(), firmware.SHA256)
			assert.Equal(t, "queue-message-7", firmware.RequestID)
			assert.NotEmpty(t, firmware.FilePath)
			assert.True(t, strings.HasPrefix(firmware.FilePath, firmwareTempRoot+string(os.PathSeparator)))
			data, err := os.ReadFile(firmware.FilePath)
			require.NoError(t, err)
			assert.Equal(t, payload, data)
			readerData, err := io.ReadAll(firmware.Reader)
			require.NoError(t, err)
			assert.Equal(t, payload, readerData)
			return nil
		})
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}, firmwareTempRoot: firmwareTempRoot}
	ack := &captureAcker{}

	r.handleMinerCommand(context.Background(), client, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_FirmwareUpdate{FirmwareUpdate: &pb.FirmwareUpdateAction{Artifact: ref, RequestId: "queue-message-7"}}}), nil, discardLogger(t))

	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	assert.True(t, got.GetSucceeded())
	require.NotNil(t, gateway.request)
	assert.Equal(t, "cmd-1", gateway.request.GetCommandId())
	assert.Equal(t, "dev-1", gateway.request.GetDeviceIdentifier())
	assert.Equal(t, ref.GetArtifactId(), gateway.request.GetArtifact().GetArtifactId())
	entries, err := os.ReadDir(firmwareTempRoot)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestHandleMinerCommand_FirmwareUpdateRejectsChecksumMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	payload := []byte("firmware image")
	ref := firmwareRef("firmware-1", "update.swu", payload)
	gateway := &firmwareDownloadGateway{ref: ref, payload: payload, sendData: []byte("corrupt image")}
	client := newFirmwareDownloadClient(t, gateway)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	r.handleMinerCommand(context.Background(), client, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_FirmwareUpdate{FirmwareUpdate: &pb.FirmwareUpdateAction{Artifact: ref}}}), nil, discardLogger(t))

	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_BAD_REQUEST, got.GetCode())
	assert.False(t, got.GetSucceeded())
	assert.Contains(t, got.GetErrorMessage(), "firmware artifact")
}

func TestHandleMinerCommand_FirmwareUpdateRejectsOversizedArtifact(t *testing.T) {
	ctrl := gomock.NewController(t)
	ref := firmwareRef("firmware-1", "update.swu", []byte("firmware image"))
	ref.SizeBytes = maxFleetNodeFirmwareArtifactSizeBytes + 1
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}, firmwareTempRoot: t.TempDir()}
	ack := &captureAcker{}

	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_FirmwareUpdate{FirmwareUpdate: &pb.FirmwareUpdateAction{Artifact: ref}}}), nil, discardLogger(t))

	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_BAD_REQUEST, got.GetCode())
	assert.False(t, got.GetSucceeded())
	assert.Contains(t, got.GetErrorMessage(), "exceeds fleet node limit")
}

func TestHandleMinerCommand_GetFirmwareUpdateStatusReturnsPayload(t *testing.T) {
	ctrl := gomock.NewController(t)
	progress := 42
	errMsg := "still installing"
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{
		Device: firmwareStatusDevice{
			Device: dev,
			status: &sdk.FirmwareUpdateStatus{
				State:    "installing",
				Progress: &progress,
				Error:    &errMsg,
			},
		},
	}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetFirmwareUpdateStatus{GetFirmwareUpdateStatus: &pb.GetFirmwareUpdateStatusAction{}}}), nil, discardLogger(t))

	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	assert.True(t, got.GetSucceeded())
	var result pb.FirmwareUpdateStatusResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	assert.Equal(t, "installing", result.GetState())
	require.NotNil(t, result.Progress)
	assert.Equal(t, int32(42), result.GetProgress())
	require.NotNil(t, result.Error)
	assert.Equal(t, errMsg, result.GetError())
}

func TestHandleMinerCommand_GetFirmwareUpdateStatusWithoutProviderReturnsEmptyPayload(t *testing.T) {
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetFirmwareUpdateStatus{GetFirmwareUpdateStatus: &pb.GetFirmwareUpdateStatusAction{}}}), nil, discardLogger(t))

	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	assert.True(t, got.GetSucceeded())
	assert.Empty(t, got.GetPayload())
}

func TestFirmwareDownloadLimiterRejectsConcurrentAndOverQuota(t *testing.T) {
	limiter := newFirmwareDownloadLimiter(1, 100)
	release, ok := limiter.acquire(60)
	require.True(t, ok)

	_, ok = limiter.acquire(1)
	assert.False(t, ok)

	release()
	releaseAgain, ok := limiter.acquire(100)
	require.True(t, ok)
	releaseAgain()

	_, ok = limiter.acquire(101)
	assert.False(t, ok)
}

func TestPrepareFirmwareArtifactTempRootRemovesOrphans(t *testing.T) {
	root := t.TempDir()
	orphan := filepath.Join(root, firmwareArtifactTempDirPrefix+"old")
	require.NoError(t, os.MkdirAll(orphan, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(orphan, "firmware.bin"), []byte("left behind"), 0600))

	require.NoError(t, prepareFirmwareArtifactTempRoot(root))

	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestHandleMinerCommand_GetMiningPoolsReturnsPayload(t *testing.T) {
	require.Nil(t, (&pb.MiningPoolConfig{}).ProtoReflect().Descriptor().Fields().ByName("password"), "ordinary pool readback must not have a password field on the wire")
	// Arrange
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().GetMiningPools(gomock.Any()).Return([]sdk.ConfiguredPool{
		{Priority: 0, URL: "stratum+tcp://pool1.example.com:3333", Username: "worker1"},
		{Priority: 2, URL: "stratum+tcp://pool4.example.com:3333", Username: "worker4"},
	}, nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetMiningPools{GetMiningPools: &pb.GetMiningPoolsAction{}}}), nil, discardLogger(t))

	// Assert
	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	assert.True(t, got.GetSucceeded())
	require.NotEmpty(t, got.GetPayload())
	var result pb.GetMiningPoolsResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	require.Len(t, result.GetPools(), 2)
	assert.Equal(t, int32(0), result.GetPools()[0].GetPriority())
	assert.Equal(t, "stratum+tcp://pool1.example.com:3333", result.GetPools()[0].GetUrl())
	assert.Equal(t, "worker1", result.GetPools()[0].GetUsername())
	assert.Equal(t, int32(2), result.GetPools()[1].GetPriority())
	assert.Equal(t, "stratum+tcp://pool4.example.com:3333", result.GetPools()[1].GetUrl())
	assert.Equal(t, "worker4", result.GetPools()[1].GetUsername())
}

func TestHandleMinerCommand_UsesRPCObservationForAntminerPools(t *testing.T) {
	ctrl := gomock.NewController(t)
	driver := commandOpeningDriver{
		Driver: mocks.NewMockDriver(ctrl),
		open: func(_ context.Context, _ string, info sdk.DeviceInfo, _ sdk.SecretBundle, options sdk.DeviceOpenOptions) (sdk.NewDeviceResult, error) {
			require.True(t, options.Observe)
			require.Equal(t, "aa:bb:cc:dd:ee:ff", info.MacAddress)
			dev := mocks.NewMockDevice(ctrl)
			dev.EXPECT().GetMiningPools(gomock.Any()).Return([]sdk.ConfiguredPool{{URL: "stratum+tcp://pool.example.com:3333"}}, nil)
			dev.EXPECT().Close(gomock.Any()).Return(nil)
			return sdk.NewDeviceResult{Device: dev}, nil
		},
	}
	r := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
	cmd := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetMiningPools{GetMiningPools: &pb.GetMiningPoolsAction{}}})
	cmd.Target.DriverName = antminerDriverName
	cmd.Target.MacAddress = "aa:bb:cc:dd:ee:ff"
	ack := &captureAcker{}

	r.handleMinerCommand(t.Context(), nil, ack, "antminer-pools", cmd, nil, discardLogger(t))

	got := ack.only(t)
	require.True(t, got.GetSucceeded())
	var result pb.GetMiningPoolsResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	require.Len(t, result.GetPools(), 1)
	require.Equal(t, "stratum+tcp://pool.example.com:3333", result.GetPools()[0].GetUrl())
}

type directPoolTestDriver struct {
	sdk.Driver
	sdk.DriverPoolReader
}

func TestHandleMinerCommand_UsesDirectProtoRigPoolRead(t *testing.T) {
	const (
		protoDriver = minermodels.DriverNameProto
		rig         = commonpb.DeviceClass_DEVICE_CLASS_RIG
		serial      = "proto-serial-1"
	)
	pools := []sdk.ConfiguredPool{{URL: "stratum+tcp://pool.example.com:3333", Username: "worker1"}}
	for _, tc := range []struct {
		name        string
		driverName  string
		deviceClass commonpb.DeviceClass
		serial      string
		direct      bool
		fallback    bool
		err         error
		wantCode    pb.AckCode
	}{
		{name: "direct success", driverName: protoDriver, deviceClass: rig, serial: serial, direct: true, wantCode: pb.AckCode_ACK_CODE_OK},
		{name: "older plugin", driverName: protoDriver, deviceClass: rig, serial: serial, direct: true, fallback: true, err: grpcstatus.Error(codes.Unimplemented, "unknown method"), wantCode: pb.AckCode_ACK_CODE_OK},
		{name: "device rejects credentials", driverName: protoDriver, deviceClass: rig, serial: serial, direct: true, err: grpcstatus.Error(codes.Unauthenticated, "auth rejected"), wantCode: pb.AckCode_ACK_CODE_UNAUTHENTICATED},
		{name: "non-Proto driver", driverName: "virtual", deviceClass: rig, serial: serial, fallback: true, wantCode: pb.AckCode_ACK_CODE_OK},
		{name: "non-rig class", driverName: protoDriver, deviceClass: commonpb.DeviceClass_DEVICE_CLASS_CONTAINER, serial: serial, fallback: true, wantCode: pb.AckCode_ACK_CODE_OK},
		{name: "no saved identity", driverName: protoDriver, deviceClass: rig, fallback: true, wantCode: pb.AckCode_ACK_CODE_OK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			driver := mocks.NewMockDriver(ctrl)
			reader := mocks.NewMockDriverPoolReader(ctrl)
			if tc.direct {
				info := sdk.DeviceInfo{Host: "10.0.0.5", Port: 4028, URLScheme: "http", DeviceClass: sdk.DeviceClassRig, SerialNumber: serial}
				reader.EXPECT().ReadMiningPools(gomock.Any(), info, gomock.Any()).Return(pools, tc.err)
			}
			if tc.fallback {
				dev := mocks.NewMockDevice(ctrl)
				dev.EXPECT().GetMiningPools(gomock.Any()).Return(pools, nil)
				dev.EXPECT().Close(gomock.Any()).Return(nil)
				driver.EXPECT().NewDevice(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
			}
			var peer sdk.Driver = directPoolTestDriver{Driver: driver, DriverPoolReader: reader}
			if tc.name == "older plugin" {
				peer = directPoolOpeningDriver{
					commandOpeningDriver: commandOpeningDriver{Driver: peer, open: func(context.Context, string, sdk.DeviceInfo, sdk.SecretBundle, sdk.DeviceOpenOptions) (sdk.NewDeviceResult, error) {
						return sdk.NewDeviceResult{}, grpcstatus.Error(codes.Unimplemented, "unknown open method")
					}},
					DriverPoolReader: reader,
				}
			}
			r := &RunCmd{driverGetter: fakeDriverGetter{d: peer}, minerSecrets: nodeSecretProvider{}}
			command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetMiningPools{GetMiningPools: &pb.GetMiningPoolsAction{}}})
			command.Target.DriverName = tc.driverName
			command.Target.DeviceClass = tc.deviceClass
			command.Target.SerialNumber = tc.serial
			ack := &captureAcker{}

			r.handleMinerCommand(t.Context(), nil, ack, "cmd-1", command, nil, discardLogger(t))

			got := ack.only(t)
			require.Equal(t, tc.wantCode, got.GetCode())
			if tc.wantCode == pb.AckCode_ACK_CODE_OK {
				var result pb.GetMiningPoolsResult
				require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
				require.Len(t, result.GetPools(), 1)
				require.Equal(t, pools[0].Username, result.GetPools()[0].GetUsername())
			}
		})
	}
}

func TestHandleMinerCommand_GetErrorsReturnsPayload(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	componentID := "psu-0"
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().GetErrors(gomock.Any()).Return(sdk.DeviceErrors{
		DeviceID: "plugin-local-id",
		Errors: []sdk.DeviceError{{
			MinerError:        1003,
			CauseSummary:      "PSU fault",
			RecommendedAction: "Replace PSU",
			Severity:          1,
			FirstSeenAt:       now,
			LastSeenAt:        now.Add(time.Minute),
			VendorAttributes: map[string]string{
				"vendor_code": "PSU_001",
			},
			DeviceID:      "plugin-report-id",
			ComponentID:   &componentID,
			Impact:        "Stops mining",
			Summary:       "Power supply fault detected",
			ComponentType: 1,
		}},
	}, nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetErrors{GetErrors: &pb.GetErrorsAction{}}}), nil, discardLogger(t))

	require.Eventually(t, func() bool { return len(r.getDeviceHandlePool().slots) == 0 }, time.Second, time.Millisecond)

	// Assert
	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	assert.True(t, got.GetSucceeded())

	var result pb.GetErrorsResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	assert.Equal(t, "dev-1", result.GetDeviceId())
	require.Len(t, result.GetErrors(), 1)
	errReport := result.GetErrors()[0]
	assert.Equal(t, errorspb.MinerError_MINER_ERROR_PSU_FAULT_GENERIC, errReport.GetMinerError())
	assert.Equal(t, "PSU fault", errReport.GetCauseSummary())
	assert.Equal(t, "Replace PSU", errReport.GetRecommendedAction())
	assert.Equal(t, errorspb.Severity_SEVERITY_CRITICAL, errReport.GetSeverity())
	assert.Equal(t, now, errReport.GetFirstSeenAt().AsTime())
	assert.Equal(t, now.Add(time.Minute), errReport.GetLastSeenAt().AsTime())
	assert.Equal(t, "PSU_001", errReport.GetVendorAttributes()["vendor_code"])
	assert.Equal(t, "dev-1", errReport.GetDeviceId())
	assert.Equal(t, &componentID, errReport.ComponentId)
	assert.Equal(t, "Stops mining", errReport.GetImpact())
	assert.Equal(t, "Power supply fault detected", errReport.GetSummary())
	assert.Equal(t, errorspb.ComponentType_COMPONENT_TYPE_PSU, errReport.GetComponentType())
}

func TestHandleMinerCommand_DownloadLogsUploadsCSVAndAcksOK(t *testing.T) {
	cases := []struct {
		name     string
		caps     sdk.Capabilities
		logData  string
		wantBody string
	}{
		{
			name:     "with log levels",
			caps:     sdk.Capabilities{sdk.CapabilityLogLevels: true},
			logData:  "2024-06-14 16:01:58.470952 | INFO  | mcdd::temp | stable\n",
			wantBody: "Time,Type,Message\n\"2024-06-14 16:01:58\",\"INFO\",\"mcdd::temp | stable\"\n",
		},
		{
			name:     "without log levels",
			caps:     sdk.Capabilities{},
			logData:  "2026-02-24 07:52:12 30m avg rate is 84933.16 in 30 mins\n",
			wantBody: "Time,Message\n\"2026-02-24 07:52:12\",\"30m avg rate is 84933.16 in 30 mins\"\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			dev := mocks.NewMockDevice(ctrl)
			dev.EXPECT().DownloadLogs(gomock.Any(), nil, "batch-1").Return(tc.logData, false, nil)
			dev.EXPECT().Close(gomock.Any()).Return(nil)
			drv := mocks.NewMockDriver(ctrl)
			drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
			drv.EXPECT().DescribeDriver(gomock.Any()).Return(sdk.DriverIdentifier{}, tc.caps, nil)

			sum := sha256.Sum256([]byte(tc.wantBody))
			sha := hex.EncodeToString(sum[:])
			fake := &fakeFleetNodeGateway{commandArtifactRef: &pb.CommandArtifactRef{
				ArtifactId: "artifact-1",
				Purpose:    pb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
				Filename:   minerLogsArtifactFilename,
				SizeBytes:  int64(len(tc.wantBody)),
				Sha256:     sha,
			}}
			server := newFakeServer(t, fake)
			client := fleetnodegatewayv1connect.NewFleetNodeGatewayServiceClient(server.Client(), server.URL)
			r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
			ack := &captureAcker{}

			r.handleMinerCommand(context.Background(), client, ack, "cmd-1",
				withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_DownloadLogs{DownloadLogs: &pb.DownloadLogsAction{BatchLogUuid: "batch-1"}}}), nil, discardLogger(t))

			got := ack.only(t)
			assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
			assert.True(t, got.GetSucceeded())
			uploads := fake.artifactUploads()
			require.Len(t, uploads, 2)
			header := uploads[0].GetHeader()
			require.NotNil(t, header)
			assert.Equal(t, "cmd-1", header.GetCommandId())
			assert.Equal(t, pb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS, header.GetPurpose())
			assert.Equal(t, minerLogsArtifactFilename, header.GetFilename())
			assert.Equal(t, "dev-1", header.GetDeviceIdentifier())
			assert.Equal(t, int64(len(tc.wantBody)), header.GetSizeBytes())
			assert.Equal(t, sha, header.GetSha256())
			assert.Equal(t, tc.wantBody, string(uploads[1].GetChunk().GetData()))
		})
	}
}

func TestHandleMinerCommand_DownloadLogsAcksFailureWhenUploadFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().DownloadLogs(gomock.Any(), nil, "batch-1").Return("2026-02-24 07:52:12 log line\n", false, nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	drv.EXPECT().DescribeDriver(gomock.Any()).Return(sdk.DriverIdentifier{}, sdk.Capabilities{}, nil)
	fake := &fakeFleetNodeGateway{commandArtifactErr: connect.NewError(connect.CodeInternal, errors.New("upload failed"))}
	server := newFakeServer(t, fake)
	client := fleetnodegatewayv1connect.NewFleetNodeGatewayServiceClient(server.Client(), server.URL)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	r.handleMinerCommand(context.Background(), client, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_DownloadLogs{DownloadLogs: &pb.DownloadLogsAction{BatchLogUuid: "batch-1"}}}), nil, discardLogger(t))

	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_INTERNAL, got.GetCode())
	assert.False(t, got.GetSucceeded())
	assert.Contains(t, got.GetErrorMessage(), "finish miner logs upload")
	assert.NotEmpty(t, fake.artifactUploads())
}

func TestHandleMinerCommand_DownloadLogsUploadsPartialDataThenAcksPartial(t *testing.T) {
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	logData := "2026-02-24 07:52:12 partial log line\n"
	wantBody := "Time,Message\n\"2026-02-24 07:52:12\",\"partial log line\"\n"
	dev.EXPECT().DownloadLogs(gomock.Any(), nil, "batch-1").Return(logData, true, nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	drv.EXPECT().DescribeDriver(gomock.Any()).Return(sdk.DriverIdentifier{}, sdk.Capabilities{}, nil)
	sum := sha256.Sum256([]byte(wantBody))
	sha := hex.EncodeToString(sum[:])
	fake := &fakeFleetNodeGateway{commandArtifactRef: &pb.CommandArtifactRef{
		ArtifactId: "artifact-1",
		Purpose:    pb.CommandArtifactPurpose_COMMAND_ARTIFACT_PURPOSE_MINER_LOGS,
		Filename:   minerLogsArtifactFilename,
		SizeBytes:  int64(len(wantBody)),
		Sha256:     sha,
	}}
	server := newFakeServer(t, fake)
	client := fleetnodegatewayv1connect.NewFleetNodeGatewayServiceClient(server.Client(), server.URL)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	r.handleMinerCommand(context.Background(), client, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_DownloadLogs{DownloadLogs: &pb.DownloadLogsAction{BatchLogUuid: "batch-1"}}}), nil, discardLogger(t))

	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_PARTIAL, got.GetCode())
	assert.False(t, got.GetSucceeded())
	assert.Contains(t, got.GetErrorMessage(), "uploaded partial")
	uploads := fake.artifactUploads()
	require.Len(t, uploads, 2)
	assert.Equal(t, wantBody, string(uploads[1].GetChunk().GetData()))
}

func TestHandleMinerCommand_DownloadLogsRejectsOversizedLogs(t *testing.T) {
	cases := []struct {
		name    string
		logData string
		wantErr string
	}{
		{
			name:    "raw log exceeds limit",
			logData: strings.Repeat("x", int(logformat.MaxArtifactBytes)+1),
			wantErr: "log data exceeds",
		},
		{
			name:    "formatted artifact exceeds limit",
			logData: strings.Repeat(`"`, int(logformat.MaxArtifactBytes)/2+1),
			wantErr: "log artifact exceeds",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			dev := mocks.NewMockDevice(ctrl)
			dev.EXPECT().DownloadLogs(gomock.Any(), nil, "batch-1").Return(tc.logData, false, nil)
			dev.EXPECT().Close(gomock.Any()).Return(nil)
			drv := mocks.NewMockDriver(ctrl)
			drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
			drv.EXPECT().DescribeDriver(gomock.Any()).Return(sdk.DriverIdentifier{}, sdk.Capabilities{}, nil)
			fake := &fakeFleetNodeGateway{}
			server := newFakeServer(t, fake)
			client := fleetnodegatewayv1connect.NewFleetNodeGatewayServiceClient(server.Client(), server.URL)
			r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
			ack := &captureAcker{}

			r.handleMinerCommand(context.Background(), client, ack, "cmd-1",
				withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_DownloadLogs{DownloadLogs: &pb.DownloadLogsAction{BatchLogUuid: "batch-1"}}}), nil, discardLogger(t))

			got := ack.only(t)
			assert.Equal(t, pb.AckCode_ACK_CODE_BAD_REQUEST, got.GetCode())
			assert.False(t, got.GetSucceeded())
			assert.Contains(t, got.GetErrorMessage(), tc.wantErr)
			assert.Empty(t, fake.artifactUploads())
		})
	}
}

func TestGetErrorsResultFromSDKRejectsInvalidPluginErrorData(t *testing.T) {
	validError := func() sdk.DeviceError {
		return sdk.DeviceError{
			MinerError:       sdkerrors.PSUFaultGeneric,
			Severity:         sdkerrors.SeverityCritical,
			VendorAttributes: map[string]string{"vendor_code": "PSU_001"},
			DeviceID:         "dev-1",
			ComponentType:    sdkerrors.ComponentTypePSU,
		}
	}
	tooManyAttributes := make(map[string]string, 33)
	for i := range 33 {
		tooManyAttributes[fmt.Sprintf("key-%d", i)] = "value"
	}

	cases := []struct {
		name    string
		mutate  func(*sdk.DeviceError)
		wantErr string
	}{
		{"undefined miner error", func(err *sdk.DeviceError) {
			err.MinerError = sdk.MinerError(123456)
		}, "miner_error: value must be one of the defined enum values"},
		{"undefined severity", func(err *sdk.DeviceError) {
			err.Severity = sdk.Severity(99)
		}, "severity: value must be one of the defined enum values"},
		{"undefined component type", func(err *sdk.DeviceError) {
			err.ComponentType = sdk.ComponentType(99)
		}, "component_type: value must be one of the defined enum values"},
		{"too many vendor attributes", func(err *sdk.DeviceError) {
			err.VendorAttributes = tooManyAttributes
		}, "map must be at most 32 entries"},
		{"empty vendor attribute key", func(err *sdk.DeviceError) {
			err.VendorAttributes = map[string]string{"": "value"}
		}, "must be at least 1 characters"},
		{"long vendor attribute key", func(err *sdk.DeviceError) {
			err.VendorAttributes = map[string]string{strings.Repeat("k", 129): "value"}
		}, "must be at most 128 characters"},
		{"long vendor attribute value", func(err *sdk.DeviceError) {
			err.VendorAttributes = map[string]string{"key": strings.Repeat("v", 1025)}
		}, "must be at most 1024 characters"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			sdkErr := validError()
			tc.mutate(&sdkErr)

			// Act
			_, err := getErrorsResultPayload("dev-1", sdk.DeviceErrors{
				DeviceID: "dev-1",
				Errors:   []sdk.DeviceError{sdkErr},
			})

			// Assert
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestGetErrorsResultFromSDKCapsPluginErrorCountBeforeConversion(t *testing.T) {
	// Arrange
	pluginErrors := make([]sdk.DeviceError, maxGetErrorsReports+88)
	for i := range pluginErrors {
		pluginErrors[i] = sdk.DeviceError{
			MinerError:    sdkerrors.PSUFaultGeneric,
			Severity:      sdkerrors.SeverityCritical,
			DeviceID:      "dev-1",
			ComponentType: sdkerrors.ComponentTypePSU,
		}
	}

	// Act
	result, err := getErrorsResultFromSDK("dev-1", sdk.DeviceErrors{
		DeviceID: "dev-1",
		Errors:   pluginErrors,
	})

	// Assert
	require.NoError(t, err)
	assert.True(t, result.GetTruncated())
	assert.Equal(t, uint32(88), result.GetOmittedReportCount())
	require.Len(t, result.GetErrors(), maxGetErrorsReports)
	require.NoError(t, protovalidate.Validate(result))

	payload, err := getErrorsResultPayload("dev-1", sdk.DeviceErrors{
		DeviceID: "dev-1",
		Errors:   pluginErrors,
	})
	require.NoError(t, err)
	var payloadResult pb.GetErrorsResult
	require.NoError(t, proto.Unmarshal(payload, &payloadResult))
	assert.True(t, payloadResult.GetTruncated())
	assert.Equal(t, uint32(88), payloadResult.GetOmittedReportCount())
	require.Len(t, payloadResult.GetErrors(), maxGetErrorsReports)
}

func TestHandleMinerCommand_GetErrorsReturnsTruncatedPayloadForOversizedPayload(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)
	pluginErrors := make([]sdk.DeviceError, 512)
	verboseSummary := strings.Repeat("s", 4096)
	for i := range pluginErrors {
		pluginErrors[i] = sdk.DeviceError{
			MinerError:    sdkerrors.PSUFaultGeneric,
			Severity:      sdkerrors.SeverityCritical,
			DeviceID:      "dev-1",
			Summary:       verboseSummary,
			ComponentType: sdkerrors.ComponentTypePSU,
		}
	}
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().GetErrors(gomock.Any()).Return(sdk.DeviceErrors{
		DeviceID: "dev-1",
		Errors:   pluginErrors,
	}, nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetErrors{GetErrors: &pb.GetErrorsAction{}}}), nil, discardLogger(t))

	require.Eventually(t, func() bool { return len(r.getDeviceHandlePool().slots) == 0 }, time.Second, time.Millisecond)

	// Assert
	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	assert.True(t, got.GetSucceeded())
	require.NotEmpty(t, got.GetPayload())
	require.LessOrEqual(t, len(got.GetPayload()), maxCommandResultPayloadBytes)

	var result pb.GetErrorsResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	assert.Equal(t, "dev-1", result.GetDeviceId())
	assert.True(t, result.GetTruncated())
	assert.Greater(t, result.GetOmittedReportCount(), uint32(0))
	assert.Less(t, len(result.GetErrors()), len(pluginErrors))
}

func TestHandleMinerCommand_GetMiningPoolsTrimsUnsupportedPoolSlots(t *testing.T) {
	// Arrange
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().GetMiningPools(gomock.Any()).Return([]sdk.ConfiguredPool{
		{Priority: 3, URL: "stratum+tcp://pool3.example.com:3333", Username: "worker3"},
		{Priority: 0, URL: "stratum+tcp://pool0.example.com:3333", Username: "worker0"},
		{Priority: 1, URL: "stratum+tcp://pool1.example.com:3333", Username: "worker1"},
		{Priority: 2, URL: "stratum+tcp://pool2.example.com:3333", Username: "worker2"},
	}, nil)
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetMiningPools{GetMiningPools: &pb.GetMiningPoolsAction{}}}), nil, discardLogger(t))

	// Assert
	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, got.GetCode())
	assert.True(t, got.GetSucceeded())
	var result pb.GetMiningPoolsResult
	require.NoError(t, proto.Unmarshal(got.GetPayload(), &result))
	require.Len(t, result.GetPools(), 3)
	assert.Equal(t, int32(0), result.GetPools()[0].GetPriority())
	assert.Equal(t, "stratum+tcp://pool0.example.com:3333", result.GetPools()[0].GetUrl())
	assert.Equal(t, "worker0", result.GetPools()[0].GetUsername())
	assert.Equal(t, int32(1), result.GetPools()[1].GetPriority())
	assert.Equal(t, "stratum+tcp://pool1.example.com:3333", result.GetPools()[1].GetUrl())
	assert.Equal(t, "worker1", result.GetPools()[1].GetUsername())
	assert.Equal(t, int32(2), result.GetPools()[2].GetPriority())
	assert.Equal(t, "stratum+tcp://pool2.example.com:3333", result.GetPools()[2].GetUrl())
	assert.Equal(t, "worker2", result.GetPools()[2].GetUsername())
}

func TestHandleMinerCommand_GetMiningPoolsRejectsInvalidPluginResult(t *testing.T) {
	validPoolURL := "stratum+tcp://pool.example.com:3333"
	cases := []struct {
		name  string
		pools []sdk.ConfiguredPool
	}{
		{"negative priority", []sdk.ConfiguredPool{
			{Priority: -1, URL: validPoolURL, Username: "worker"},
		}},
		{"invalid URL shape", []sdk.ConfiguredPool{
			{Priority: 0, URL: "https://pool.example.com", Username: "worker"},
		}},
		{"invalid SV2 authority key", []sdk.ConfiguredPool{
			{Priority: 0, URL: "stratum2+tcp://pool.example.com:3333/not_base58", Username: "worker"},
		}},
		{"username too long", []sdk.ConfiguredPool{{
			Priority: 0,
			URL:      validPoolURL,
			Username: strings.Repeat("x", 513),
		}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			ctrl := gomock.NewController(t)
			dev := mocks.NewMockDevice(ctrl)
			dev.EXPECT().GetMiningPools(gomock.Any()).Return(tc.pools, nil)
			dev.EXPECT().Close(gomock.Any()).Return(nil)
			drv := mocks.NewMockDriver(ctrl)
			drv.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
			r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
			ack := &captureAcker{}

			// Act
			r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
				withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_GetMiningPools{GetMiningPools: &pb.GetMiningPoolsAction{}}}), nil, discardLogger(t))

			// Assert
			got := ack.only(t)
			assert.Equal(t, pb.AckCode_ACK_CODE_INTERNAL, got.GetCode())
			assert.False(t, got.GetSucceeded())
			assert.Empty(t, got.GetPayload())
			assert.Contains(t, got.GetErrorMessage(), "invalid get mining pools result")
		})
	}
}

func TestHandleMinerCommand_DeviceErrorClassifiesToUnimplemented(t *testing.T) {
	// Arrange: the device reports an unsupported capability.
	ctrl := gomock.NewController(t)
	dev := mocks.NewMockDevice(ctrl)
	dev.EXPECT().Reboot(gomock.Any()).Return(sdk.NewErrUnsupportedCapability("reboot"))
	dev.EXPECT().Close(gomock.Any()).Return(nil)
	drv := mocks.NewMockDriver(ctrl)
	drv.EXPECT().NewDevice(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
	r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}}}), nil, discardLogger(t))

	// Assert
	got := ack.only(t)
	assert.Equal(t, pb.AckCode_ACK_CODE_UNIMPLEMENTED, got.GetCode())
	assert.False(t, got.GetSucceeded())
}

func TestValidateDialTarget(t *testing.T) {
	cases := []struct {
		name    string
		desc    *pb.MinerConnectionDescriptor
		wantErr bool
	}{
		{"private http", &pb.MinerConnectionDescriptor{IpAddress: "10.0.0.5", UrlScheme: "http"}, false},
		{"loopback virtual (dev path)", &pb.MinerConnectionDescriptor{IpAddress: "127.0.0.1", UrlScheme: "virtual"}, false},
		{"private tcp", &pb.MinerConnectionDescriptor{IpAddress: "192.168.1.9", UrlScheme: "tcp"}, false},
		{"public ip", &pb.MinerConnectionDescriptor{IpAddress: "8.8.8.8", UrlScheme: "http"}, true},
		{"not an ip", &pb.MinerConnectionDescriptor{IpAddress: "miner.local", UrlScheme: "http"}, true},
		{"empty scheme", &pb.MinerConnectionDescriptor{IpAddress: "10.0.0.5", UrlScheme: ""}, true},
		{"unknown scheme", &pb.MinerConnectionDescriptor{IpAddress: "10.0.0.5", UrlScheme: "file"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Act
			err := validateDialTarget(tc.desc)

			// Assert
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestHandleMinerCommand_RejectsUndiallableTarget(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*pb.MinerConnectionDescriptor)
	}{
		{"public ip", func(d *pb.MinerConnectionDescriptor) { d.IpAddress = "8.8.8.8" }},
		{"not an ip", func(d *pb.MinerConnectionDescriptor) { d.IpAddress = "miner.example.com" }},
		{"non-web scheme", func(d *pb.MinerConnectionDescriptor) { d.UrlScheme = "file" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange: a driver mock with no expectations, so any dial attempt fails the test.
			r := &RunCmd{driverGetter: fakeDriverGetter{d: mocks.NewMockDriver(gomock.NewController(t))}, minerSecrets: nodeSecretProvider{}}
			mc := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}}})
			tc.mutate(mc.Target)
			ack := &captureAcker{}

			// Act
			r.handleMinerCommand(context.Background(), nil, ack, "cmd-1", mc, nil, discardLogger(t))

			// Assert: rejected at the control boundary; the driver is never dialed.
			assert.Equal(t, pb.AckCode_ACK_CODE_BAD_REQUEST, ack.only(t).GetCode())
		})
	}
}

func TestHandleMinerCommand_UnknownDriverAcksAgentIncapable(t *testing.T) {
	// Arrange: no plugin loaded for the target's driver.
	r := &RunCmd{driverGetter: fakeDriverGetter{err: errors.New("no plugin")}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}

	// Act
	r.handleMinerCommand(context.Background(), nil, ack, "cmd-1",
		withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}}}), nil, discardLogger(t))

	// Assert
	assert.Equal(t, pb.AckCode_ACK_CODE_AGENT_INCAPABLE, ack.only(t).GetCode())
}

func TestClassifyMinerCommandError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want pb.AckCode
	}{
		{"auth", sdk.SDKError{Code: sdk.ErrCodeAuthenticationFailed, Message: "bad creds"}, pb.AckCode_ACK_CODE_UNAUTHENTICATED},
		{"unsupported", sdk.NewErrUnsupportedCapability("x"), pb.AckCode_ACK_CODE_UNIMPLEMENTED},
		{"command error carries its code", cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "bad enum"), pb.AckCode_ACK_CODE_BAD_REQUEST},
		{"other", errors.New("boom"), pb.AckCode_ACK_CODE_INTERNAL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Act
			code, _ := classifyMinerCommandError("execute", tc.err)

			// Assert
			assert.Equal(t, tc.want, code)
		})
	}
}

func TestRunMinerActionEnumConverters(t *testing.T) {
	t.Run("defined values map to the matching SDK value", func(t *testing.T) {
		// Act
		cool, coolErr := toSDKCoolingMode(commonpb.CoolingMode_COOLING_MODE_IMMERSION_COOLED)
		perf, perfErr := toSDKPerformanceMode(minercommandpb.PerformanceMode_PERFORMANCE_MODE_EFFICIENCY)
		lvl, lvlErr := toSDKCurtailLevel(curtailmentpb.CurtailmentLevel_CURTAILMENT_LEVEL_FULL)

		// Assert
		require.NoError(t, coolErr)
		require.NoError(t, perfErr)
		require.NoError(t, lvlErr)
		assert.Equal(t, sdk.CoolingModeImmersionCooled, cool)
		assert.Equal(t, commonpb.CoolingMode_COOLING_MODE_IMMERSION_COOLED, toProtoCoolingMode(sdk.CoolingModeImmersionCooled))
		assert.Equal(t, sdk.PerformanceModeEfficiency, perf)
		assert.Equal(t, sdk.CurtailLevelFull, lvl)
	})

	t.Run("undefined values are rejected as BAD_REQUEST", func(t *testing.T) {
		// Act
		_, coolErr := toSDKCoolingMode(commonpb.CoolingMode(99))
		_, perfErr := toSDKPerformanceMode(minercommandpb.PerformanceMode(99))
		_, lvlErr := toSDKCurtailLevel(curtailmentpb.CurtailmentLevel(99))

		// Assert: each maps to a BAD_REQUEST ack instead of casting through to a plugin.
		for _, err := range []error{coolErr, perfErr, lvlErr} {
			require.Error(t, err)
			code, _ := classifyMinerCommandError("execute command", err)
			assert.Equal(t, pb.AckCode_ACK_CODE_BAD_REQUEST, code)
		}
	})
}

type equipmentControlDevice struct {
	sdk.Device
	received sdk.ContainerControlRequest
	err      error
}

func (d *equipmentControlDevice) SetContainerControl(_ context.Context, req sdk.ContainerControlRequest) error {
	d.received = req
	return d.err
}
func TestEquipmentCommandBuildsControllerAndPreservesDesiredState(t *testing.T) {
	ctrl := gomock.NewController(t)
	driver := mocks.NewMockDriver(ctrl)
	base := mocks.NewMockDevice(ctrl)
	base.EXPECT().Close(gomock.Any()).Return(nil)
	device := &equipmentControlDevice{Device: base}
	driver.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, _ string, info sdk.DeviceInfo, _ sdk.SecretBundle) (sdk.NewDeviceResult, error) {
		require.Equal(t, sdk.DeviceClassContainer, info.DeviceClass)
		require.Equal(t, int32(9443), info.RPCPort)
		require.True(t, info.RPCTLS)
		require.Equal(t, int32(8181), info.Port)
		return sdk.NewDeviceResult{Device: device}, nil
	})
	run := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
	acker := &captureAcker{}
	command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_SetContainerControl{SetContainerControl: &pb.SetContainerControlAction{Name: "dry_cooler", Enabled: new(false)}}})
	command.Target.RpcPort = 9443
	command.Target.RpcTls = true
	command.Target.Port = "8181"
	run.handleMinerCommand(t.Context(), nil, acker, "equipment", command, nil, slog.Default())
	require.True(t, acker.only(t).Succeeded)
	require.NotNil(t, device.received.Enabled)
	require.False(t, *device.received.Enabled)
}
func TestEquipmentCommandUnsupportedOldPlugin(t *testing.T) {
	ctrl := gomock.NewController(t)
	_, err := runMinerAction(t.Context(), nil, "equipment", "", nil, mocks.NewMockDevice(ctrl), &pb.MinerCommand{Action: &pb.MinerCommand_SetContainerControl{SetContainerControl: &pb.SetContainerControlAction{Name: "dry_cooler", Enabled: new(true)}}})
	require.EqualError(t, err, "unsupported capability: container_control")
	code, _ := classifyMinerCommandError("execute command", err)
	require.Equal(t, pb.AckCode_ACK_CODE_UNIMPLEMENTED, code)
	evidence := sdk.WriteEvidence(err)
	require.Equal(t, sdk.WriteNotDispatched, evidence.GetReason())
	require.Equal(t, string(sdk.WriteStageCapability), evidence.Metadata["stage"])
	require.Equal(t, string(sdk.WriteReasonUnsupported), evidence.Metadata["reason"])
}

type alarmActionDevice struct {
	sdk.Device
	received []sdk.ContainerAlarmRequest
	err      error
}

func (d *alarmActionDevice) RunContainerAlarmAction(_ context.Context, req sdk.ContainerAlarmRequest) error {
	d.received = append(d.received, req)
	return d.err
}

func TestContainerAlarmCommandBuildsControllerAndSendsActionOnce(t *testing.T) {
	for _, action := range []string{sdk.ContainerAlarmActionMute, sdk.ContainerAlarmActionReset} {
		t.Run(action, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			driver := mocks.NewMockDriver(ctrl)
			base := mocks.NewMockDevice(ctrl)
			base.EXPECT().Close(gomock.Any()).Return(nil)
			device := &alarmActionDevice{Device: base}
			driver.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, _ string, info sdk.DeviceInfo, _ sdk.SecretBundle) (sdk.NewDeviceResult, error) {
				require.Equal(t, sdk.DeviceClassContainer, info.DeviceClass, "the action addresses the controller, never a derived device")
				return sdk.NewDeviceResult{Device: device}, nil
			})
			run := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
			acker := &captureAcker{}
			command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_RunContainerAlarmAction{RunContainerAlarmAction: &pb.RunContainerAlarmAction{Action: action}}})
			run.handleMinerCommand(t.Context(), nil, acker, "alarm", command, nil, slog.Default())
			require.True(t, acker.only(t).Succeeded)
			require.Equal(t, []sdk.ContainerAlarmRequest{{Action: action}}, device.received)
		})
	}
}

func TestContainerAlarmCommandReportsRefusalAndUnknownOutcomeDistinctly(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		outcome string
	}{
		{"refusal", sdk.WriteRefused(errors.New("refused"), sdk.WriteStageDispatch, sdk.WriteReasonRejected), sdk.WriteNotDispatched},
		{"unknown outcome", sdk.WithWriteOutcome(errors.New("timeout"), sdk.WriteUnknown, sdk.WriteStageDispatch, sdk.WriteReasonTransportFailed), sdk.WriteUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			driver := mocks.NewMockDriver(ctrl)
			base := mocks.NewMockDevice(ctrl)
			base.EXPECT().Close(gomock.Any()).Return(nil)
			device := &alarmActionDevice{Device: base, err: tc.err}
			driver.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: device}, nil)
			run := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
			acker := &captureAcker{}
			command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_RunContainerAlarmAction{RunContainerAlarmAction: &pb.RunContainerAlarmAction{Action: sdk.ContainerAlarmActionMute}}})
			run.handleMinerCommand(t.Context(), nil, acker, "alarm", command, nil, slog.Default())
			ack := acker.only(t)
			require.False(t, ack.Succeeded)
			require.NotNil(t, ack.GetWriteOutcome())
			require.Equal(t, tc.outcome, ack.GetWriteOutcome().GetOutcome())
			require.Len(t, device.received, 1, "the node must not replay a plant alarm command")
		})
	}
}

func TestContainerAlarmCommandUnsupportedOldPluginAndInvalidAction(t *testing.T) {
	ctrl := gomock.NewController(t)
	_, err := runMinerAction(t.Context(), nil, "alarm", "", nil, mocks.NewMockDevice(ctrl), &pb.MinerCommand{Action: &pb.MinerCommand_RunContainerAlarmAction{RunContainerAlarmAction: &pb.RunContainerAlarmAction{Action: sdk.ContainerAlarmActionMute}}})
	require.EqualError(t, err, "unsupported capability: container_alarm")
	code, _ := classifyMinerCommandError("execute command", err)
	require.Equal(t, pb.AckCode_ACK_CODE_UNIMPLEMENTED, code)
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())

	device := &alarmActionDevice{Device: mocks.NewMockDevice(ctrl)}
	_, err = runMinerAction(t.Context(), nil, "alarm", "", nil, device, &pb.MinerCommand{Action: &pb.MinerCommand_RunContainerAlarmAction{RunContainerAlarmAction: &pb.RunContainerAlarmAction{Action: "silence"}}})
	require.Error(t, err)
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
	require.Empty(t, device.received)
}

type tankMiningDevice struct {
	sdk.Device
	received sdk.TankMiningRequest
}

func (d *tankMiningDevice) SetTankMining(_ context.Context, req sdk.TankMiningRequest) error {
	d.received = req
	return nil
}
func TestTankMiningCommandBuildsControllerAndPreservesExactScope(t *testing.T) {
	ctrl := gomock.NewController(t)
	driver := mocks.NewMockDriver(ctrl)
	base := mocks.NewMockDevice(ctrl)
	base.EXPECT().Close(gomock.Any()).Return(nil)
	device := &tankMiningDevice{Device: base}
	driver.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, _ string, info sdk.DeviceInfo, _ sdk.SecretBundle) (sdk.NewDeviceResult, error) {
		require.Equal(t, sdk.DeviceClassContainer, info.DeviceClass)
		return sdk.NewDeviceResult{Device: device}, nil
	})
	run := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
	acker := &captureAcker{}
	run.handleMinerCommand(t.Context(), nil, acker, "tanks", withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_SetTankMining{SetTankMining: &pb.SetTankMiningAction{Positions: []int32{1, 3}, Mining: new(false)}}}), nil, slog.Default())
	require.True(t, acker.only(t).Succeeded)
	require.Equal(t, []int32{1, 3}, device.received.Positions)
	require.False(t, *device.received.Mining)
}

func TestHandleMinerCommand_RejectsInvalidEncryptedPoolsBeforeOpeningDevice(t *testing.T) {
	public, private, err := passwordupdate.GenerateKeypair()
	require.NoError(t, err)
	_, wrongPrivate, err := passwordupdate.GenerateKeypair()
	require.NoError(t, err)
	config := &pb.MiningPoolWriteConfiguration{Pools: []*pb.MiningPoolWriteConfig{{Url: "stratum+tcp://pool.example.com:3333", Username: "worker", Password: proto.String("secret-pool-password")}}}
	valid, err := poolconfig.Encrypt(public, "dev-1", config)
	require.NoError(t, err)
	wrongTarget, err := poolconfig.Encrypt(public, "other-device", config)
	require.NoError(t, err)
	tampered := proto.CloneOf(valid)
	tampered.Ciphertext[0] ^= 1
	for _, tc := range []struct {
		name      string
		private   []byte
		encrypted *pb.NodeEncryptedPayload
		want      pb.AckCode
	}{
		{"missing key", nil, valid, pb.AckCode_ACK_CODE_AGENT_INCAPABLE},
		{"wrong key", wrongPrivate, valid, pb.AckCode_ACK_CODE_BAD_REQUEST},
		{"wrong target", private, wrongTarget, pb.AckCode_ACK_CODE_BAD_REQUEST},
		{"tampered", private, tampered, pb.AckCode_ACK_CODE_BAD_REQUEST},
		{"absent envelope", private, nil, pb.AckCode_ACK_CODE_BAD_REQUEST},
		{"malformed envelope", private, &pb.NodeEncryptedPayload{}, pb.AckCode_ACK_CODE_BAD_REQUEST},
	} {
		t.Run(tc.name, func(t *testing.T) {
			driver := mocks.NewMockDriver(gomock.NewController(t)) // No NewDevice or write is allowed.
			r := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}, passwordUpdatePrivateKey: tc.private}
			ack := &captureAcker{}
			command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMiningPools{UpdateMiningPools: &pb.UpdateMiningPoolsAction{EncryptedConfig: tc.encrypted}}})
			r.handleMinerCommand(t.Context(), nil, ack, "pool-rejection", command, nil, discardLogger(t))
			assert.Equal(t, tc.want, ack.only(t).GetCode())
		})
	}
}

func TestRunMinerAction_DoesNotExecuteEncryptedPoolConfiguration(t *testing.T) {
	public, _, err := passwordupdate.GenerateKeypair()
	require.NoError(t, err)
	encrypted, err := poolconfig.Encrypt(public, "dev-1", &pb.MiningPoolWriteConfiguration{Pools: []*pb.MiningPoolWriteConfig{{Url: "stratum+tcp://pool.example.com:3333", Username: "worker", Password: proto.String("")}}})
	require.NoError(t, err)
	command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMiningPools{UpdateMiningPools: &pb.UpdateMiningPoolsAction{EncryptedConfig: encrypted}}})
	device := mocks.NewMockDevice(gomock.NewController(t))
	_, err = runMinerAction(t.Context(), nil, "pool-command", "", nil, device, command)
	require.Error(t, err)
}

func TestHandleMinerCommand_RejectsLegacyPlaintextPoolWrite(t *testing.T) {
	// The old action placed repeated plaintext pool messages at field 1.
	legacyPool, err := proto.Marshal(&pb.MiningPoolWriteConfig{Url: "stratum+tcp://pool.example.com:3333", Username: "worker", Password: proto.String("legacy-secret")})
	require.NoError(t, err)
	legacyAction := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), legacyPool)
	action := new(pb.UpdateMiningPoolsAction)
	require.NoError(t, proto.Unmarshal(legacyAction, action))
	driver := mocks.NewMockDriver(gomock.NewController(t))
	r := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
	ack := &captureAcker{}
	var logs strings.Builder
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	command := withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_UpdateMiningPools{UpdateMiningPools: action}})
	r.handleMinerCommand(t.Context(), nil, ack, "legacy-pool-command", command, nil, logger)
	assert.Equal(t, pb.AckCode_ACK_CODE_BAD_REQUEST, ack.only(t).GetCode())
	assert.NotContains(t, ack.only(t).GetErrorMessage(), "legacy-secret")
	assert.NotContains(t, logs.String(), "legacy-secret")
}

func TestMinerCommandAckPreservesExecutionEvidence(t *testing.T) {
	for _, outcome := range []string{sdk.WriteNotDispatched, sdk.WriteCompleted, sdk.WriteUnknown, ""} {
		t.Run(outcome, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			dev := mocks.NewMockDevice(ctrl)
			var failure error = sdk.NewErrUnsupportedCapability("reboot")
			if outcome != "" {
				failure = sdk.WithWriteOutcome(failure, outcome, "capability", "unsupported")
			}
			dev.EXPECT().Reboot(gomock.Any()).Return(failure).Times(1)
			dev.EXPECT().Close(gomock.Any()).Return(nil)
			drv := mocks.NewMockDriver(ctrl)
			drv.EXPECT().NewDevice(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: dev}, nil)
			r := &RunCmd{driverGetter: fakeDriverGetter{d: drv}, minerSecrets: nodeSecretProvider{}}
			ack := &captureAcker{}
			r.handleMinerCommand(t.Context(), nil, ack, "cmd-evidence", withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}}}), nil, discardLogger(t))
			got := ack.only(t)
			require.False(t, got.Succeeded)
			require.Equal(t, pb.AckCode_ACK_CODE_UNIMPLEMENTED, got.Code)
			if outcome == "" {
				require.Nil(t, got.WriteOutcome)
				return
			}
			require.NotNil(t, got.WriteOutcome)
			require.Equal(t, outcome, got.WriteOutcome.Outcome)
			require.Equal(t, "capability", got.WriteOutcome.Stage)
			require.Equal(t, "unsupported", got.WriteOutcome.Reason)
		})
	}
}

func TestClearPoolCommandChecksLiveDeviceCapability(t *testing.T) {
	for _, supported := range []bool{false, true} {
		t.Run(fmt.Sprint(supported), func(t *testing.T) {
			dev := mocks.NewMockDevice(gomock.NewController(t))
			dev.EXPECT().DescribeDevice(gomock.Any()).Return(sdk.DeviceInfo{}, sdk.Capabilities{sdk.CapabilityPoolClear: supported}, nil)
			if supported {
				dev.EXPECT().UpdateMiningPools(gomock.Any(), gomock.Len(0)).Return(nil)
			}
			_, err := (&poolConfigCommand{clearAll: true}).run(t.Context(), dev)
			if supported {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

type directPoolOpeningDriver struct {
	commandOpeningDriver
	sdk.DriverPoolReader
}

type commandOpeningDriver struct {
	sdk.Driver
	open func(context.Context, string, sdk.DeviceInfo, sdk.SecretBundle, sdk.DeviceOpenOptions) (sdk.NewDeviceResult, error)
}

func (d commandOpeningDriver) OpenDevice(ctx context.Context, id string, info sdk.DeviceInfo, secret sdk.SecretBundle, options sdk.DeviceOpenOptions) (sdk.NewDeviceResult, error) {
	return d.open(ctx, id, info, secret, options)
}

func TestHandleMinerCommandOpensIndependentHandlesForReadControlAndReboot(t *testing.T) {
	ctrl := gomock.NewController(t)
	legacy := mocks.NewMockDriver(ctrl)
	binding := make([]byte, 32)
	binding[0] = 7
	var handles []string
	driver := commandOpeningDriver{
		Driver: legacy,
		open: func(_ context.Context, id string, info sdk.DeviceInfo, _ sdk.SecretBundle, options sdk.DeviceOpenOptions) (sdk.NewDeviceResult, error) {
			require.Equal(t, binding, options.SessionScope)
			require.False(t, options.Observe)
			require.Equal(t, "test-serial", info.SerialNumber)
			require.NotContains(t, handles, id)
			handles = append(handles, id)

			dev := mocks.NewMockDevice(ctrl)
			dev.EXPECT().Close(gomock.Any()).Return(nil)
			switch len(handles) {
			case 1:
				dev.EXPECT().GetMiningPools(gomock.Any()).Return([]sdk.ConfiguredPool{{URL: "stratum+tcp://pool.example.com:3333"}}, nil)
			case 2:
				dev.EXPECT().StartMining(gomock.Any()).Return(nil)
			case 3:
				dev.EXPECT().Reboot(gomock.Any()).Return(grpcstatus.Error(codes.Unavailable, "response lost"))
			case 4:
				dev.EXPECT().StopMining(gomock.Any()).Return(sdk.WriteRefused(
					grpcstatus.Error(codes.Unauthenticated, "bad credentials"), sdk.WriteStageAuthentication, sdk.WriteReasonAuthenticationFailed))
			case 5:
				dev.EXPECT().GetMiningPools(gomock.Any()).Return(nil, grpcstatus.Error(codes.Unauthenticated, "private-pool-password"))
			}
			return sdk.NewDeviceResult{Device: dev}, nil
		},
	}
	r := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
	for _, command := range []*pb.MinerCommand{
		{Action: &pb.MinerCommand_GetMiningPools{GetMiningPools: &pb.GetMiningPoolsAction{}}},
		{Action: &pb.MinerCommand_StartMining{StartMining: &pb.StartMiningAction{}}},
		{Action: &pb.MinerCommand_Reboot{Reboot: &pb.RebootAction{}}},
		{Action: &pb.MinerCommand_StopMining{StopMining: &pb.StopMiningAction{}}},
		{Action: &pb.MinerCommand_GetMiningPools{GetMiningPools: &pb.GetMiningPoolsAction{}}},
	} {
		command = withTarget(command)
		command.Target.SerialNumber = "test-serial"
		payload := mustMarshal(t, &pb.AgentCommand{
			SessionScope: binding,
			Command:      &pb.AgentCommand_MinerCommand{MinerCommand: command},
		})
		env, err := decodeAgentCommand(payload)
		require.NoError(t, err)
		ack := &captureAcker{}
		r.handleCommand(t.Context(), nil, ack, &pb.ControlCommand{CommandId: "command", Payload: payload}, env, nil, discardLogger(t))
		got := ack.only(t)
		switch {
		case command.GetReboot() != nil:
			require.False(t, got.GetSucceeded())
			require.Nil(t, got.GetWriteOutcome(), "an ambiguous response must not be reported as undispatched")
		case command.GetStopMining() != nil:
			require.Equal(t, pb.AckCode_ACK_CODE_UNAUTHENTICATED, got.GetCode())
			require.Equal(t, sdk.WriteNotDispatched, got.GetWriteOutcome().GetOutcome())
		case command.GetGetMiningPools() != nil && len(handles) == 5:
			require.Equal(t, pb.AckCode_ACK_CODE_UNAUTHENTICATED, got.GetCode())
			require.Equal(t, "execute command: get mining pools failed", got.GetErrorMessage())
		default:
			require.True(t, got.GetSucceeded())
		}
	}
	require.Len(t, handles, 5)
}
