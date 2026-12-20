package hostedaccounts_test

import (
	"testing"

	"connectrpc.com/authn"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPairingInventoryStatusAppearsOnMiningGroupBoards(t *testing.T) {
	f, worker, _, repo, captured, module, controller, emptyModule, parent := newContainerPairingInventoryFixture(t, true)
	ctx := authn.SetInfo(t.Context(), &session.Info{UserID: f.host, OrganizationID: f.org, AuthMethod: session.AuthMethodSession})
	service := poolconfigurations.NewService(f.db, repo, f.pools, nil)
	_, err := f.db.ExecContext(ctx, `UPDATE hashboard_slot SET occupancy='unknown' WHERE module_id=$1 AND position=3`, emptyModule)
	require.NoError(t, err)
	require.Error(t, worker.ProcessLifecycle(ctx, parent))
	q := sqlc.New(f.db)
	require.NoError(t, q.DeferPoolLifecycleTransition(ctx, sqlc.DeferPoolLifecycleTransitionParams{TransitionID: parent, ResultCode: "inventory_unavailable"}))
	var board, installation int64
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT hashboard_id,id FROM hashboard_installation WHERE module_id=$1 AND removed_at IS NULL ORDER BY position LIMIT 1`, module).Scan(&board, &installation))
	for _, selection := range []poolconfigurations.BoardSelection{{ModuleIDs: []int64{module}}, {HashboardIDs: []int64{board}}} {
		got, err := service.GetBoardAssignments(ctx, "", selection)
		require.NoError(t, err)
		require.NotEmpty(t, got.Assignments)
		for _, a := range got.Assignments {
			require.Equal(t, "pending", a.State)
			require.Equal(t, "inventory_unavailable", a.ResultCode)
			require.Equal(t, parent.String(), a.OperationID)
			require.Empty(t, a.ConfigurationID, "preparation status must not expose captured defaults")
			require.Empty(t, a.Name)
		}
	}
	// Existing board work keeps its own operation and outcome.
	op, err := db.WithTransaction(ctx, f.db, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, poolconfigurations.Scope{OrganizationID: f.org}, f.host, captured.ID, captured.RevisionID, []poolconfigurations.AssignmentChange{{Target: poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installation, DeviceID: controller}}})
	})
	require.NoError(t, err)
	for _, state := range []string{"pending", "uncertain"} {
		_, err := f.db.ExecContext(ctx, `UPDATE pool_configuration_operation_target SET state=$2 WHERE operation_id=$1`, op.ID, state)
		require.NoError(t, err)
		got, err := service.GetBoardAssignments(ctx, "", poolconfigurations.BoardSelection{HashboardIDs: []int64{board}})
		require.NoError(t, err)
		require.Len(t, got.Assignments, 1)
		require.Equal(t, op.ID, got.Assignments[0].OperationID)
		require.Equal(t, state, got.Assignments[0].State)
		require.NotEqual(t, "inventory_unavailable", got.Assignments[0].ResultCode)
	}
}

func TestPairingInventoryStatusDoesNotExposeHostParentToCustomer(t *testing.T) {
	f, _, _, repo, _, module, _, _, parent := newContainerPairingInventoryFixture(t, true)
	var board int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND removed_at IS NULL ORDER BY position LIMIT 1`, module).Scan(&board))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, board, 0)))
	require.NoError(t, sqlc.New(f.db).DeferPoolLifecycleTransition(t.Context(), sqlc.DeferPoolLifecycleTransitionParams{TransitionID: parent, ResultCode: "inventory_unavailable"}))
	service := poolconfigurations.NewService(f.db, repo, f.pools, nil)
	ctx, err := hostedaccounts.WithRequestAccountID(f.sessionContext(t), f.account.AccountID)
	require.NoError(t, err)
	got, err := service.GetBoardAssignments(ctx, f.account.AccountID, poolconfigurations.BoardSelection{ModuleIDs: []int64{module}})
	require.NoError(t, err)
	require.Len(t, got.Assignments, 1)
	require.Equal(t, board, got.Assignments[0].HashboardID)
	require.NotEqual(t, parent.String(), got.Assignments[0].OperationID)
	require.NotEqual(t, "inventory_unavailable", got.Assignments[0].ResultCode)
	var installation int64
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT id FROM hashboard_installation WHERE hashboard_id=$1 AND removed_at IS NULL`, board).Scan(&installation))
	events, err := sqlc.New(f.db).ListVisiblePoolLifecycleTransitions(ctx, sqlc.ListVisiblePoolLifecycleTransitionsParams{OrganizationID: f.org, OwnerAccountID: f.account.ID, InstallationIds: []int64{installation}})
	require.NoError(t, err)
	require.NotEmpty(t, events, "the customer ownership event must be visible")
	for _, event := range events {
		require.NotEqual(t, parent, event.TransitionID, "customer query must exclude the host parent before display precedence applies")
	}
}

func TestPairingInventoryStatusPreservesWholeContainerOperation(t *testing.T) {
	f, _, _, repo, captured, module, controller, emptyModule, _ := newContainerPairingInventoryFixture(t, true)
	ctx := authn.SetInfo(t.Context(), &session.Info{UserID: f.host, OrganizationID: f.org, AuthMethod: session.AuthMethodSession})
	_, err := f.db.ExecContext(ctx, `UPDATE container_module SET retired_at=clock_timestamp() WHERE id=$1`, emptyModule)
	require.NoError(t, err)
	_, err = f.db.ExecContext(ctx, `UPDATE container_mining_group_state SET observed='{"supported":true,"enabled":false}',observed_at=clock_timestamp() WHERE device_id=$1`, controller)
	require.NoError(t, err)
	op, err := db.WithTransaction(ctx, f.db, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, poolconfigurations.Scope{OrganizationID: f.org}, f.host, captured.ID, captured.RevisionID, []poolconfigurations.AssignmentChange{{Target: poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: controller, DeviceID: controller}}})
	})
	require.NoError(t, err)
	_, err = f.db.ExecContext(ctx, `UPDATE pool_configuration_operation_target SET state='uncertain',result_code='write_uncertain' WHERE operation_id=$1`, op.ID)
	require.NoError(t, err)
	q := sqlc.New(f.db)
	for _, status := range []sqlc.PairingStatusEnum{sqlc.PairingStatusEnumUNPAIRED, sqlc.PairingStatusEnumPAIRED} {
		_, err := q.UpsertDevicePairing(ctx, sqlc.UpsertDevicePairingParams{DeviceID: controller, PairingStatus: status})
		require.NoError(t, err)
	}
	var parent uuid.UUID
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=0 AND state='pending'`, controller).Scan(&parent))
	require.NoError(t, q.DeferPoolLifecycleTransition(ctx, sqlc.DeferPoolLifecycleTransitionParams{TransitionID: parent, ResultCode: "inventory_unavailable"}))
	service := poolconfigurations.NewService(f.db, repo, f.pools, nil)
	got, err := service.GetBoardAssignments(ctx, "", poolconfigurations.BoardSelection{ModuleIDs: []int64{module}})
	require.NoError(t, err)
	require.Len(t, got.Assignments, 3)
	for _, assignment := range got.Assignments {
		require.Equal(t, op.ID, assignment.OperationID, "waiting parent must not hide the retained whole-container write")
		require.Equal(t, "write_uncertain", assignment.ResultCode)
		require.Equal(t, "uncertain", assignment.State)
	}
}
