package remotenode

import (
	"context"
	"testing"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

// An older node accepts these commands for a container, but its driver refuses
// them. Name the newer protocol so the server refuses the command first. A stop
// needs one more version, because an event must be able to undo it. Rigs keep the
// original minimum.
func TestContainerCurtailmentNodeVersions(t *testing.T) {
	const (
		v1  = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1
		v24 = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V24
		v25 = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V25
		v26 = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V26
	)
	for name, tc := range map[string]struct {
		run            func(context.Context, *Miner) error
		rig, container gatewaypb.CommandProtocolVersion
	}{
		"curtail": {func(ctx context.Context, m *Miner) error {
			return m.Curtail(ctx, sdk.CurtailRequest{Level: sdk.CurtailLevelFull})
		}, v1, v25},
		"uncurtail": {func(ctx context.Context, m *Miner) error {
			return m.Uncurtail(ctx, sdk.UncurtailRequest{})
		}, v1, v24},
		"resume": {func(ctx context.Context, m *Miner) error {
			_, err := m.ContainerMining(ctx, sdk.ContainerMiningRequest{Action: sdk.ContainerMiningResume})
			return err
		}, v24, v24},
		"sleep": {func(ctx context.Context, m *Miner) error {
			_, err := m.ContainerMining(ctx, sdk.ContainerMiningRequest{Action: sdk.ContainerMiningSleep})
			return err
		}, v26, v26},
	} {
		t.Run(name, func(t *testing.T) {
			sender := &fakeSender{ack: &gatewaypb.ControlAck{Code: gatewaypb.AckCode_ACK_CODE_OK, Succeeded: true, Payload: []byte(`{}`)}}
			miner := newTestMiner(t, sender)
			require.NoError(t, tc.run(t.Context(), miner))
			require.Equal(t, tc.rig, sender.minimumCommandProtocolVersion)
			miner.desc.DeviceClass = commonpb.DeviceClass_DEVICE_CLASS_CONTAINER
			require.NoError(t, tc.run(t.Context(), miner))
			require.Equal(t, tc.container, sender.minimumCommandProtocolVersion)
		})
	}
	version, err := minimumCommandProtocolVersion(&gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_ContainerMining{ContainerMining: &gatewaypb.ContainerMiningAction{Request: []byte(`{"action":"later"}`)}}})
	require.NoError(t, err)
	require.Equal(t, v24, version, "an unknown request must not reach an older node")
}
