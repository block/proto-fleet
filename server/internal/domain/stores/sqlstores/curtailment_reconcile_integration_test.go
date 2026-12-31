package sqlstores_test

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	collectionpb "github.com/block/proto-fleet/server/generated/grpc/collection/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/curtailment/models"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/migrations"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// Retry history was the only send evidence before curtail_possibly_sent, so
// the upgrade keeps live events' retried targets owing a compensating Uncurtail.
func TestSQLCurtailmentStore_SendEvidenceUpgradeKeepsRetriedLiveTargets(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Postgres")
	}
	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx := t.Context()
	db := fixture.DB
	store := sqlstores.NewSQLCurtailmentStore(db)
	insert := func(label string, devices ...string) int64 {
		t.Helper()
		targets := make([]models.InsertTargetParams, 0, len(devices))
		for _, device := range devices {
			targets = append(targets, curtailmentStoreTestTarget(device, models.TargetStatePending, models.DesiredStateCurtailed))
		}
		inserted, err := store.InsertEventWithTargets(ctx, curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, uuid.New(), models.EventStateActive, label), targets)
		require.NoError(t, err)
		return inserted.ID
	}
	insert("upgrade-live", "upgrade-retried", "upgrade-curtail-retried", "upgrade-fresh")
	ended := insert("upgrade-ended", "upgrade-ended-retried")
	for _, statement := range []string{
		`UPDATE curtailment_target SET retry_count = 2 WHERE device_identifier IN ('upgrade-retried', 'upgrade-ended-retried')`,
		`UPDATE curtailment_target SET curtail_retry_count = 1 WHERE device_identifier = 'upgrade-curtail-retried'`,
	} {
		_, err := db.ExecContext(ctx, statement)
		require.NoError(t, err)
	}
	_, err := db.ExecContext(ctx, `UPDATE curtailment_event SET state = 'completed', ended_at = now() WHERE id = $1`, ended)
	require.NoError(t, err)

	for _, name := range []string{
		"current/001061_internal_curtailment_wave4_runtime.down.sql",
		"current/001060_shared_curtailment_wave4_runtime.down.sql",
		"current/001060_shared_curtailment_wave4_runtime.up.sql",
		"current/001061_internal_curtailment_wave4_runtime.up.sql",
	} {
		migration, err := migrations.Current.ReadFile(name)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, string(migration))
		require.NoError(t, err, name)
	}

	possiblySent := func(device string) bool {
		t.Helper()
		var sent bool
		require.NoError(t, db.QueryRowContext(ctx, `SELECT curtail_possibly_sent FROM curtailment_target WHERE device_identifier = $1`, device).Scan(&sent))
		return sent
	}
	assert.True(t, possiblySent("upgrade-retried"), "a live target with retry history may have received a Curtail")
	assert.True(t, possiblySent("upgrade-curtail-retried"))
	assert.False(t, possiblySent("upgrade-fresh"), "a live target without retries was never sent")
	assert.False(t, possiblySent("upgrade-ended-retried"), "ended events are not restored again")
}

func TestSQLCurtailmentStore_ReconcileObservationsGuardStateAndSurviveStop(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Postgres")
	}
	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx := t.Context()
	store := sqlstores.NewSQLCurtailmentStore(fixture.DB)
	first := fixture.CreateDevice(user.OrganizationID, "proto").ID
	second := fixture.CreateDevice(user.OrganizationID, "proto").ID
	eventUUID := uuid.New()
	params := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, eventUUID, models.EventStateActive, "observations")
	params.ScopeType = models.ScopeTypeWholeOrg
	params.ScopeJSON = []byte(`{}`)
	inserted, err := store.InsertEventWithTargets(ctx, params, []models.InsertTargetParams{
		curtailmentStoreTestTarget(first, models.TargetStateConfirmed, models.DesiredStateCurtailed),
		curtailmentStoreTestTarget(second, models.TargetStateDispatched, models.DesiredStateCurtailed),
	})
	require.NoError(t, err)
	event, err := store.GetEventByUUID(ctx, user.OrganizationID, eventUUID)
	require.NoError(t, err)
	now := time.Now().UTC()
	observations := []interfaces.CurtailmentTargetObservation{
		{DeviceIdentifier: first, State: models.TargetStateDrifted, ObservedAt: now},
		{DeviceIdentifier: second, State: models.TargetStateConfirmed, ObservedAt: now},
	}
	oldBatch := "superseded-batch"
	observations[0].ExpectedBatchUUID = &oldBatch
	applied, err := store.ObserveTargets(ctx, event, observations)
	require.NoError(t, err)
	assert.Empty(t, applied, "a stale observation cannot clobber a replacement dispatch batch")
	observations[0].ExpectedBatchUUID = nil
	applied, err = store.ObserveTargets(ctx, event, observations)
	require.NoError(t, err)
	assert.Equal(t, []string{first}, applied, "only a still-confirmed target can accept drift observations")
	require.NoError(t, store.RejectDispatch(ctx, user.OrganizationID, inserted.ID, "permission revoked"))
	restarted := sqlstores.NewSQLCurtailmentStore(fixture.DB)
	rejected, err := restarted.GetDispatchRejection(ctx, user.OrganizationID, inserted.ID)
	require.NoError(t, err)
	require.NotNil(t, rejected)
	assert.Equal(t, "permission revoked", *rejected)
	for _, dispatchFence := range []func() error{
		func() error {
			return store.WithCurtailmentDispatchFence(ctx, event, interfaces.ListCandidatesParams{}, []string{first}, func(interfaces.CurtailmentTopologyDispatchFenceSnapshot) error {
				t.Error("durably rejected event dispatched")
				return nil
			})
		},
		func() error {
			return store.WithCurtailmentTopologyDispatchFence(ctx, event, interfaces.ListCandidatesParams{BuildingIDs: []int64{999}}, []string{first}, func(interfaces.CurtailmentTopologyDispatchFenceSnapshot) error {
				t.Error("durably rejected topology event dispatched")
				return nil
			})
		},
	} {
		require.Error(t, dispatchFence(), "the locked event must recheck a rejection that raced the initial latch read")
	}
	_, err = store.BeginRestoreTransition(ctx, user.OrganizationID, eventUUID, interfaces.BeginRestoreTransitionParams{})
	require.NoError(t, err)
	applied, err = store.ObserveTargets(ctx, event, observations)
	require.NoError(t, err)
	assert.Empty(t, applied, "a stale active tick cannot write after Stop")
	targets, err := store.ListTargetsByEvent(ctx, user.OrganizationID, eventUUID)
	require.NoError(t, err)
	for _, target := range targets {
		assert.Equal(t, models.DesiredStateActive, target.DesiredState)
		assert.Equal(t, models.TargetStatePending, target.State)
	}
}

func TestSQLCurtailmentStore_GivenUpCurtailStillReceivesCompensatingRestore(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Postgres")
	}
	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx := t.Context()
	store := sqlstores.NewSQLCurtailmentStore(fixture.DB)
	device := fixture.CreateDevice(user.OrganizationID, "proto").ID
	eventUUID := uuid.New()
	params := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, eventUUID, models.EventStatePending, "give-up")
	params.ScopeType = models.ScopeTypeWholeOrg
	params.ScopeJSON = []byte(`{}`)
	inserted, err := store.InsertEventWithTargets(ctx, params, []models.InsertTargetParams{curtailmentStoreTestTarget(device, models.TargetStatePending, models.DesiredStateCurtailed)})
	require.NoError(t, err)
	now := time.Now().UTC()
	batch := "curtail-attempt"
	require.NoError(t, store.UpdateTargetState(ctx, inserted.ID, device, interfaces.UpdateCurtailmentTargetStateParams{State: models.TargetStateDispatched, LastDispatchedAt: &now, LastBatchUUID: &batch}))
	failure := "confirmation budget exhausted"
	require.NoError(t, store.UpdateTargetState(ctx, inserted.ID, device, interfaces.UpdateCurtailmentTargetStateParams{State: models.TargetStateRestoreFailed, LastError: &failure}))
	_, err = store.BeginRestoreTransition(ctx, user.OrganizationID, eventUUID, interfaces.BeginRestoreTransitionParams{})
	require.NoError(t, err)
	targets, err := store.ListTargetsByEvent(ctx, user.OrganizationID, eventUUID)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.Equal(t, models.TargetStatePending, targets[0].State)
	assert.Equal(t, models.DesiredStateActive, targets[0].DesiredState)
	assert.Equal(t, models.TargetStateRestoreFailed, targets[0].CurtailPhase.State, "the failed curtail remains in phase history")
}

func TestSQLCurtailmentStore_LatchedDispatchRejectionRefusesRecurtail(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Postgres")
	}
	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx := t.Context()
	store := sqlstores.NewSQLCurtailmentStore(fixture.DB)
	device := fixture.CreateDevice(user.OrganizationID, "proto").ID
	eventUUID := uuid.New()
	params := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, eventUUID, models.EventStatePending, "latched-recurtail")
	params.ScopeType = models.ScopeTypeWholeOrg
	params.ScopeJSON = []byte(`{}`)
	inserted, err := store.InsertEventWithTargets(ctx, params, []models.InsertTargetParams{curtailmentStoreTestTarget(device, models.TargetStateConfirmed, models.DesiredStateCurtailed)})
	require.NoError(t, err)
	require.NoError(t, store.RejectDispatch(ctx, user.OrganizationID, inserted.ID, "permission revoked"))
	_, err = store.BeginRestoreTransition(ctx, user.OrganizationID, eventUUID, interfaces.BeginRestoreTransitionParams{})
	require.NoError(t, err)

	_, err = store.BeginRecurtailTransition(ctx, user.OrganizationID, eventUUID, interfaces.BeginRecurtailTransitionParams{})
	require.Error(t, err)
	assert.True(t, fleeterror.IsFailedPreconditionError(err), "%v", err)
	event, err := store.GetEventByUUID(ctx, user.OrganizationID, eventUUID)
	require.NoError(t, err)
	assert.Equal(t, models.EventStateRestoring, event.State, "a latched event finishes restoring instead of re-entering dispatch")
}

// Retry history alone does not prove a Curtail reached the miner: admission
// skips and unenqueued devices consume retries without sending anything.
func TestSQLCurtailmentStore_RestoreOwesUncurtailOnlyForPossibleSends(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Postgres")
	}
	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx := t.Context()
	store := sqlstores.NewSQLCurtailmentStore(fixture.DB)
	unsentPending := fixture.CreateDevice(user.OrganizationID, "proto").ID
	sentPending := fixture.CreateDevice(user.OrganizationID, "proto").ID
	unsentFailed := fixture.CreateDevice(user.OrganizationID, "proto").ID
	sentFailed := fixture.CreateDevice(user.OrganizationID, "proto").ID
	fallback := fixture.CreateDevice(user.OrganizationID, "proto").ID
	eventUUID := uuid.New()
	params := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, eventUUID, models.EventStatePending, "possible-sends")
	params.ScopeType = models.ScopeTypeWholeOrg
	params.ScopeJSON = []byte(`{}`)
	inserted, err := store.InsertEventWithTargets(ctx, params, []models.InsertTargetParams{
		curtailmentStoreTestTarget(unsentPending, models.TargetStatePending, models.DesiredStateCurtailed),
		curtailmentStoreTestTarget(sentPending, models.TargetStatePending, models.DesiredStateCurtailed),
		curtailmentStoreTestTarget(unsentFailed, models.TargetStatePending, models.DesiredStateCurtailed),
		curtailmentStoreTestTarget(sentFailed, models.TargetStatePending, models.DesiredStateCurtailed),
		curtailmentStoreTestTarget(fallback, models.TargetStatePending, models.DesiredStateCurtailed),
	})
	require.NoError(t, err)
	skip := "device lacks curtail capability"
	enqueueErr := "command queue unavailable"
	retries := int32(2)
	exhausted := int32(3)
	for _, update := range []struct {
		device       string
		state        models.TargetState
		reason       string
		retry        int32
		possiblySent bool
	}{
		{unsentPending, models.TargetStatePending, skip, retries, false},
		{sentPending, models.TargetStatePending, enqueueErr, retries, true},
		{unsentFailed, models.TargetStateRestoreFailed, skip, exhausted, false},
		{sentFailed, models.TargetStateRestoreFailed, enqueueErr, exhausted, true},
	} {
		require.NoError(t, store.UpdateTargetState(ctx, inserted.ID, update.device, interfaces.UpdateCurtailmentTargetStateParams{
			State: update.state, LastError: &update.reason, RetryCount: &update.retry, CurtailPossiblySent: update.possiblySent,
		}))
	}
	// A later known-unsent failure never clears earlier send evidence, and the
	// retry fallback has lost its classification, so it records a possible send.
	require.NoError(t, store.UpdateTargetState(ctx, inserted.ID, sentPending, interfaces.UpdateCurtailmentTargetStateParams{State: models.TargetStatePending, LastError: &skip, RetryCount: &exhausted}))
	require.NoError(t, store.BumpTargetRetry(ctx, inserted.ID, fallback))

	_, err = store.BeginRestoreTransition(ctx, user.OrganizationID, eventUUID, interfaces.BeginRestoreTransitionParams{})
	require.NoError(t, err)
	targets, err := store.ListTargetsByEvent(ctx, user.OrganizationID, eventUUID)
	require.NoError(t, err)
	byDevice := map[string]*models.Target{}
	for _, target := range targets {
		byDevice[target.DeviceIdentifier] = target
	}
	assert.Equal(t, models.TargetStateReleased, byDevice[unsentPending].State, "retries from admission skips release without Uncurtail")
	assert.Equal(t, models.DesiredStateCurtailed, byDevice[unsentPending].DesiredState)
	assert.Equal(t, models.TargetStateRestoreFailed, byDevice[unsentFailed].State, "a known-unsent give-up stays a terminal curtail failure")
	assert.Equal(t, models.DesiredStateCurtailed, byDevice[unsentFailed].DesiredState)
	for _, device := range []string{sentPending, sentFailed, fallback} {
		assert.Equal(t, models.TargetStatePending, byDevice[device].State, "%s: a possible send owes a compensating restore", device)
		assert.Equal(t, models.DesiredStateActive, byDevice[device].DesiredState, device)
		assert.True(t, byDevice[device].CurtailPossiblySent, device)
	}
}

func TestSQLCurtailmentStore_PendingDeadlineCanLeaveInFlightTargetsForActivePhase(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Postgres")
	}
	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx := t.Context()
	store := sqlstores.NewSQLCurtailmentStore(fixture.DB)
	confirmed := fixture.CreateDevice(user.OrganizationID, "proto").ID
	stalled := fixture.CreateDevice(user.OrganizationID, "proto").ID
	inFlight := fixture.CreateDevice(user.OrganizationID, "proto").ID
	eventUUID := uuid.New()
	params := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, eventUUID, models.EventStatePending, "deadline-keeps-curtailed")
	params.ScopeType = models.ScopeTypeWholeOrg
	params.ScopeJSON = []byte(`{}`)
	inserted, err := store.InsertEventWithTargets(ctx, params, []models.InsertTargetParams{
		curtailmentStoreTestTarget(confirmed, models.TargetStateConfirmed, models.DesiredStateCurtailed),
		curtailmentStoreTestTarget(stalled, models.TargetStateUnavailable, models.DesiredStateCurtailed),
		curtailmentStoreTestTarget(inFlight, models.TargetStatePending, models.DesiredStateCurtailed),
	})
	require.NoError(t, err)
	now := time.Now().UTC()
	batch := "in-flight"
	require.NoError(t, store.UpdateTargetState(ctx, inserted.ID, inFlight, interfaces.UpdateCurtailmentTargetStateParams{State: models.TargetStateDispatched, LastDispatchedAt: &now, LastBatchUUID: &batch}))
	event, err := store.GetEventByUUID(ctx, user.OrganizationID, eventUUID)
	require.NoError(t, err)

	require.NoError(t, store.FailPendingCurtailTargets(ctx, event, "pending readiness deadline", false))
	targets, err := store.ListTargetsByEvent(ctx, user.OrganizationID, eventUUID)
	require.NoError(t, err)
	byDevice := map[string]*models.Target{}
	for _, target := range targets {
		byDevice[target.DeviceIdentifier] = target
	}
	assert.Equal(t, models.TargetStateConfirmed, byDevice[confirmed].State)
	assert.Equal(t, models.TargetStateRestoreFailed, byDevice[stalled].State)
	assert.Equal(t, models.TargetStateDispatched, byDevice[inFlight].State)
	assert.Equal(t, models.TargetStateDispatched, byDevice[inFlight].CurtailPhase.State, "the in-flight curtail phase can still confirm")
}

// A miner whose curtail gave up is no longer owned by its event, so another
// event may claim it. Restoring the first event must leave that miner to its
// new owner and still restore the rest.
func TestSQLCurtailmentStore_CompensatingRestoreSkipsMinerClaimedByAnotherEvent(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Postgres")
	}
	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx := t.Context()
	store := sqlstores.NewSQLCurtailmentStore(fixture.DB)
	contested := fixture.CreateDevice(user.OrganizationID, "proto").ID
	uncontested := fixture.CreateDevice(user.OrganizationID, "proto").ID
	firstUUID := uuid.New()
	params := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, firstUUID, models.EventStatePending, "first-owner")
	params.ScopeType = models.ScopeTypeWholeOrg
	params.ScopeJSON = []byte(`{}`)
	first, err := store.InsertEventWithTargets(ctx, params, []models.InsertTargetParams{
		curtailmentStoreTestTarget(contested, models.TargetStatePending, models.DesiredStateCurtailed),
		curtailmentStoreTestTarget(uncontested, models.TargetStatePending, models.DesiredStateCurtailed),
	})
	require.NoError(t, err)
	now := time.Now().UTC()
	batch := "curtail-attempt"
	failure := "confirmation budget exhausted"
	for _, device := range []string{contested, uncontested} {
		require.NoError(t, store.UpdateTargetState(ctx, first.ID, device, interfaces.UpdateCurtailmentTargetStateParams{State: models.TargetStateDispatched, LastDispatchedAt: &now, LastBatchUUID: &batch}))
	}
	require.NoError(t, store.UpdateTargetState(ctx, first.ID, contested, interfaces.UpdateCurtailmentTargetStateParams{State: models.TargetStateRestoreFailed, LastError: &failure}))

	secondUUID := uuid.New()
	secondParams := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, secondUUID, models.EventStatePending, "second-owner")
	secondParams.ScopeType = models.ScopeTypeWholeOrg
	secondParams.ScopeJSON = []byte(`{}`)
	_, err = store.InsertEventWithTargets(ctx, secondParams, []models.InsertTargetParams{curtailmentStoreTestTarget(contested, models.TargetStatePending, models.DesiredStateCurtailed)})
	require.NoError(t, err)

	_, err = store.BeginRestoreTransition(ctx, user.OrganizationID, firstUUID, interfaces.BeginRestoreTransitionParams{})
	require.NoError(t, err, "a claimed miner must not block restoring the rest of the event")
	targets, err := store.ListTargetsByEvent(ctx, user.OrganizationID, firstUUID)
	require.NoError(t, err)
	byDevice := map[string]*models.Target{}
	for _, target := range targets {
		byDevice[target.DeviceIdentifier] = target
	}
	assert.Equal(t, models.TargetStateRestoreFailed, byDevice[contested].State, "the new owner keeps the claimed miner")
	assert.Equal(t, models.DesiredStateCurtailed, byDevice[contested].DesiredState)
	assert.Equal(t, models.TargetStatePending, byDevice[uncontested].State)
	assert.Equal(t, models.DesiredStateActive, byDevice[uncontested].DesiredState)
	secondTargets, err := store.ListTargetsByEvent(ctx, user.OrganizationID, secondUUID)
	require.NoError(t, err)
	require.Len(t, secondTargets, 1)
	assert.Equal(t, models.DesiredStateCurtailed, secondTargets[0].DesiredState)
}

func TestSQLCurtailmentStore_PendingDeadlinePreservesAmbiguousIntentsAndBlocksStaleConfirmation(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Postgres")
	}
	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx := t.Context()
	store := sqlstores.NewSQLCurtailmentStore(fixture.DB)
	first := fixture.CreateDevice(user.OrganizationID, "proto").ID
	second := fixture.CreateDevice(user.OrganizationID, "proto").ID
	eventUUID := uuid.New()
	params := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, eventUUID, models.EventStatePending, "deadline-intents")
	params.ScopeType = models.ScopeTypeWholeOrg
	params.ScopeJSON = []byte(`{}`)
	inserted, err := store.InsertEventWithTargets(ctx, params, []models.InsertTargetParams{
		curtailmentStoreTestTarget(first, models.TargetStatePending, models.DesiredStateCurtailed),
		curtailmentStoreTestTarget(second, models.TargetStateDispatching, models.DesiredStateCurtailed),
	})
	require.NoError(t, err)
	now := time.Now().UTC()
	batch := "before-deadline"
	require.NoError(t, store.UpdateTargetState(ctx, inserted.ID, first, interfaces.UpdateCurtailmentTargetStateParams{State: models.TargetStateDispatched, LastDispatchedAt: &now, LastBatchUUID: &batch}))
	eligible, err := store.ListEligibleConfirmationTargets(ctx, interfaces.ConfirmationPageCursor{})
	require.NoError(t, err)
	var deviceDatabaseID int64
	for _, row := range eligible {
		if row.EventID == inserted.ID && row.DeviceIdentifier == first {
			deviceDatabaseID = row.DeviceDatabaseID
		}
	}
	require.NotZero(t, deviceDatabaseID)
	event, err := store.GetEventByUUID(ctx, user.OrganizationID, eventUUID)
	require.NoError(t, err)
	require.NoError(t, store.FailPendingCurtailTargets(ctx, event, "pending readiness deadline", true))
	result, err := store.BulkConfirmTargets(ctx, inserted.ID, models.EventStatePending, []interfaces.ConfirmationUpdate{{DeviceIdentifier: first, DeviceDatabaseID: deviceDatabaseID, Phase: models.TargetPhaseCurtail, BatchUUID: batch, ObservedAt: now, ConfirmedAt: now}})
	require.NoError(t, err)
	assert.Zero(t, result.AppliedCount, "a pulse sampled before the deadline cannot resurrect its failed curtail phase")
	_, err = store.BeginRestoreTransition(ctx, user.OrganizationID, eventUUID, interfaces.BeginRestoreTransitionParams{})
	require.NoError(t, err)
	targets, err := store.ListTargetsByEvent(ctx, user.OrganizationID, eventUUID)
	require.NoError(t, err)
	require.Len(t, targets, 2)
	for _, target := range targets {
		assert.Equal(t, models.TargetStatePending, target.State)
		assert.Equal(t, models.DesiredStateActive, target.DesiredState)
		assert.Equal(t, models.TargetStateRestoreFailed, target.CurtailPhase.State)
	}
}

// Only the command that a target waits for counts. An older failure must not end a
// newer attempt.
func TestSQLCurtailmentStore_ListFailedCurtailmentCommandsReadsTheCurrentCommand(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database integration test in short mode")
	}

	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx, q, store := t.Context(), sqlc.New(fixture.DB), sqlstores.NewSQLCurtailmentStore(fixture.DB)
	targets := make([]models.InsertTargetParams, 0, 4)
	devices := map[string]testutil.DeviceIdentification{}
	for _, name := range []string{"failed", "succeeded", "sent again", "confirmed"} {
		devices[name] = fixture.CreateDevice(user.OrganizationID, "proto")
		targets = append(targets, curtailmentStoreTestTarget(devices[name].ID, models.TargetStateDispatched, models.DesiredStateCurtailed))
	}
	event, err := store.InsertEventWithTargets(ctx, curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, uuid.New(), models.EventStateActive, "results"), targets)
	require.NoError(t, err)
	command := func(status sqlc.DeviceCommandStatusEnum, names ...string) {
		batch := uuid.NewString()
		_, err := q.CreateCommandBatchLog(ctx, sqlc.CreateCommandBatchLogParams{Uuid: batch, Type: "Curtail", CreatedBy: user.DatabaseID, CreatedAt: time.Now(), Status: sqlc.BatchStatusEnumPENDING, DevicesCount: 1, OrganizationID: sql.NullInt64{Int64: user.OrganizationID, Valid: true}})
		require.NoError(t, err)
		for _, name := range names {
			_, err = fixture.DB.ExecContext(ctx, `UPDATE curtailment_target SET last_batch_uuid = $1 WHERE curtailment_event_id = $2 AND device_identifier = $3`, batch, event.ID, devices[name].ID)
			require.NoError(t, err)
			if status != "" {
				require.NoError(t, q.UpsertCommandOnDeviceLog(ctx, sqlc.UpsertCommandOnDeviceLogParams{Uuid: batch, DeviceID: devices[name].DatabaseID, Status: status, UpdatedAt: time.Now(), ErrorInfo: sql.NullString{String: "unimplemented: " + name, Valid: status == sqlc.DeviceCommandStatusEnumFAILED}}))
			}
		}
	}
	command(sqlc.DeviceCommandStatusEnumFAILED, "failed", "sent again", "confirmed")
	command(sqlc.DeviceCommandStatusEnumSUCCESS, "succeeded")
	command("", "sent again")
	_, err = fixture.DB.ExecContext(ctx, `UPDATE curtailment_target SET state = 'confirmed' WHERE device_identifier = $1`, devices["confirmed"].ID)
	require.NoError(t, err)

	failures, err := store.ListFailedCurtailmentCommands(ctx, event.ID)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{devices["failed"].ID: "unimplemented: failed"}, failures)
}

// A wrong answer leaves a container off after the event, about 1 MW. Only stored
// refusals of each command of this event can cancel its restore.
func TestSQLCurtailmentStore_OnlyRefusedStopsCancelTheRestoreOfAContainer(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database integration test in short mode")
	}

	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	ctx, q, store := t.Context(), sqlc.New(fixture.DB), sqlstores.NewSQLCurtailmentStore(fixture.DB)
	groups := sqlstores.NewSQLCollectionStore(fixture.DB)
	refused := sdk.WriteRefused(fleeterror.NewFailedPreconditionError("the container is already stopped"), sdk.WriteStageConfigurationRead, sdk.WriteReasonStaleBinding)
	unanswered := errors.New("no stored answer")
	cases := map[string]struct {
		answers                []error // nil is an accepted stop
		runsAgain              bool    // the queue sends the last command again
		state                  models.TargetState
		possiblySent, restored bool
		other                  models.EventState // of an event that gave up on a stop
		cleared                bool
	}{
		"refused":                         {answers: []error{refused}, cleared: true},
		"refused each time":               {answers: []error{refused, refused}, cleared: true},
		"failed after a refusal":          {answers: []error{refused}, state: models.TargetStateRestoreFailed, cleared: true},
		"stopped":                         {answers: []error{nil}},
		"stopped, then refused":           {answers: []error{nil, refused}},
		"lost reply, then refused":        {answers: []error{fleeterror.NewUnavailableErrorf("connection lost"), refused}},
		"no answer yet":                   {answers: []error{refused, unanswered}},
		"refused, but it runs again":      {answers: []error{refused}, runsAgain: true},
		"no command":                      {},
		"a new command can be on its way": {answers: []error{refused}, state: models.TargetStateDispatching},
		"possibly sent":                   {answers: []error{refused}, possiblySent: true},
		"restored before":                 {answers: []error{refused}, restored: true},
		"miner":                           {answers: []error{refused}},
		"another event will restore it":   {answers: []error{refused}, other: models.EventStateActive, cleared: true},
		"another event left it to us":     {answers: []error{refused}, other: models.EventStateRestoring},
		"an old event did not restore it": {answers: []error{refused}, other: models.EventStateCompletedWithFailures, cleared: true},
	}
	run := func(t *testing.T, name string, departs bool) {
		tc := cases[name]
		t.Run(fmt.Sprintf("%s, departs %t", name, departs), func(t *testing.T) {
			device := fixture.CreateDevice(user.OrganizationID, "proto")
			if name != "miner" {
				_, err := fixture.DB.ExecContext(ctx, `UPDATE discovered_device SET device_class = 2 WHERE id = (SELECT discovered_device_id FROM device WHERE id = $1)`, device.DatabaseID)
				require.NoError(t, err)
			}
			params := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, uuid.New(), models.EventStateActive, "refused")
			var groupID int64
			if departs {
				group, err := groups.CreateCollection(ctx, user.OrganizationID, collectionpb.CollectionType_COLLECTION_TYPE_GROUP, name, "")
				require.NoError(t, err)
				groupID = group.Id
				params = curtailmentStoreClosedLoopFullFleetEvent(user.OrganizationID, user.DatabaseID, uuid.New(), models.ScopeTypeMixed, 0, "refused")
				params.ScopeJSON = fmt.Appendf(nil, `{"scope_schema_version":1,"group_ids":[%d]}`, groupID)
				_, err = groups.AddDevicesToCollection(ctx, user.OrganizationID, groupID, []string{device.ID})
				require.NoError(t, err)
			}
			other := curtailmentStoreTestEvent(user.OrganizationID, user.DatabaseID, uuid.New(), models.EventStateActive, "other")
			if tc.other != "" {
				gaveUp, err := store.InsertEventWithTargets(ctx, other, []models.InsertTargetParams{curtailmentStoreTestTarget(device.ID, models.TargetStateRestoreFailed, models.DesiredStateCurtailed)})
				require.NoError(t, err)
				_, err = fixture.DB.ExecContext(ctx, `UPDATE curtailment_target SET curtail_dispatched_at=now() WHERE curtailment_event_id=$1`, gaveUp.ID)
				require.NoError(t, err)
				if tc.other == models.EventStateCompletedWithFailures {
					_, err = fixture.DB.ExecContext(ctx, `UPDATE curtailment_event SET state=$2,ended_at=now()-interval '1 day' WHERE id=$1`, gaveUp.ID, tc.other)
					require.NoError(t, err)
				}
			}
			event, err := store.InsertEventWithTargets(ctx, params,
				[]models.InsertTargetParams{curtailmentStoreTestTarget(device.ID, models.TargetStateConfirmed, models.DesiredStateCurtailed)})
			require.NoError(t, err)
			if tc.other == models.EventStateRestoring {
				// It ends first, and skips the container because this event controls it.
				_, err = store.BeginRestoreTransition(ctx, user.OrganizationID, other.EventUUID, interfaces.BeginRestoreTransitionParams{})
				require.NoError(t, err)
			}
			for _, answer := range tc.answers {
				batch := uuid.NewString()
				require.NoError(t, q.CreateQueueMessage(ctx, sqlc.CreateQueueMessageParams{CommandBatchLogUuid: batch, CommandType: "Curtail", DeviceID: device.DatabaseID, Status: sqlc.QueueStatusEnumPROCESSING}))
				if errors.Is(answer, unanswered) {
					continue
				}
				message := queue.Message{BatchLogUUID: batch, DeviceID: device.DatabaseID, OrgID: user.OrganizationID, CommandType: commandtype.Curtail}
				require.NoError(t, fixture.DB.QueryRowContext(ctx, `SELECT id FROM queue_message WHERE command_batch_log_uuid = $1`, batch).Scan(&message.ID))
				attempt, err := devicewrite.NewService(fixture.DB).BeginQueuedHost(ctx, message)
				require.NoError(t, err)
				_ = devicewrite.Dispatch(attempt.Context(ctx), func(context.Context) error { return answer })
				require.NoError(t, attempt.Finish(ctx, answer))
				status := sqlc.QueueStatusEnumFAILED
				if answer == nil {
					status = sqlc.QueueStatusEnumSUCCESS
				} else if tc.runsAgain {
					status = sqlc.QueueStatusEnumPENDING
				}
				_, err = q.UpdateMessageStatus(ctx, sqlc.UpdateMessageStatusParams{ID: message.ID, Status: status})
				require.NoError(t, err)
			}
			_, err = fixture.DB.ExecContext(ctx, `
				UPDATE curtailment_target
				SET curtail_dispatched_at=now(),last_dispatched_at=now(),state=$2,curtail_possibly_sent=$3,
				    restore_started_at=CASE WHEN $4::boolean THEN now() END
				WHERE curtailment_event_id=$1`, event.ID, cmp.Or(tc.state, models.TargetStateConfirmed), tc.possiblySent, tc.restored)
			require.NoError(t, err)

			persisted, err := store.GetEventByUUID(ctx, user.OrganizationID, event.EventUUID)
			require.NoError(t, err)
			if departs {
				_, err = groups.RemoveAllDevicesFromCollection(ctx, user.OrganizationID, groupID)
				require.NoError(t, err)
				_, err = store.BeginCurtailmentTopologyTargetRestore(ctx, persisted, []string{device.ID})
			} else {
				_, err = store.BeginRestoreTransition(ctx, user.OrganizationID, event.EventUUID, interfaces.BeginRestoreTransitionParams{})
			}
			require.NoError(t, err)
			targets, err := store.ListTargetsByEvent(ctx, user.OrganizationID, event.EventUUID)
			require.NoError(t, err)
			require.Len(t, targets, 1)
			assert.Equal(t, !tc.cleared, targets[0].DesiredState == models.DesiredStateActive, "a restore is due: %+v", targets[0])
		})
	}
	for name := range cases {
		run(t, name, false)
		run(t, name, true)
	}
}
