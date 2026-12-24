package plugins

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

type controllerRecordsDevice struct {
	sdk.Device
	kinds []string
}

func (d *controllerRecordsDevice) ControllerRecords(_ context.Context, req sdk.ControllerRecordsRequest) (sdk.ControllerRecordsResult, error) {
	d.kinds = append(d.kinds, req.Kind)
	if req.Evidence != nil {
		return sdk.ControllerRecordsResult{Evidence: &sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead}}, nil
	}
	return sdk.ControllerRecordsResult{Logs: &sdk.ControllerLogSnapshot{Coverage: sdk.ControllerLogRetained}}, nil
}

func TestOlderPluginServesLogsButNotRecoveryEvidence(t *testing.T) {
	logs := sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindLogs, Logs: &sdk.ControllerLogQuery{Limit: 1}}
	evidence := sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindEvidenceList, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: "02:c1:00:00:00:01"}}
	device := &controllerRecordsDevice{}
	miner := &PluginMiner{sdkDevice: device, caps: sdk.Capabilities{sdk.CapabilityControllerRecords: true}}

	_, err := miner.ControllerRecords(t.Context(), logs)
	require.NoError(t, err)
	_, err = miner.ControllerRecords(t.Context(), evidence)
	require.True(t, fleeterror.IsUnimplementedError(err), "got %v", err)
	require.True(t, devicewrite.IsNotDispatched(err))
	require.Equal(t, []string{sdk.ControllerRecordsKindLogs}, device.kinds)

	miner.caps[sdk.CapabilityRecoveryEvidence] = true
	result, err := miner.ControllerRecords(t.Context(), evidence)
	require.NoError(t, err)
	require.Equal(t, sdk.RecoveryEvidenceRead, result.Evidence.Outcome)
}
