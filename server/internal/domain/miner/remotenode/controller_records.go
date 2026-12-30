package remotenode

import (
	"context"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// Recovery evidence reads added request fields that older nodes reject. Log and
// audit reads keep their minimum, so an older node still serves them.
const (
	ControllerRecordsCommandProtocolVersion = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V11
	RecoveryEvidenceCommandProtocolVersion  = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V23
)

// controllerRecordsCommandVersion takes the newer minimum for a request it
// cannot decode, so an older node never sees one.
func controllerRecordsCommandVersion(action *gatewaypb.ControllerRecordsAction) gatewaypb.CommandProtocolVersion {
	if req, err := sdk.DecodeControllerRecordsRequest(action.GetRequest()); err == nil && req.Evidence == nil {
		return ControllerRecordsCommandProtocolVersion
	}
	return RecoveryEvidenceCommandProtocolVersion
}

// ControllerRecords runs the bounded read on the assigned Fleet Node, next to
// the controller; only the bounded result crosses the gateway.
func (m *Miner) ControllerRecords(ctx context.Context, req sdk.ControllerRecordsRequest) (sdk.ControllerRecordsResult, error) {
	var result sdk.ControllerRecordsResult
	if err := req.Validate(); err != nil {
		return result, devicewrite.NotDispatched(err)
	}
	data, err := sdk.EncodeControllerRecords(req)
	if err != nil {
		return result, devicewrite.NotDispatched(err)
	}
	ack, err := m.send(ctx, &gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_ControllerRecords{ControllerRecords: &gatewaypb.ControllerRecordsAction{Request: data}}})
	if err != nil {
		return result, err
	}
	if err := ackToError(ack); err != nil {
		return result, err
	}
	return sdk.DecodeControllerRecordsResult(ack.GetPayload(), req)
}
