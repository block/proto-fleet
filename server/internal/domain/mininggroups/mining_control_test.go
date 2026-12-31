package mininggroups

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/curtailment/models"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestSelectedMiningGroupsIncludesWholeGroups(t *testing.T) {
	observed := sdk.MiningGroupResult{Supported: true, Enabled: true, Groups: []sdk.MiningGroup{
		{ID: "a", Revision: 2, MACs: []string{"one", "sibling"}},
		{ID: "b", Revision: 3, MACs: []string{"two"}},
	}}
	groups, err := selectedMiningGroups(observed, []string{"one", "two"})
	require.NoError(t, err)
	require.Len(t, groups, 2)
	require.Equal(t, []string{"one", "sibling"}, groups[0].MACs)
	_, err = selectedMiningGroups(observed, []string{"missing"})
	require.Error(t, err)
	observed.Groups[1].MACs = append(observed.Groups[1].MACs, "one")
	_, err = selectedMiningGroups(observed, []string{"one"})
	require.Error(t, err)
}

func newMiningControlFixture(t *testing.T) (context.Context, retryFixture, *simulatedGroups, []int64) {
	t.Helper()
	ctx, f := newIdleRetryFixture(t)
	_, ids := preparePermissionPoolAssignment(t, ctx, f)
	_, err := f.conn.ExecContext(ctx, `UPDATE hashboard_installation i SET site_id=d.site_id FROM device d WHERE i.device_id=d.id AND d.id=$1`, f.target.DeviceID)
	require.NoError(t, err)
	publishSharedBoardInventory(t, ctx, f)
	_, err = f.conn.ExecContext(ctx, `UPDATE pool_lifecycle_transition SET state='completed' WHERE device_id=$1`, f.target.DeviceID)
	require.NoError(t, err)
	firmware := &simulatedGroups{snapshot: sdk.MiningGroupResult{Supported: true, Enabled: true, Revision: 1, MaxGroups: 4, Groups: []sdk.MiningGroup{{ID: "default", Revision: 1}, {ID: "g", Revision: 2, MACs: []string{"02:00:00:00:00:01"}}}}, receipts: map[string]sdk.MiningGroupResult{}}
	f.service.miners = firmware
	return ctx, f, firmware, ids
}
func TestMiningControlRequestsGroupIntent(t *testing.T) {
	ctx, f, firmware, ids := newMiningControlFixture(t)
	reviews, err := f.service.ReviewMining(ctx, nil, ids, true)
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	review := reviews[0]
	_, err = f.service.SetMining(ctx, review.Identifier, review.Capture.Group.ID, review.Token, uuid.NewString(), ids, true)
	require.NoError(t, err)
	f.reconcile(t, ctx)
	require.Equal(t, "complete", f.state(t).Status)
	require.True(t, firmware.snapshot.Groups[1].Mining)
}

// curtail starts an event that locks the fixture's container. An automation
// locks its whole scope, also before it claims a device as a target.
func (f retryFixture) curtail(t *testing.T, claimed bool) (end func(models.TargetState)) {
	t.Helper()
	loop, targets := models.LoopTypeClosed, []models.InsertTargetParams(nil)
	if claimed {
		loop = models.LoopTypeOpen
		targets = []models.InsertTargetParams{{DeviceIdentifier: f.target.DeviceIdentifier, TargetType: "miner", State: models.TargetStateConfirmed, DesiredState: models.DesiredStateCurtailed}}
	}
	info, err := f.service.queries.GetMiningGroupState(t.Context(), sqlc.GetMiningGroupStateParams{DeviceID: f.target.DeviceID, OrganizationID: f.target.OrganizationID})
	require.NoError(t, err)
	actor := "guard-test"
	event, err := sqlstores.NewSQLCurtailmentStore(f.conn).InsertEventWithTargets(t.Context(), models.InsertEventParams{
		EventUUID: uuid.New(), OrgID: f.target.OrganizationID, State: models.EventStateActive, Mode: models.ModeFullFleet, Strategy: models.StrategyLeastEfficientFirst,
		Level: models.LevelFull, Priority: models.PriorityNormal, LoopType: loop, ScopeType: models.ScopeTypeWholeOrg, ScopeJSON: []byte(`{}`), ModeParamsJSON: []byte(`{}`),
		DecisionSnapshotJSON: []byte(`{}`), RestoreBatchSize: 10, EffectiveBatchSize: 10, SourceActorType: models.SourceActorUser, SourceActorID: &actor, Reason: actor, CreatedByUserID: info.ActorID.Int64,
	}, targets)
	require.NoError(t, err)
	return func(state models.TargetState) {
		_, err := f.conn.ExecContext(t.Context(), `UPDATE curtailment_target SET state=$2 WHERE curtailment_event_id=$1`, event.ID, string(state))
		require.NoError(t, err)
		if !claimed {
			_, err = f.conn.ExecContext(t.Context(), `UPDATE curtailment_event SET state='completed',ended_at=now() WHERE id=$1`, event.ID)
			require.NoError(t, err)
		}
	}
}

// A started group would run boards during the event. An enabled mode would
// leave the restore nothing to resume, so the container would stay off.
func TestCurtailmentHoldsMiningGroupChangesUntilTheTargetSettles(t *testing.T) {
	for _, claimed := range []bool{true, false} {
		t.Run(fmt.Sprintf("group start, container claimed %t", claimed), func(t *testing.T) {
			ctx, f, firmware, ids := newMiningControlFixture(t)
			reviews, err := f.service.ReviewMining(ctx, nil, ids, true)
			require.NoError(t, err)
			_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), ids, true)
			require.NoError(t, err)
			end := f.curtail(t, claimed)
			firmware.calls = nil
			// The event suspends the container. If someone aborts the event, the
			// container menu needs this state to offer the resume action.
			firmware.snapshot.Suspended = true
			for range 2 {
				f.reconcile(t, ctx)
				require.Equal(t, "blocked", f.state(t).Status)
				require.Equal(t, curtailmentHoldMessage, f.state(t).Message)
			}
			var observed sdk.MiningGroupResult
			require.NoError(t, decode(f.state(t).Observed, &observed))
			require.True(t, observed.Suspended)
			require.False(t, slices.ContainsFunc(firmware.calls, func(r sdk.MiningGroupRequest) bool { return !r.ReadOnly() }))
			firmware.snapshot.Suspended = false
			end(models.TargetStateResolved)
			f.reconcile(t, ctx)
			require.Equal(t, "complete", f.state(t).Status)
			require.True(t, firmware.snapshot.Groups[1].Mining, "the accepted request must still apply")
		})
	}
	t.Run("enable mining groups", func(t *testing.T) {
		ctx, f := newIdleRetryFixture(t)
		_, err := f.service.Activate(ctx, f.target.DeviceIdentifier, uuid.NewString())
		require.NoError(t, err)
		end := f.curtail(t, true)
		f.miner.wait = true
		started := time.Now()
		f.reconcile(t, ctx)
		require.Equal(t, curtailmentHoldMessage, f.state(t).Message, "a failed read must not end the hold")
		require.Less(t, time.Since(started), reconciliationTimeout/2, "the stop command waits for the locks of this pass")
		f.miner.wait = false
		f.reconcile(t, ctx)
		require.Equal(t, curtailmentHoldMessage, f.state(t).Message)
		// A failed restore hands the container back to the operator.
		end(models.TargetStateRestoreFailed)
		f.reconcile(t, ctx)
		require.NotEqual(t, "blocked", f.state(t).Status)
	})
	// The event does not select a container that Fleet has stopped, so nothing
	// starts it. The operator must see that.
	for stopped, message := range map[bool]string{false: activationCurtailedMessage, true: activationCurtailedAfterStopMessage} {
		t.Run(fmt.Sprintf("enable mining groups in a long event, stop requested %t", stopped), func(t *testing.T) {
			ctx, f := newIdleRetryFixture(t)
			_, err := f.service.Activate(ctx, f.target.DeviceIdentifier, uuid.NewString())
			require.NoError(t, err)
			if stopped {
				f.reconcile(t, ctx)
				f.reconcile(t, ctx)
				require.True(t, f.state(t).ActivationStopRequested)
			}
			f.curtail(t, false)
			f.reconcile(t, ctx)
			expireActivationDeadline(t, f)
			f.reconcile(t, ctx)
			require.Equal(t, "failed", f.state(t).Status)
			require.Equal(t, message, f.state(t).Message)
		})
	}
}

func TestMiningControlDefaultRequiresContainerControls(t *testing.T) {
	ctx, f, firmware, ids := newMiningControlFixture(t)
	firmware.snapshot.Groups[0].MACs = firmware.snapshot.Groups[1].MACs
	firmware.snapshot.Groups = firmware.snapshot.Groups[:1]
	for _, mining := range []bool{false, true} {
		action := "Sleep"
		if mining {
			action = "Wake"
		}
		_, err := f.service.ReviewMining(ctx, nil, ids, mining)
		require.ErrorContains(t, err, "Choose "+action+" default mining group")
		_, err = f.service.SetMining(ctx, f.target.DeviceIdentifier, "default", strings.Repeat("a", 64), uuid.NewString(), ids, mining)
		require.ErrorContains(t, err, "Choose "+action+" default mining group")
		require.Equal(t, "idle", f.state(t).Status)
	}
	for _, call := range firmware.calls {
		require.True(t, call.ReadOnly(), "Default must be rejected before dispatch")
	}
}

func TestMiningControlChangedMembershipRequiresConfirmation(t *testing.T) {
	ctx, f, firmware, ids := newMiningControlFixture(t)
	reviews, err := f.service.ReviewMining(ctx, nil, ids, true)
	require.NoError(t, err)
	review := reviews[0]
	_, err = f.service.SetMining(ctx, review.Identifier, "g", review.Token, uuid.NewString(), ids, true)
	require.NoError(t, err)
	firmware.snapshot.Groups[1].MACs = append(firmware.snapshot.Groups[1].MACs, "02:00:00:00:00:99")
	firmware.snapshot.Groups[1].Revision++
	f.reconcile(t, ctx)
	require.Equal(t, "failed", f.state(t).Status)
	require.False(t, firmware.snapshot.Groups[1].Mining)
}
func TestMiningControlAlreadyRequestedDoesNotWrite(t *testing.T) {
	ctx, f, firmware, ids := newMiningControlFixture(t)
	firmware.snapshot.Groups[1].Mining = true
	reviews, err := f.service.ReviewMining(ctx, nil, ids, true)
	require.NoError(t, err)
	_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), ids, true)
	require.NoError(t, err)
	firmware.calls = nil
	f.reconcile(t, ctx)
	require.Equal(t, "complete", f.state(t).Status)
	for _, call := range firmware.calls {
		require.True(t, call.ReadOnly())
	}
}

func TestMiningControlReviewsUnselectedGroupMembers(t *testing.T) {
	ctx, f, firmware, ids := newMiningControlFixture(t)
	var sibling int64
	require.NoError(t, f.conn.QueryRowContext(ctx, `INSERT INTO hashboard(org_id,first_seen_at,last_seen_at) VALUES($1,now(),now()) RETURNING id`, f.target.OrganizationID).Scan(&sibling))
	_, err := f.conn.ExecContext(ctx, `INSERT INTO hashboard_installation(hashboard_id,module_id,position,installed_at,last_seen_at,site_id,metadata) SELECT $1,module_id,2,now(),now(),site_id,'{"macAddress":"02:00:00:00:00:02"}' FROM hashboard_installation WHERE hashboard_id=$2 AND removed_at IS NULL`, sibling, ids[0])
	require.NoError(t, err)
	_, err = f.conn.ExecContext(ctx, `UPDATE hashboard_slot SET hashboard_id=$1,occupancy='occupied',observed_at=now() WHERE module_id=(SELECT module_id FROM hashboard_installation WHERE hashboard_id=$2 AND removed_at IS NULL) AND position=2`, sibling, ids[0])
	require.NoError(t, err)
	firmware.snapshot.Groups[1].MACs = append(firmware.snapshot.Groups[1].MACs, "02:00:00:00:00:02")
	reviews, err := f.service.ReviewMining(ctx, nil, ids, true)
	require.NoError(t, err)
	require.Equal(t, []int64{ids[0], sibling}, miningBoardIDs(reviews[0].Capture.Boards))
	_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), ids, true)
	require.ErrorContains(t, err, "Review and confirm again")
	_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), []int64{ids[0], sibling}, true)
	require.NoError(t, err)
	f.reconcile(t, ctx)
	require.Equal(t, "complete", f.state(t).Status)
}
func TestMiningControlRequiresOnlyTheRequestedPermission(t *testing.T) {
	ctx, f, _, ids := newMiningControlFixture(t)
	setMiningGroupPermissions(t, ctx, f, []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermMinerStopMining})
	_, err := f.service.ReviewMining(ctx, nil, ids, true)
	require.Error(t, err)
	reviews, err := f.service.ReviewMining(ctx, nil, ids, false)
	require.NoError(t, err)
	_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), ids, false)
	require.NoError(t, err)
	setMiningGroupPermissions(t, ctx, f, []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead})
	f.reconcile(t, ctx)
	require.Equal(t, "failed", f.state(t).Status)
}

type lostMiningReply struct {
	*simulatedGroups
	lost        bool
	observation func(sdk.MiningGroupResult) (sdk.MiningGroupResult, error)
}

func (m *lostMiningReply) GetMinerForCommand(context.Context, int64) (interfaces.Miner, error) {
	return m, nil
}
func (m *lostMiningReply) MiningGroups(ctx context.Context, request sdk.MiningGroupRequest) (sdk.MiningGroupResult, error) {
	result, err := m.simulatedGroups.MiningGroups(ctx, request)
	if request.Action == "observe" && m.lost && m.observation != nil {
		return m.observation(result)
	}
	if (request.Action == "start" || request.Action == "stop") && !m.lost {
		m.lost = true
		return sdk.MiningGroupResult{}, errors.New("lost response")
	}
	return result, err
}
func TestMiningControlLostResponseResolvedByObservation(t *testing.T) {
	for _, mining := range []bool{false, true} {
		t.Run(map[bool]string{false: "stop", true: "start"}[mining], func(t *testing.T) {
			ctx, f, firmware, ids := newMiningControlFixture(t)
			firmware.snapshot.Groups[1].Mining = !mining
			_, err := f.conn.ExecContext(ctx, `UPDATE container_mining_group_state SET bindings='{"g":{"config_id":"pools","configured":true}}' WHERE device_id=$1`, f.target.DeviceID)
			require.NoError(t, err)
			f.service.miners = &lostMiningReply{simulatedGroups: firmware}
			reviews, err := f.service.ReviewMining(ctx, nil, ids, mining)
			require.NoError(t, err)
			requestID := uuid.NewString()
			_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, requestID, ids, mining)
			require.NoError(t, err)
			err = f.service.Reconcile(ctx, f.target.OrganizationID, f.target.DeviceID, f.target.DeviceIdentifier)
			require.Error(t, err)
			require.Equal(t, "blocked", f.state(t).Status)
			original := f.state(t).StepKey
			_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, requestID, ids, mining)
			require.NoError(t, err)
			f.reconcile(t, ctx)
			require.Equal(t, "complete", f.state(t).Status)
			require.Equal(t, "Requested state confirmed by observation.", f.state(t).Message)
			bindings := map[string]binding{}
			require.NoError(t, decode(f.state(t).Bindings, &bindings))
			require.Equal(t, !mining, bindings["g"].Paused)
			var keys []string
			for _, call := range firmware.calls {
				if !call.ReadOnly() {
					keys = append(keys, call.Key)
				}
			}
			require.Equal(t, []string{original.UUID.String()}, keys)
		})
	}
}

func TestMiningControlResolvesModuleBoards(t *testing.T) {
	ctx, f, _, ids := newMiningControlFixture(t)
	var module int64
	require.NoError(t, f.conn.QueryRowContext(ctx, `UPDATE container_module SET identity_confirmed=true WHERE id=(SELECT module_id FROM hashboard_installation WHERE hashboard_id=$1 AND removed_at IS NULL) RETURNING id`, ids[0]).Scan(&module))
	reviews, err := f.service.ReviewMining(ctx, []int64{module}, nil, false)
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	require.Equal(t, ids, miningBoardIDs(reviews[0].Capture.Boards))
}
func TestMiningControlRejectsEmptyGroupWithoutDispatch(t *testing.T) {
	ctx, f, _, ids := newMiningControlFixture(t)
	_, err := f.service.SetMining(ctx, f.target.DeviceIdentifier, "default", strings.Repeat("a", 64), uuid.NewString(), ids, true)
	require.ErrorContains(t, err, "membership changed")
	require.Equal(t, "idle", f.state(t).Status)
}
func TestMiningControlStopAndStartPersistPoolReconciliationPolicy(t *testing.T) {
	ctx, f, firmware, ids := newMiningControlFixture(t)
	_, err := f.conn.ExecContext(ctx, `UPDATE container_mining_group_state SET bindings='{"g":{"config_id":"pools","configured":true}}' WHERE device_id=$1`, f.target.DeviceID)
	require.NoError(t, err)
	firmware.snapshot.Groups[1].Mining = true
	for _, mining := range []bool{false, true} {
		reviews, err := f.service.ReviewMining(ctx, nil, ids, mining)
		require.NoError(t, err)
		_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), ids, mining)
		require.NoError(t, err)
		f.reconcile(t, ctx)
		require.Equal(t, "complete", f.state(t).Status)
		bindings := map[string]binding{}
		require.NoError(t, decode(f.state(t).Bindings, &bindings))
		require.Equal(t, !mining, bindings["g"].Paused)
	}
}

func TestMiningControlSentRecovery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*testing.T, context.Context, retryFixture, *lostMiningReply, []int64)
		status  string
		message string
	}{
		{name: "permission revoked", change: func(t *testing.T, ctx context.Context, f retryFixture, _ *lostMiningReply, _ []int64) {
			setMiningGroupPermissions(t, ctx, f, []string{authz.PermSiteRead})
		}, status: "complete", message: "Requested state confirmed by observation."},
		{name: "installation removed", change: func(t *testing.T, ctx context.Context, f retryFixture, _ *lostMiningReply, ids []int64) {
			_, err := f.conn.ExecContext(ctx, `UPDATE hashboard_installation SET removed_at=now() WHERE hashboard_id=$1 AND removed_at IS NULL`, ids[0])
			require.NoError(t, err)
		}, status: "complete"},
		{name: "superseded", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.snapshot.Groups[1].Revision++
			m.snapshot.Groups[1].Mining = false
		}, status: "failed", message: "Superseded by a later change."},
		{name: "unchanged revision", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.snapshot.Groups[1].Revision = 2
		}, status: "blocked"},
		{name: "older revision", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.snapshot.Groups[1].Revision = 1
		}, status: "blocked"},
		{name: "missing group", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.snapshot.Groups = m.snapshot.Groups[:1]
		}, status: "blocked"},
		{name: "unavailable", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.observation = func(r sdk.MiningGroupResult) (sdk.MiningGroupResult, error) { return r, errors.New("offline") }
		}, status: "blocked"},
		{name: "stale", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.observation = func(r sdk.MiningGroupResult) (sdk.MiningGroupResult, error) {
				r.ObservedAt = time.Now().Add(-3 * time.Minute)
				return r, nil
			}
		}, status: "blocked"},
		{name: "future", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.observation = func(r sdk.MiningGroupResult) (sdk.MiningGroupResult, error) {
				r.ObservedAt = time.Now().Add(time.Minute)
				return r, nil
			}
		}, status: "blocked"},
		{name: "invalid", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.snapshot.Groups[1].Revision = 0
		}, status: "blocked"},
		{name: "pending", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.snapshot.Pending = true
		}, status: "blocked"},
		{name: "suspended", change: func(_ *testing.T, _ context.Context, _ retryFixture, m *lostMiningReply, _ []int64) {
			m.snapshot.Suspended = true
		}, status: "blocked"},
		{name: "controller replaced", change: func(t *testing.T, ctx context.Context, f retryFixture, _ *lostMiningReply, _ []int64) {
			_, err := f.conn.ExecContext(ctx, `UPDATE device SET mac_address='02:00:00:00:ff:99' WHERE id=$1`, f.target.DeviceID)
			require.NoError(t, err)
		}, status: "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, f, firmware, ids := newMiningControlFixture(t)
			m := &lostMiningReply{simulatedGroups: firmware}
			f.service.miners = m
			reviews, err := f.service.ReviewMining(ctx, nil, ids, true)
			require.NoError(t, err)
			_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), ids, true)
			require.NoError(t, err)
			require.Error(t, f.service.Reconcile(ctx, f.target.OrganizationID, f.target.DeviceID, f.target.DeviceIdentifier))
			before := f.state(t)
			tc.change(t, ctx, f, m, ids)
			firmware.calls = nil
			for range 2 {
				err = f.service.Reconcile(ctx, f.target.OrganizationID, f.target.DeviceID, f.target.DeviceIdentifier)
				if tc.name == "controller replaced" {
					require.Error(t, err)
					require.Empty(t, firmware.calls, "must not poll a replacement controller")
				} else {
					require.NoError(t, err)
				}
				after := f.state(t)
				require.Equal(t, tc.status, after.Status)
				if tc.message != "" {
					require.Equal(t, tc.message, after.Message)
				}
				require.Equal(t, before.AttemptID, after.AttemptID)
				var attemptStatus string
				require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT status FROM device_write_attempt WHERE attempt_id=$1`, before.AttemptID.UUID).Scan(&attemptStatus))
				if tc.status == "blocked" {
					require.Equal(t, before.StepKey, after.StepKey)
					require.Equal(t, "running", attemptStatus)
				} else {
					require.False(t, after.StepKey.Valid)
					require.Equal(t, "complete", attemptStatus)
				}
			}
			for _, call := range firmware.calls {
				require.True(t, call.ReadOnly(), "sent work must never resend a mutation")
			}
		})
	}
}

func TestMiningControlUnsentScopeChangeDoesNotNeedController(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(map[bool]string{false: "installation", true: "permission"}[revoke], func(t *testing.T) {
			ctx, f, firmware, ids := newMiningControlFixture(t)
			reviews, err := f.service.ReviewMining(ctx, nil, ids, true)
			require.NoError(t, err)
			_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), ids, true)
			require.NoError(t, err)
			if revoke {
				setMiningGroupPermissions(t, ctx, f, []string{authz.PermSiteRead})
			} else {
				_, err = f.conn.ExecContext(ctx, `UPDATE hashboard_installation SET removed_at=now() WHERE hashboard_id=$1 AND removed_at IS NULL`, ids[0])
				require.NoError(t, err)
			}
			f.service.miners = &lostMiningReply{simulatedGroups: firmware, lost: true, observation: func(r sdk.MiningGroupResult) (sdk.MiningGroupResult, error) {
				return r, errors.New("controller unavailable")
			}}
			firmware.calls = nil
			f.reconcile(t, ctx)
			require.Equal(t, "failed", f.state(t).Status)
			require.False(t, f.state(t).Step.Valid)
			require.Empty(t, firmware.calls)
			var status string
			require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT status FROM device_write_attempt WHERE attempt_id=$1`, f.state(t).AttemptID.UUID).Scan(&status))
			require.Equal(t, "complete", status)
			f.reconcile(t, ctx)
		})
	}
}

type miningReviewDatabaseFailure struct{ sqlc.Querier }

func (q miningReviewDatabaseFailure) GetPoolEquipmentDevice(context.Context, sqlc.GetPoolEquipmentDeviceParams) (sqlc.GetPoolEquipmentDeviceRow, error) {
	return sqlc.GetPoolEquipmentDeviceRow{}, errors.New("temporary database failure")
}
func TestMiningControlUnsentDatabaseErrorRetainsStep(t *testing.T) {
	ctx, f, firmware, ids := newMiningControlFixture(t)
	reviews, err := f.service.ReviewMining(ctx, nil, ids, true)
	require.NoError(t, err)
	_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), ids, true)
	require.NoError(t, err)
	before := f.state(t)
	firmware.calls = nil
	err = f.service.reconcileMining(ctx, miningReviewDatabaseFailure{sqlc.New(f.conn)}, before)
	require.ErrorContains(t, err, "temporary database failure")
	require.Equal(t, before.Step, f.state(t).Step)
	require.Equal(t, before.StepKey, f.state(t).StepKey)
	require.Equal(t, "pending", f.state(t).Status)
	require.Empty(t, firmware.calls)
	f.reconcile(t, ctx)
	require.Equal(t, "complete", f.state(t).Status)
}

type refusedMiningSelection struct {
	*simulatedGroups
	refused bool
}

func (m *refusedMiningSelection) GetMinerForCommand(context.Context, int64) (interfaces.Miner, error) {
	return m, nil
}
func (m *refusedMiningSelection) MiningGroups(ctx context.Context, request sdk.MiningGroupRequest) (sdk.MiningGroupResult, error) {
	if !request.ReadOnly() && !m.refused {
		m.refused = true
		return sdk.MiningGroupResult{}, devicewrite.NotDispatched(errors.New("controller selection failed"))
	}
	return m.simulatedGroups.MiningGroups(ctx, request)
}
func TestMiningControlSelectionRefusalCanRetryUnsentRequest(t *testing.T) {
	ctx, f, firmware, ids := newMiningControlFixture(t)
	f.service.miners = &refusedMiningSelection{simulatedGroups: firmware}
	reviews, err := f.service.ReviewMining(ctx, nil, ids, true)
	require.NoError(t, err)
	_, err = f.service.SetMining(ctx, reviews[0].Identifier, "g", reviews[0].Token, uuid.NewString(), ids, true)
	require.NoError(t, err)
	before := f.state(t)
	require.Error(t, f.service.Reconcile(ctx, f.target.OrganizationID, f.target.DeviceID, f.target.DeviceIdentifier))
	unsent, err := f.service.queries.MiningGroupStepIsUnsent(ctx, sqlc.MiningGroupStepIsUnsentParams{StepKey: before.StepKey.UUID, AttemptID: before.AttemptID.UUID})
	require.NoError(t, err)
	require.True(t, unsent)
	require.Equal(t, before.StepKey, f.state(t).StepKey)
	require.False(t, firmware.snapshot.Groups[1].Mining)
	f.reconcile(t, ctx)
	require.Equal(t, "complete", f.state(t).Status)
	var mutations []sdk.MiningGroupRequest
	for _, call := range firmware.calls {
		if !call.ReadOnly() {
			mutations = append(mutations, call)
		}
	}
	require.Len(t, mutations, 1)
	require.Equal(t, before.StepKey.UUID.String(), mutations[0].Key)
}
