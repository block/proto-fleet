package mininggroups

import (
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestMiningStopReviewRecoversAfterEmptyModulePairingExpansion(t *testing.T) {
	for _, withDefault := range []bool{false, true} {
		name := "no_default"
		if withDefault {
			name = "default_at_pairing"
		}
		t.Run(name, func(t *testing.T) {
			ctx, f, firmware, ids := newMiningControlFixture(t)
			firmware.snapshot.Groups[1].Mining = true
			before := append([]sdk.MiningGroup(nil), firmware.snapshot.Groups...)
			repo := poolconfigurations.NewRepository(f.service.secrets)
			reviewer := poolapplications.NewReviewer(f.service.pools, sharedCapabilities{})
			f.service.WithPoolConfigurations(repo, reviewer)
			service := poolconfigurations.NewService(f.conn, repo, f.service.pools, reviewer)
			q := sqlc.New(f.conn)
			var config poolconfigurations.Configuration
			var err error
			if withDefault {
				config, err = service.Create(ctx, "", poolconfigurations.RevisionOptions{Name: "Pairing default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pairing.example:3333", Username: "pairing-worker"}}})
				require.NoError(t, err)
				require.True(t, config.IsDefault)
				for _, status := range []sqlc.PairingStatusEnum{sqlc.PairingStatusEnumUNPAIRED, sqlc.PairingStatusEnumPAIRED} {
					_, err = q.UpsertDevicePairing(ctx, sqlc.UpsertDevicePairingParams{DeviceID: f.target.DeviceID, PairingStatus: status})
					require.NoError(t, err)
				}
			}
			_, err = f.conn.ExecContext(ctx, `INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at) SELECT tank_id,2,first_seen_at,last_seen_at FROM container_module WHERE id=(SELECT module_id FROM hashboard_installation WHERE hashboard_id=$1 AND removed_at IS NULL)`, ids[0])
			require.NoError(t, err)
			_, err = q.AdvanceContainerInventory(ctx, sqlc.AdvanceContainerInventoryParams{DeviceIdentifier: f.target.DeviceIdentifier, ObservedAt: time.Now().UTC()})
			require.NoError(t, err)
			publishSharedBoardInventory(t, ctx, f)
			_, err = f.conn.ExecContext(ctx, `UPDATE container_inventory SET hashboard_inventory_complete=true WHERE device_id=$1`, f.target.DeviceID)
			require.NoError(t, err)
			var parent uuid.UUID
			require.NoError(t, f.conn.QueryRowContext(ctx, `UPDATE pool_lifecycle_transition SET state='pending' WHERE device_id=$1 AND asset_kind=0 AND reason='pairing' AND pairing_cycle_id=(SELECT cycle_id FROM pool_pairing_cycle WHERE device_id=$1) RETURNING transition_id`, f.target.DeviceID).Scan(&parent))
			_, err = f.service.ReviewMining(ctx, nil, ids, false)
			require.ErrorContains(t, err, "Wait for pending pool changes before changing mining")
			worker := poolapplications.NewWorker(f.conn, repo, reviewer, firmware, f.service.secrets).WithBoardApplications(f.service)
			require.NoError(t, worker.ProcessLifecycle(ctx, parent))
			_, err = f.service.ReviewMining(ctx, nil, ids, false)
			require.ErrorContains(t, err, "Wait for pending pool changes before changing mining", "the installed board's child task must retain admission")
			var child uuid.UUID
			require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND reason='pairing' AND pairing_cycle_id=(SELECT pairing_cycle_id FROM pool_lifecycle_transition WHERE transition_id=$2)`, f.target.DeviceID, parent).Scan(&child))
			row, err := q.GetPoolLifecycleTransition(ctx, child)
			require.NoError(t, err)
			require.Equal(t, withDefault, row.ConfigurationID.Valid)
			if withDefault {
				require.Equal(t, config.ID, row.ConfigurationID.String)
			}
			require.NoError(t, worker.ProcessLifecycle(ctx, child))
			if withDefault {
				row, err = q.GetPoolLifecycleTransition(ctx, child)
				require.NoError(t, err)
				require.True(t, row.OperationID.Valid)
				_, err = f.service.ReviewMining(ctx, nil, ids, false)
				require.ErrorContains(t, err, "Wait for pending pool changes before changing mining", "accepted default work must block Stop")
				target := poolconfigurations.AssignmentTarget{Kind: row.TargetKind, ID: row.TargetID, DeviceID: row.DeviceID}
				require.NoError(t, worker.Execute(ctx, f.target.OrganizationID, row.OperationID.String, target))
				require.True(t, active(f.state(t).Status))
				_, err = f.service.ReviewMining(ctx, nil, ids, false)
				require.Error(t, err, "the admitted pool write must block Stop until it settles")
				for i := 0; i < 30 && active(f.state(t).Status); i++ {
					require.NoError(t, f.service.Reconcile(ctx, f.target.OrganizationID, f.target.DeviceID, f.target.DeviceIdentifier))
				}
				require.Equal(t, "complete", f.state(t).Status, f.state(t).Message)
				operation, err := service.GetOperation(ctx, "", row.OperationID.String)
				require.NoError(t, err)
				require.Len(t, operation.Targets, 1)
				require.Equal(t, "verified", operation.Targets[0].State)
				require.NoError(t, q.ReconcilePoolLifecycleOperations(ctx))
				row, err = q.GetPoolLifecycleTransition(ctx, child)
				require.NoError(t, err)
				require.Equal(t, "verified", row.State)
				require.Equal(t, before[0], firmware.snapshot.Groups[0], "automatic board pools must preserve Default")
			}
			settled := append([]sdk.MiningGroup(nil), firmware.snapshot.Groups...)
			callCount := len(firmware.calls)
			reviews, err := f.service.ReviewMining(ctx, nil, ids, false)
			require.NoError(t, err)
			require.Len(t, reviews, 1)
			require.False(t, reviews[0].Capture.Mining)
			if withDefault {
				require.Equal(t, "fleet-group", reviews[0].Capture.Group.ID)
				var applied *sdk.MiningGroup
				for i := range firmware.snapshot.Groups {
					group := &firmware.snapshot.Groups[i]
					if group.ID == reviews[0].Capture.Group.ID {
						applied = group
					}
					for _, prior := range before {
						if group.ID == prior.ID {
							require.Equal(t, prior.Mining, group.Mining, "automatic board pools must preserve other groups' mining state")
						}
					}
				}
				require.NotNil(t, applied)
				require.Len(t, applied.Pools, 1)
				require.Equal(t, "stratum+tcp://pairing.example:3333", applied.Pools[0].URL)
				require.Equal(t, "pairing-worker", applied.Pools[0].Username)
			} else {
				require.Equal(t, "g", reviews[0].Capture.Group.ID)
				require.Equal(t, before, firmware.snapshot.Groups)
				callCount = 0
			}
			require.Equal(t, settled, firmware.snapshot.Groups, "Stop review must preserve every group's state")
			for _, call := range firmware.calls[callCount:] {
				require.True(t, call.ReadOnly(), "Stop review must not dispatch a command: %s", call.Action)
			}
		})
	}
}

func TestMiningStopReviewStillBlocksPendingAndUncertainPoolWrites(t *testing.T) {
	for _, state := range []string{"pending", "uncertain"} {
		t.Run(state, func(t *testing.T) {
			ctx, f, firmware, ids := newMiningControlFixture(t)
			info, err := OperatorPrincipal(ctx)
			require.NoError(t, err)
			repo := poolconfigurations.NewRepository(f.service.secrets)
			scope := poolconfigurations.Scope{OrganizationID: f.target.OrganizationID}
			operation, err := db.WithTransaction(ctx, f.conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
				config, err := repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{Name: "Pending pools", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pending.example", Username: "pending"}}})
				if err != nil {
					return poolconfigurations.Operation{}, err
				}
				return repo.Assign(ctx, q, scope, info.UserID, config.ID, config.RevisionID, []poolconfigurations.AssignmentChange{{Target: poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: f.target.DeviceID, DeviceID: f.target.DeviceID}}})
			})
			require.NoError(t, err)
			_, err = f.conn.ExecContext(ctx, `UPDATE pool_configuration_operation_target SET state=$2 WHERE operation_id=$1`, operation.ID, state)
			require.NoError(t, err)
			_, err = f.service.ReviewMining(ctx, nil, ids, false)
			require.ErrorContains(t, err, "Wait for pending pool changes before changing mining")
			for _, call := range firmware.calls {
				require.True(t, call.ReadOnly())
			}
		})
	}
}
