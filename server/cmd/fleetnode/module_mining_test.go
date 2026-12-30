package main

import (
	"context"
	"errors"
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/block/proto-fleet/server/sdk/v1/mocks"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type moduleMiningDevice struct {
	sdk.Device
	received sdk.ModuleMiningRequest
	failure  error
}

func (d *moduleMiningDevice) SetModuleMining(_ context.Context, r sdk.ModuleMiningRequest) error {
	d.received = r
	return d.failure
}
func TestRunModuleMiningActionPreservesIdentityAndExactScope(t *testing.T) {
	d := &moduleMiningDevice{}
	action := &pb.SetModuleMiningAction{Mining: new(false), Modules: []*pb.ModuleMiningTarget{{Tank: 1, Module: 3, ReportedId: "a"}, {Tank: 2, Module: 3, ReportedId: "b"}}}
	_, err := runMinerAction(t.Context(), nil, "module-command", "", nil, d, &pb.MinerCommand{Action: &pb.MinerCommand_SetModuleMining{SetModuleMining: action}})
	require.NoError(t, err)
	require.Equal(t, []sdk.ModuleMiningTarget{{Tank: 1, Module: 3, ReportedID: "a"}, {Tank: 2, Module: 3, ReportedID: "b"}}, d.received.Modules)
	require.False(t, *d.received.Mining)
}

func TestModuleMiningCommandBuildsControllerAndPreservesExactScope(t *testing.T) {
	ctrl := gomock.NewController(t)
	driver := mocks.NewMockDriver(ctrl)
	base := mocks.NewMockDevice(ctrl)
	base.EXPECT().Close(gomock.Any()).Return(nil)
	device := &moduleMiningDevice{Device: base}
	driver.EXPECT().NewDevice(gomock.Any(), gomock.Not("dev-1"), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, _ string, info sdk.DeviceInfo, _ sdk.SecretBundle) (sdk.NewDeviceResult, error) {
		require.Equal(t, sdk.DeviceClassContainer, info.DeviceClass)
		return sdk.NewDeviceResult{Device: device}, nil
	})
	run := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
	acker := &captureAcker{}
	action := &pb.SetModuleMiningAction{Mining: new(false), Modules: []*pb.ModuleMiningTarget{{Tank: 1, Module: 3, ReportedId: "a"}, {Tank: 2, Module: 3, ReportedId: "b"}}}
	run.handleMinerCommand(t.Context(), nil, acker, "modules", withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_SetModuleMining{SetModuleMining: action}}), nil, discardLogger(t))
	require.True(t, acker.only(t).Succeeded)
	require.Equal(t, []sdk.ModuleMiningTarget{{Tank: 1, Module: 3, ReportedID: "a"}, {Tank: 2, Module: 3, ReportedID: "b"}}, device.received.Modules)
	require.False(t, *device.received.Mining)
}

type boardIdentifyDevice struct {
	sdk.Device
	received sdk.BoardIdentifyRequest
}

func (d *boardIdentifyDevice) SetBoardIdentify(_ context.Context, r sdk.BoardIdentifyRequest) error {
	d.received = r
	return nil
}

func TestBoardIdentifyCommandBuildsControllerAndPreservesTarget(t *testing.T) {
	ctrl := gomock.NewController(t)
	driver := mocks.NewMockDriver(ctrl)
	base := mocks.NewMockDevice(ctrl)
	base.EXPECT().Close(gomock.Any()).Return(nil)
	device := &boardIdentifyDevice{Device: base}
	driver.EXPECT().NewDevice(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, _ string, info sdk.DeviceInfo, _ sdk.SecretBundle) (sdk.NewDeviceResult, error) {
		require.Equal(t, sdk.DeviceClassContainer, info.DeviceClass)
		return sdk.NewDeviceResult{Device: device}, nil
	})
	run := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
	acker := &captureAcker{}
	action := &pb.SetBoardIdentifyAction{Tank: 1, Module: 4, Slot: 2, ModuleReportedId: "psu-4", MacAddress: "aa:bb:cc:dd:ee:01", Mode: "off"}
	run.handleMinerCommand(t.Context(), nil, acker, "identify", withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_SetBoardIdentify{SetBoardIdentify: action}}), nil, discardLogger(t))
	require.True(t, acker.only(t).Succeeded)
	require.Equal(t, sdk.BoardIdentifyRequest{Mode: sdk.BoardIdentifyOff, Board: sdk.BoardIdentifyTarget{Tank: 1, Module: 4, Slot: 2, ModuleReportedID: "psu-4", MACAddress: "aa:bb:cc:dd:ee:01"}}, device.received)
}

func TestBoardIdentifyActionRejectsInvalidModeWithoutDispatch(t *testing.T) {
	d := &boardIdentifyDevice{}
	action := &pb.SetBoardIdentifyAction{Tank: 1, Module: 4, Slot: 2, ModuleReportedId: "psu-4", MacAddress: "aa", Mode: "strobe"}
	_, err := runMinerAction(t.Context(), nil, "identify", "", nil, d, &pb.MinerCommand{Action: &pb.MinerCommand_SetBoardIdentify{SetBoardIdentify: action}})
	require.Error(t, err)
	require.Equal(t, sdk.BoardIdentifyRequest{}, d.received)
}

func TestModuleMiningCommandForwardsAllTargetRejection(t *testing.T) {
	ctrl := gomock.NewController(t)
	driver := mocks.NewMockDriver(ctrl)
	base := mocks.NewMockDevice(ctrl)
	base.EXPECT().Close(gomock.Any()).Return(nil)
	device := &moduleMiningDevice{Device: base, failure: sdk.WithWriteOutcome(errors.New("module mining failed (1/1 boards failed): a: policy rejection"), sdk.WriteRejected, sdk.WriteStageDispatch, sdk.WriteReasonRejected)}
	driver.EXPECT().NewDevice(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(sdk.NewDeviceResult{Device: device}, nil)
	run := &RunCmd{driverGetter: fakeDriverGetter{d: driver}, minerSecrets: nodeSecretProvider{}}
	acker := &captureAcker{}
	action := &pb.SetModuleMiningAction{Mining: new(true), Modules: []*pb.ModuleMiningTarget{{Tank: 1, Module: 1, ReportedId: "a"}}}
	run.handleMinerCommand(t.Context(), nil, acker, "rejected-modules", withTarget(&pb.MinerCommand{Action: &pb.MinerCommand_SetModuleMining{SetModuleMining: action}}), nil, discardLogger(t))
	ack := acker.only(t)
	require.False(t, ack.Succeeded)
	require.Equal(t, pb.AckCode_ACK_CODE_INTERNAL, ack.Code)
	require.Contains(t, ack.ErrorMessage, "a: policy rejection")
	require.Equal(t, sdk.WriteRejected, ack.GetWriteOutcome().GetOutcome())
	require.Equal(t, "dispatch", ack.GetWriteOutcome().GetStage())
	require.Equal(t, "rejected", ack.GetWriteOutcome().GetReason())
}
