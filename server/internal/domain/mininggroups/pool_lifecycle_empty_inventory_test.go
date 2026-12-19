package mininggroups

import (
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestMiningStopReviewRecoversAfterEmptyModulePairingExpansion(t *testing.T) {
	ctx, f, firmware, ids := newMiningControlFixture(t)
	for i := range firmware.snapshot.Groups {
		firmware.snapshot.Groups[i].Mining = true
	}
	before := append([]sdk.MiningGroup(nil), firmware.snapshot.Groups...)
	_, err := f.conn.ExecContext(ctx, `INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at) SELECT tank_id,2,first_seen_at,last_seen_at FROM container_module WHERE id=(SELECT module_id FROM hashboard_installation WHERE hashboard_id=$1 AND removed_at IS NULL)`, ids[0])
	require.NoError(t, err)
	publishSharedBoardInventory(t, ctx, f)
	_, err = f.conn.ExecContext(ctx, `UPDATE container_inventory SET hashboard_inventory_complete=true WHERE device_id=$1`, f.target.DeviceID)
	require.NoError(t, err)
	var parent uuid.UUID
	require.NoError(t, f.conn.QueryRowContext(ctx, `UPDATE pool_lifecycle_transition SET state='pending' WHERE device_id=$1 AND asset_kind=0 AND reason='pairing' RETURNING transition_id`, f.target.DeviceID).Scan(&parent))
	_, err = f.service.ReviewMining(ctx, nil, ids, false)
	require.ErrorContains(t, err, "Wait for pending pool changes before changing mining")
	repo := poolconfigurations.NewRepository(f.service.secrets)
	reviewer := poolapplications.NewReviewer(f.service.pools, removalCapabilities{})
	worker := poolapplications.NewWorker(f.conn, repo, reviewer, firmware, f.service.secrets)
	require.NoError(t, worker.ProcessLifecycle(ctx, parent))
	_, err = f.service.ReviewMining(ctx, nil, ids, false)
	require.ErrorContains(t, err, "Wait for pending pool changes before changing mining", "the installed board's child task must retain admission")
	var child uuid.UUID
	require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND reason='pairing'`, f.target.DeviceID).Scan(&child))
	row, err := sqlc.New(f.conn).GetPoolLifecycleTransition(ctx, child)
	require.NoError(t, err)
	require.False(t, row.ConfigurationID.Valid, "the pairing cycle predates the fixture's later pool default")
	require.NoError(t, worker.ProcessLifecycle(ctx, child))
	reviews, err := f.service.ReviewMining(ctx, nil, ids, false)
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	require.Equal(t, "g", reviews[0].Capture.Group.ID)
	require.False(t, reviews[0].Capture.Mining)
	require.Equal(t, before, firmware.snapshot.Groups, "Stop review must preserve every group's mining state")
	for _, call := range firmware.calls {
		require.True(t, call.ReadOnly(), "pairing expansion and Stop review must not dispatch a command")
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
