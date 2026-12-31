package sqlstores_test

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/block/proto-fleet/server/internal/domain/curtailment/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/testutil"
)

// Pins the live per-event rollup on the active-events list: aggregate counts
// cover every target state (dispatching/dispatched conflated, unavailable
// included), and target-less events aggregate to a zeroed non-nil rollup
// instead of failing or returning nil.
func TestSQLCurtailmentStore_ListActiveEvents_ReturnsLiveTargetRollups(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database integration test in short mode")
	}

	testContext := testutil.NewDatabaseService(t, nil)
	user := testContext.CreateSuperAdminUser()
	ctx := t.Context()
	store := sqlstores.NewSQLCurtailmentStore(testContext.DB)

	targetedUUID := uuid.New()
	offlineReason := "offline"
	authNeededReason := "authentication_needed"
	unavailableOfflineTarget := curtailmentStoreTestTarget("rollup-unavailable-offline", models.TargetStateUnavailable, models.DesiredStateCurtailed)
	unavailableOfflineTarget.LastError = &offlineReason
	unavailableAuthNeededTarget := curtailmentStoreTestTarget("rollup-unavailable-auth-needed", models.TargetStateUnavailable, models.DesiredStateCurtailed)
	unavailableAuthNeededTarget.LastError = &authNeededReason
	_, err := store.InsertEventWithTargets(
		ctx,
		curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, targetedUUID, models.EventStateActive, "active-rollup-targeted"),
		[]models.InsertTargetParams{
			curtailmentStoreTestTarget("rollup-pending", models.TargetStatePending, models.DesiredStateCurtailed),
			curtailmentStoreTestTarget("rollup-dispatching", models.TargetStateDispatching, models.DesiredStateCurtailed),
			curtailmentStoreTestTarget("rollup-dispatched", models.TargetStateDispatched, models.DesiredStateCurtailed),
			curtailmentStoreTestTarget("rollup-confirmed-a", models.TargetStateConfirmed, models.DesiredStateCurtailed),
			curtailmentStoreTestTarget("rollup-confirmed-b", models.TargetStateConfirmed, models.DesiredStateCurtailed),
			curtailmentStoreTestTarget("rollup-drifted", models.TargetStateDrifted, models.DesiredStateCurtailed),
			unavailableOfflineTarget,
			unavailableAuthNeededTarget,
			curtailmentStoreTestTarget("rollup-resolved", models.TargetStateResolved, models.DesiredStateActive),
			curtailmentStoreTestTarget("rollup-released", models.TargetStateReleased, models.DesiredStateActive),
			curtailmentStoreTestTarget("rollup-restore-failed", models.TargetStateRestoreFailed, models.DesiredStateActive),
		},
	)
	require.NoError(t, err)

	targetlessUUID := uuid.New()
	_, err = store.InsertEventWithTargets(
		ctx,
		curtailmentStoreClosedLoopFullFleetEvent(user.OrganizationID, user.DatabaseID, targetlessUUID, models.ScopeTypeWholeOrg, 0, "active-rollup-targetless"),
		nil,
	)
	require.NoError(t, err)

	events, err := store.ListActiveEvents(ctx, user.OrganizationID)
	require.NoError(t, err)

	byUUID := make(map[uuid.UUID]*models.Event, len(events))
	for _, event := range events {
		byUUID[event.EventUUID] = event
	}

	targeted := byUUID[targetedUUID]
	require.NotNil(t, targeted)
	require.NotNil(t, targeted.TargetRollup)
	assert.Equal(t, &models.TargetRollup{
		Pending:       1,
		Dispatched:    2, // dispatching + dispatched conflate in operator rollups
		Confirmed:     2,
		Drifted:       1,
		Resolved:      1,
		Released:      1,
		RestoreFailed: 1,
		Unavailable:   2,
		Total:         11,
		UnavailableReasons: []models.TargetUnavailableReasonCount{
			{Reason: "authentication_needed", Count: 1},
			{Reason: "offline", Count: 1},
		},
		FailureCount: 1,
		FailureReasons: []models.TargetFailureReason{
			{Phase: models.TargetPhaseRestore, Reason: "unknown", Count: 1, DeviceNames: []string{"rollup-restore-failed"}},
		},
	}, targeted.TargetRollup)

	targetless := byUUID[targetlessUUID]
	require.NotNil(t, targetless)
	require.NotNil(t, targetless.TargetRollup, "target-less events must carry a zeroed rollup, not nil")
	assert.Equal(t, &models.TargetRollup{}, targetless.TargetRollup)

	detailRollup, err := store.GetTargetRollupByEvent(ctx, user.OrganizationID, targetedUUID)
	require.NoError(t, err)
	assert.Equal(t, targeted.TargetRollup, detailRollup)
}

// An event completes with failures also if a device that failed to curtail was
// restored. The reasons must explain that event too, and tell which devices failed.
func TestSQLCurtailmentStore_FailureReasonsExplainEachFailedTarget(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database integration test in short mode")
	}

	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx, store := t.Context(), sqlstores.NewSQLCurtailmentStore(fixture.DB)
	type failure struct {
		name, state, desired, curtailState, lastError, curtailError string
	}
	insert := func(label string, failures ...failure) uuid.UUID {
		var targets []models.InsertTargetParams
		identifiers := make([]string, len(failures))
		for i, failure := range failures {
			device := fixture.CreateDevice(user.OrganizationID, "proto")
			identifiers[i] = device.ID
			_, err := fixture.DB.ExecContext(ctx, `UPDATE device SET custom_name = $2 WHERE id = $1`, device.DatabaseID, failure.name)
			require.NoError(t, err)
			targets = append(targets, curtailmentStoreTestTarget(device.ID, models.TargetStateResolved, models.DesiredStateActive))
		}
		eventUUID := uuid.New()
		event, err := store.InsertEventWithTargets(ctx, curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, eventUUID, models.EventStateRestoring, label), targets)
		require.NoError(t, err)
		for i, failure := range failures {
			_, err := fixture.DB.ExecContext(ctx, `
				UPDATE curtailment_target
				SET state = $3, desired_state = $4, curtail_state = $5, last_error = NULLIF($6, ''), curtail_last_error = NULLIF($7, '')
				WHERE curtailment_event_id = $1 AND device_identifier = $2`,
				event.ID, identifiers[i], failure.state, failure.desired, failure.curtailState, failure.lastError, failure.curtailError)
			require.NoError(t, err)
		}
		return eventUUID
	}

	const node, isolated = "update the Fleet Node", "isolated boards still mine"
	mixed := insert("mixed",
		failure{"CT1 D", "restore_failed", "curtailed", "restore_failed", node, node},
		failure{"CT1 B", "restore_failed", "curtailed", "restore_failed", node, node},
		failure{"CT1 C", "restore_failed", "curtailed", "restore_failed", node, node},
		failure{"CT1 A", "restore_failed", "curtailed", "restore_failed", node, node},
		failure{"CT1 E", "resolved", "active", "restore_failed", "", isolated},
		failure{"Rig 1", "restore_failed", "active", "confirmed", "restore telemetry timeout", ""},
		failure{"Rig 2", "resolved", "active", "confirmed", "", "an earlier attempt failed"},
	)
	many := make([]failure, 12)
	for i := range many {
		many[i] = failure{fmt.Sprintf("Rig %02d", i), "restore_failed", "active", "confirmed", fmt.Sprintf("no route to 192.0.2.%d", i), ""}
	}
	crowded := insert("crowded", many...)

	want := []models.TargetFailureReason{
		{Phase: models.TargetPhaseCurtail, Reason: node, Count: 4, DeviceNames: []string{"CT1 A", "CT1 B", "CT1 C"}},
		{Phase: models.TargetPhaseCurtail, Reason: isolated, Count: 1, DeviceNames: []string{"CT1 E"}},
		{Phase: models.TargetPhaseRestore, Reason: "restore telemetry timeout", Count: 1, DeviceNames: []string{"Rig 1"}},
	}
	detail, err := store.GetTargetRollupByEvent(ctx, user.OrganizationID, mixed)
	require.NoError(t, err)
	assert.Equal(t, want, detail.FailureReasons)
	assert.Equal(t, int64(6), detail.FailureCount)
	assert.Equal(t, int64(5), detail.RestoreFailed, "CT1 E is restored now")

	events, err := store.ListActiveEvents(ctx, user.OrganizationID)
	require.NoError(t, err)
	listed := map[uuid.UUID]*models.TargetRollup{}
	for _, event := range events {
		listed[event.EventUUID] = event.TargetRollup
	}
	assert.Equal(t, detail, listed[mixed])
	assert.Len(t, listed[crowded].FailureReasons, 10, "the response stays small if each device fails for its own reason")
	assert.Equal(t, int64(12), listed[crowded].FailureCount)
}
