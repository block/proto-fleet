package remotenode

import (
	"context"
	"encoding/json"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

const (
	// ContainerCurtailCommandProtocolVersion is the oldest Fleet Node command
	// protocol that can stop a container and reliably start it again. A V24 node
	// also accepts the stop. But it can report a container that an operator stopped
	// as active, and it does not check the software of the controllers.
	ContainerCurtailCommandProtocolVersion = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V25
	// ContainerRestoreCommandProtocolVersion is the oldest command protocol that
	// can restore or resume a container.
	ContainerRestoreCommandProtocolVersion = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V24
)

// ContainerMiningCommandVersion is the oldest command protocol that runs r.
func ContainerMiningCommandVersion(r sdk.ContainerMiningRequest) gatewaypb.CommandProtocolVersion {
	switch r.Action {
	case sdk.ContainerMiningResume:
		return ContainerRestoreCommandProtocolVersion
	case sdk.ContainerMiningSleep:
		return gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V26
	default:
		return gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V8
	}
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
