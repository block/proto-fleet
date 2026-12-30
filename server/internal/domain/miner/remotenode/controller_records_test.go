package remotenode

import (
	"testing"
	"time"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestControllerRecordsCommandRequiresV11AndDecodesBoundedResult(t *testing.T) {
	req := sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindLogs, ControllerID: "ct1-a", Logs: &sdk.ControllerLogQuery{Limit: 10, Component: "plant"}}
	want := sdk.ControllerRecordsResult{ControllerID: "ct1-a", ControllerIDs: []string{"ct1-a"}, Logs: &sdk.ControllerLogSnapshot{Coverage: sdk.ControllerLogNoResponse}}
	payload, err := sdk.EncodeControllerRecords(want)
	require.NoError(t, err)
	sender := &fakeSender{ack: &gatewaypb.ControlAck{Code: gatewaypb.AckCode_ACK_CODE_OK, Succeeded: true, Payload: payload}}
	got, err := newTestMiner(t, sender).ControllerRecords(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V11, sender.minimumCommandProtocolVersion)

	var wire gatewaypb.AgentCommand
	require.NoError(t, proto.Unmarshal(sender.cmd.Payload, &wire))
	action := wire.GetMinerCommand().GetControllerRecords()
	require.NotNil(t, action)
	decoded, err := sdk.DecodeControllerRecordsRequest(action.Request)
	require.NoError(t, err)
	require.Equal(t, req, decoded)

	_, physical := physicalWriteKind(wire.GetMinerCommand())
	require.False(t, physical, "reading controller records is not a physical write")
}

func TestControllerRecordsCommandRejectsInvalidRequestsAndResults(t *testing.T) {
	sender := &fakeSender{ack: &gatewaypb.ControlAck{Code: gatewaypb.AckCode_ACK_CODE_OK, Succeeded: true, Payload: []byte(`{"audit":{"events":[],"limit_reached":false}}`)}}
	miner := newTestMiner(t, sender)
	_, err := miner.ControllerRecords(t.Context(), sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindLogs})
	require.True(t, devicewrite.IsNotDispatched(err))
	require.Nil(t, sender.cmd)

	_, err = miner.ControllerRecords(t.Context(), sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindLogs, Logs: &sdk.ControllerLogQuery{Limit: 1}})
	require.Error(t, err, "an audit page cannot answer a log read")
}

func TestRecoveryEvidenceCommandRequiresV23AndKeepsTheDocument(t *testing.T) {
	document := []byte("{ \"b\": 1, \"a\": \"<\u2028>\" }\n")
	query := &sdk.RecoveryEvidenceQuery{MACAddress: "02:c1:00:00:00:01", EvidenceID: "snapshot-1"}
	req := sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindEvidence, Evidence: query}
	want := sdk.ControllerRecordsResult{ControllerID: "ct1-a", Evidence: &sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead, Snapshot: &sdk.RecoveryEvidenceSnapshot{
		Summary: sdk.RecoveryEvidenceSummary{EvidenceID: query.EvidenceID, MACAddress: query.MACAddress, CapturedAt: time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)}, Document: document,
	}}}
	payload, err := sdk.EncodeControllerRecords(want)
	require.NoError(t, err)
	sender := &fakeSender{ack: &gatewaypb.ControlAck{Code: gatewaypb.AckCode_ACK_CODE_OK, Succeeded: true, Payload: payload}}
	got, err := newTestMiner(t, sender).ControllerRecords(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V23, sender.minimumCommandProtocolVersion)

	var wire gatewaypb.AgentCommand
	require.NoError(t, proto.Unmarshal(sender.cmd.Payload, &wire))
	_, physical := physicalWriteKind(wire.GetMinerCommand())
	require.False(t, physical, "reading recovery evidence is not a physical write")

	other := req
	other.Evidence = &sdk.RecoveryEvidenceQuery{MACAddress: "02:c1:00:00:00:02", EvidenceID: query.EvidenceID}
	_, err = newTestMiner(t, sender).ControllerRecords(t.Context(), other)
	require.ErrorContains(t, err, "another hashboard", "a node cannot relay another board's snapshot")
}

func TestControllerRecordsVersionPerKind(t *testing.T) {
	for name, tc := range map[string]struct {
		request string
		want    gatewaypb.CommandProtocolVersion
	}{
		"logs":          {`{"kind":"logs","logs":{"limit":1}}`, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V11},
		"audit":         {`{"kind":"audit","audit":{"start":"2026-11-14T08:00:00Z","end":"2026-11-14T09:00:00Z","limit":1}}`, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V11},
		"evidence list": {`{"kind":"recovery_evidence_list","evidence":{"mac_address":"02:c1:00:00:00:01"}}`, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V23},
		"undecodable":   {`{"kind":"traces"}`, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V23},
	} {
		version, err := minimumCommandProtocolVersion(&gatewaypb.MinerCommand{Action: &gatewaypb.MinerCommand_ControllerRecords{ControllerRecords: &gatewaypb.ControllerRecordsAction{Request: []byte(tc.request)}}})
		require.NoError(t, err)
		require.Equal(t, tc.want, version, name)
	}
}
