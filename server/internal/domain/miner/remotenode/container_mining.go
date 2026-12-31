package remotenode

import (
	"context"
	"encoding/json"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// ContainerCurtailCommandProtocolVersion is the oldest Fleet Node command
// protocol whose nodes can curtail, restore or resume a container. An older
// node accepts Curtail but its driver refuses it.
const ContainerCurtailCommandProtocolVersion = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V24

// ContainerMiningCommandVersion is the oldest command protocol that runs r.
func ContainerMiningCommandVersion(r sdk.ContainerMiningRequest) gatewaypb.CommandProtocolVersion {
	if r.Action == sdk.ContainerMiningResume {
		return ContainerCurtailCommandProtocolVersion
	}
	return gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V8
}

func (m *Miner) ContainerMining(ctx context.Context, r sdk.ContainerMiningRequest) (sdk.ContainerMiningResult, error) {
	var result sdk.ContainerMiningResult
	if err := r.Validate(); err != nil {
		return result, devicewrite.NotDispatched(err)
	}
	data, err := json.Marshal(r)
	if err != nil {
		return result, devicewrite.NotDispatched(err)
	}
	ack, err := m.send(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_ContainerMining{ContainerMining: &gatewaypb.ContainerMiningAction{Request: data}}})
	if err != nil {
		return result, err
	}
	if err := ackToError(ack); err != nil {
		return result, err
	}
	return sdk.DecodeContainerMiningResult(ack.GetPayload(), r)
}
