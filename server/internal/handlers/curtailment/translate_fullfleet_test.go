package curtailment

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/block/proto-fleet/server/generated/grpc/curtailment/v1"
	"github.com/block/proto-fleet/server/internal/domain/curtailment"
	"github.com/block/proto-fleet/server/internal/domain/curtailment/models"
	"github.com/block/proto-fleet/server/internal/domain/session"
)

func TestToRequestMode_FullFleetTakesNoParams(t *testing.T) {
	t.Parallel()

	mode, fk, err := toRequestMode(pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET, nil, false)
	require.NoError(t, err)
	assert.Equal(t, models.ModeFullFleet, mode)
	assert.Nil(t, fk, "full_fleet takes no fixed_kw params")
}

// FULL_FLEET must reject any set mode_params (fixed_kw, or reserved
// fixed_count / site_power_cap) rather than silently dropping them.
func TestToRequestMode_FullFleetRejectsParams(t *testing.T) {
	t.Parallel()

	_, _, err := toRequestMode(pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET, nil, true)
	require.Error(t, err, "FULL_FLEET with any mode params is a client bug, not a silent drop")
}

func TestToRequestMode_FixedKwRequiresParams(t *testing.T) {
	t.Parallel()

	_, _, err := toRequestMode(pb.CurtailmentMode_CURTAILMENT_MODE_FIXED_KW, nil, false)
	require.Error(t, err, "FIXED_KW requires fixed_kw params")

	params := &pb.FixedKwParams{TargetKw: 100}
	mode, fk, err := toRequestMode(pb.CurtailmentMode_CURTAILMENT_MODE_UNSPECIFIED, params, true)
	require.NoError(t, err, "fixed_kw params identify FIXED_KW when mode is unspecified")
	assert.Equal(t, models.ModeFixedKw, mode)
	assert.Equal(t, params, fk)
}

func TestToRequestMode_ReservedModeRejected(t *testing.T) {
	t.Parallel()

	_, _, err := toRequestMode(pb.CurtailmentMode_CURTAILMENT_MODE_SITE_POWER_CAP, nil, false)
	require.Error(t, err)
}

func TestModeProto_FullFleet(t *testing.T) {
	t.Parallel()
	assert.Equal(t, pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET, modeProto(models.ModeFullFleet))
}

func TestStrategyNameMapsExplicitLeastEfficientFirst(t *testing.T) {
	t.Parallel()

	assert.Equal(t,
		models.StrategyLeastEfficientFirst,
		strategyName(pb.CurtailmentStrategy_CURTAILMENT_STRATEGY_LEAST_EFFICIENT_FIRST),
	)
}

func TestToPreviewRequestMapsPostEventCooldown(t *testing.T) {
	t.Parallel()

	req := &pb.PreviewCurtailmentPlanRequest{
		Mode:     pb.CurtailmentMode_CURTAILMENT_MODE_FIXED_KW,
		Strategy: pb.CurtailmentStrategy_CURTAILMENT_STRATEGY_LEAST_EFFICIENT_FIRST,
		Level:    pb.CurtailmentLevel_CURTAILMENT_LEVEL_FULL,
		Priority: pb.CurtailmentPriority_CURTAILMENT_PRIORITY_NORMAL,
		Scope:    &pb.PreviewCurtailmentPlanRequest_WholeOrg{WholeOrg: &pb.ScopeWholeOrg{}},
		ModeParams: &pb.PreviewCurtailmentPlanRequest_FixedKw{
			FixedKw: &pb.FixedKwParams{TargetKw: 100},
		},
		PostEventCooldownSec: 600,
	}

	preview, err := toPreviewRequest(req, 42)
	require.NoError(t, err)
	assert.Equal(t, int32(600), preview.PostEventCooldownSec)
}

func TestToStartRequestMapsPostEventCooldown(t *testing.T) {
	t.Parallel()

	req := &pb.StartCurtailmentRequest{
		Mode:     pb.CurtailmentMode_CURTAILMENT_MODE_FIXED_KW,
		Strategy: pb.CurtailmentStrategy_CURTAILMENT_STRATEGY_LEAST_EFFICIENT_FIRST,
		Level:    pb.CurtailmentLevel_CURTAILMENT_LEVEL_FULL,
		Priority: pb.CurtailmentPriority_CURTAILMENT_PRIORITY_NORMAL,
		Scope:    &pb.StartCurtailmentRequest_WholeOrg{WholeOrg: &pb.ScopeWholeOrg{}},
		ModeParams: &pb.StartCurtailmentRequest_FixedKw{
			FixedKw: &pb.FixedKwParams{TargetKw: 100},
		},
		PostEventCooldownSec: 900,
	}

	start, err := toStartRequest(req, &session.Info{OrganizationID: 42, UserID: 7})
	require.NoError(t, err)
	assert.Equal(t, int32(900), start.PostEventCooldownSec)
}

// A full_fleet event echoes the (empty) full_fleet mode params on the wire.
func TestPopulateEventModeParams_FullFleet(t *testing.T) {
	t.Parallel()

	out := &pb.CurtailmentEvent{}
	populateEventModeParams(out, &models.Event{Mode: models.ModeFullFleet})
	assert.NotNil(t, out.GetFullFleet(), "full_fleet event sets the full_fleet oneof")
	assert.Nil(t, out.GetFixedKw())
}

func TestToStartResponse_ClosedLoopFullFleetReturnsActiveTargetlessEvent(t *testing.T) {
	t.Parallel()

	startedAt := time.Date(2026, 6, 4, 11, 0, 0, 0, time.UTC)
	plan := &curtailment.Plan{StartState: models.EventStateActive,
		StartedAt: &startedAt,
		Selected: []curtailment.SelectedDevice{
			{DeviceIdentifier: "miner-a", PowerW: 3000},
		},
	}
	req := &pb.StartCurtailmentRequest{
		Mode:  pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET,
		Scope: &pb.StartCurtailmentRequest_WholeOrg{WholeOrg: &pb.ScopeWholeOrg{}},
	}

	event := toStartResponse(plan, req).GetEvent()
	require.NotNil(t, event)
	assert.Equal(t, pb.CurtailmentEventState_CURTAILMENT_EVENT_STATE_ACTIVE, event.GetState())
	assert.Empty(t, event.GetTargets())
	assert.Equal(t, int32(0), event.GetTargetRollup().GetTotal())
	require.NotNil(t, event.GetStartedAt())
	assert.Equal(t, plan.StartedAt.Unix(), event.GetStartedAt().AsTime().Unix())
	assert.Nil(t, event.GetEndedAt())
}

func TestToStartResponse_MultiSiteFullFleetReturnsActiveTargetlessEvent(t *testing.T) {
	t.Parallel()

	startedAt := time.Date(2026, 6, 4, 11, 0, 0, 0, time.UTC)
	plan := &curtailment.Plan{StartState: models.EventStateActive,
		StartedAt: &startedAt,
		Selected: []curtailment.SelectedDevice{
			{DeviceIdentifier: "miner-a", PowerW: 3000},
		},
	}
	req := &pb.StartCurtailmentRequest{
		Mode: pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET,
		Scopes: []*pb.CurtailmentScope{
			{Scope: &pb.CurtailmentScope_Site{Site: &pb.ScopeSite{SiteId: 99}}},
			{Scope: &pb.CurtailmentScope_Site{Site: &pb.ScopeSite{SiteId: 100}}},
		},
	}

	event := toStartResponse(plan, req).GetEvent()
	require.NotNil(t, event)
	assert.Equal(t, pb.CurtailmentEventState_CURTAILMENT_EVENT_STATE_ACTIVE, event.GetState())
	assert.Empty(t, event.GetTargets())
	assert.Equal(t, int32(0), event.GetTargetRollup().GetTotal())
	require.NotNil(t, event.GetStartedAt())
	assert.Equal(t, plan.StartedAt.Unix(), event.GetStartedAt().AsTime().Unix())
	assert.Nil(t, event.GetEndedAt())
}

func TestToStartResponse_TopologyFullFleetReturnsActiveTargetlessEvent(t *testing.T) {
	t.Parallel()

	for _, selected := range [][]curtailment.SelectedDevice{
		nil,
		{{DeviceIdentifier: "miner-a", PowerW: 3000}},
	} {
		plan := &curtailment.Plan{StartState: models.EventStateActive, Selected: selected}
		req := &pb.StartCurtailmentRequest{
			Mode: pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET,
			Scopes: []*pb.CurtailmentScope{{
				Scope: &pb.CurtailmentScope_Building{Building: &pb.ScopeBuilding{BuildingId: 7}},
			}},
		}

		event := toStartResponse(plan, req).GetEvent()
		require.NotNil(t, event)
		assert.Equal(t, pb.CurtailmentEventState_CURTAILMENT_EVENT_STATE_ACTIVE, event.GetState())
		assert.Empty(t, event.GetTargets())
		assert.Equal(t, int32(0), event.GetTargetRollup().GetTotal())
	}
}

func TestToStartResponse_AllPairedTopologyFullFleetUsesBoundedTargetRollup(t *testing.T) {
	t.Parallel()

	plan := &curtailment.Plan{StartState: models.EventStateActive,
		Selected: []curtailment.SelectedDevice{
			{DeviceIdentifier: "online", PowerW: 3000},
			{DeviceIdentifier: "offline", TargetState: models.TargetStateUnavailable, LastError: "offline"},
		},
		PolicyTargetCount:      2,
		UnavailableTargetCount: 1,
	}
	req := &pb.StartCurtailmentRequest{
		Mode: pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET,
		Scopes: []*pb.CurtailmentScope{{
			Scope: &pb.CurtailmentScope_Group{Group: &pb.ScopeGroup{GroupId: 9}},
		}},
		ForceIncludeAllPairedMiners: true,
	}

	event := toStartResponse(plan, req).GetEvent()
	require.NotNil(t, event)
	assert.Equal(t, pb.CurtailmentEventState_CURTAILMENT_EVENT_STATE_ACTIVE, event.GetState())
	assert.Empty(t, event.GetTargets())
	assert.Equal(t, int32(1), event.GetTargetRollup().GetPending())
	assert.Equal(t, int32(1), event.GetTargetRollup().GetUnavailable())
	assert.Equal(t, int32(2), event.GetTargetRollup().GetTotal())
}

func TestToStartResponse_AllPairedFullFleetUsesBoundedTargetRollup(t *testing.T) {
	t.Parallel()

	startedAt := time.Date(2026, 6, 4, 11, 0, 0, 0, time.UTC)
	plan := &curtailment.Plan{StartState: models.EventStateActive,
		StartedAt: &startedAt,
		Selected: []curtailment.SelectedDevice{
			{DeviceIdentifier: "online", PowerW: 3000},
			{DeviceIdentifier: "offline", TargetState: models.TargetStateUnavailable, LastError: "offline"},
		},
		PolicyTargetCount:      2,
		UnavailableTargetCount: 1,
	}
	req := &pb.StartCurtailmentRequest{
		Mode:                        pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET,
		Scope:                       &pb.StartCurtailmentRequest_WholeOrg{WholeOrg: &pb.ScopeWholeOrg{}},
		ForceIncludeAllPairedMiners: true,
	}

	event := toStartResponse(plan, req).GetEvent()
	require.NotNil(t, event)
	assert.Equal(t, pb.CurtailmentEventState_CURTAILMENT_EVENT_STATE_ACTIVE, event.GetState())
	assert.Empty(t, event.GetTargets())
	assert.Equal(t, int32(1), event.GetTargetRollup().GetPending())
	assert.Equal(t, int32(1), event.GetTargetRollup().GetUnavailable())
	assert.Equal(t, int32(2), event.GetTargetRollup().GetTotal())
}

// Mirrors the persisted state: an all-paired start whose every paired miner
// is unavailable holds in pending, so the synchronous response must not
// claim the event is actively enforcing.
func TestToStartResponse_AllPairedAllUnavailableReturnsPending(t *testing.T) {
	t.Parallel()

	plan := &curtailment.Plan{StartState: models.EventStatePending,
		Selected: []curtailment.SelectedDevice{
			{DeviceIdentifier: "offline", TargetState: models.TargetStateUnavailable, LastError: "offline"},
			{DeviceIdentifier: "auth-needed", TargetState: models.TargetStateUnavailable, LastError: "authentication_needed"},
		},
		PolicyTargetCount:      2,
		UnavailableTargetCount: 2,
	}
	req := &pb.StartCurtailmentRequest{
		Mode:                        pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET,
		Scope:                       &pb.StartCurtailmentRequest_WholeOrg{WholeOrg: &pb.ScopeWholeOrg{}},
		ForceIncludeAllPairedMiners: true,
	}

	event := toStartResponse(plan, req).GetEvent()
	require.NotNil(t, event)
	assert.Equal(t, pb.CurtailmentEventState_CURTAILMENT_EVENT_STATE_PENDING, event.GetState())
	assert.Nil(t, event.GetStartedAt())
	assert.Empty(t, event.GetTargets())
	assert.Equal(t, int32(0), event.GetTargetRollup().GetPending())
	assert.Equal(t, int32(2), event.GetTargetRollup().GetUnavailable())
	assert.Equal(t, int32(2), event.GetTargetRollup().GetTotal())
}

func TestToStartResponse_EmptyAllPairedTopologyReturnsPending(t *testing.T) {
	t.Parallel()

	plan := &curtailment.Plan{StartState: models.EventStatePending}
	req := &pb.StartCurtailmentRequest{
		Mode: pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET,
		Scopes: []*pb.CurtailmentScope{{
			Scope: &pb.CurtailmentScope_Building{Building: &pb.ScopeBuilding{BuildingId: 7}},
		}},
		ForceIncludeAllPairedMiners: true,
	}

	event := toStartResponse(plan, req).GetEvent()

	require.NotNil(t, event)
	assert.Equal(t, pb.CurtailmentEventState_CURTAILMENT_EVENT_STATE_PENDING, event.GetState())
	assert.Nil(t, event.GetStartedAt())
	assert.Empty(t, event.GetTargets())
	assert.Equal(t, int32(0), event.GetTargetRollup().GetTotal())
}

func TestToPreviewResponse_AllPairedUsesBoundedCounts(t *testing.T) {
	t.Parallel()

	plan := &curtailment.Plan{
		Selected: []curtailment.SelectedDevice{
			{DeviceIdentifier: "online", PowerW: 3000},
			{DeviceIdentifier: "offline", TargetState: models.TargetStateUnavailable, LastError: "offline"},
			{DeviceIdentifier: "ct1-online"},
			{DeviceIdentifier: "ct1-offline", TargetState: models.TargetStateUnavailable, LastError: "offline"},
		},
		Skipped: []curtailment.SkippedDevice{
			{DeviceIdentifier: "unpaired", Reason: curtailment.SkipPairing},
			{DeviceIdentifier: "ct1-old", Reason: curtailment.SkipContainerNotReady},
			{DeviceIdentifier: "ct1-busy", Reason: curtailment.SkipActiveEvent},
		},
		Containers: map[string]models.ContainerCurtailReadiness{
			"ct1-old":     {Name: "CT1-A", Refusal: "needs an update"},
			"ct1-busy":    {Name: "CT1-B", Refusal: "needs an update"},
			"ct1-online":  {Name: "CT1-C"},
			"ct1-offline": {Name: "CT1-D", Refusal: "needs an update"},
		},
		EstimatedReductionKW:   3,
		PolicyTargetCount:      4,
		UnavailableTargetCount: 2,
	}
	req := &pb.PreviewCurtailmentPlanRequest{
		Mode:                        pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET,
		Scope:                       &pb.PreviewCurtailmentPlanRequest_WholeOrg{WholeOrg: &pb.ScopeWholeOrg{}},
		ForceIncludeAllPairedMiners: true,
	}

	resp := toPreviewResponse(plan, req)
	require.NotNil(t, resp)
	assert.Empty(t, resp.GetCandidates())
	// The summary leaves out miners, but an operator must know about a container.
	require.Len(t, resp.GetSkippedCandidates(), 2)
	assert.Equal(t, "CT1-A", resp.GetSkippedCandidates()[0].GetContainerName())
	assert.Equal(t, "needs an update", resp.GetSkippedCandidates()[0].GetDescription())
	assert.Equal(t, "CT1-B", resp.GetSkippedCandidates()[1].GetContainerName())
	assert.Empty(t, resp.GetSkippedCandidates()[1].GetDescription(), "the other event is the reason")
	// This container is a target, so the count includes it. Only its name is new.
	require.Len(t, resp.GetUnavailableContainers(), 1)
	assert.Equal(t, "CT1-D", resp.GetUnavailableContainers()[0].GetContainerName())
	assert.Equal(t, "offline", resp.GetUnavailableContainers()[0].GetReason())
	assert.Equal(t, uint32(4), resp.GetPolicyTargetCount())
	assert.Equal(t, uint32(2), resp.GetUnavailableTargetCount())
	assert.Equal(t, 3.0, resp.GetEstimatedReductionKw())
}

// Device-list FULL_FLEET remains an open-loop snapshot. Empty snapshots complete
// on arrival and the synchronous Start response must carry the completion time.
func TestToStartResponse_DeviceListFullFleetEmptyCarriesEndedAt(t *testing.T) {
	t.Parallel()

	endedAt := time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)
	plan := &curtailment.Plan{StartState: models.EventStateCompleted, EndedAt: &endedAt} // no Selected -> empty full_fleet
	req := &pb.StartCurtailmentRequest{
		Mode:  pb.CurtailmentMode_CURTAILMENT_MODE_FULL_FLEET,
		Scope: &pb.StartCurtailmentRequest_DeviceIdentifiers{DeviceIdentifiers: &pb.ScopeDeviceList{DeviceIdentifiers: []string{"miner-a"}}},
	}

	event := toStartResponse(plan, req).GetEvent()
	require.NotNil(t, event)
	assert.Equal(t, pb.CurtailmentEventState_CURTAILMENT_EVENT_STATE_COMPLETED, event.GetState())
	require.NotNil(t, event.GetEndedAt(), "empty full_fleet Start response must carry the completion time")
	assert.Equal(t, endedAt.Unix(), event.GetEndedAt().AsTime().Unix())
}
