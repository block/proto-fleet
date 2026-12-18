package poolconfigurations

import (
	"context"
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestLiveRecoveryCompletedPoolClear(t *testing.T) {
	for _, kind := range []string{"shared", "lifecycle"} {
		for _, state := range []string{"applying", "uncertain"} {
			t.Run(kind+"/"+state, func(t *testing.T) {
				conn, scope, repo, target, config := defaultRetirementFixture(t)
				ctx := t.Context()
				q := sqlc.New(conn)
				removal := uuid.New()
				if kind == "shared" {
					_, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (Operation, error) {
						return repo.Assign(ctx, q, scope, 1, config.ID, config.RevisionID, []AssignmentChange{{Target: target, ReviewedBinding: "{}"}})
					})
					require.NoError(t, err)
					_, err = conn.ExecContext(ctx, `INSERT INTO pool_configuration_operation(operation_id,organization_id,configuration_id,revision_id,actor_id,kind) VALUES($1,$2,$3,$4,1,'clear')`, removal.String(), scope.OrganizationID, config.ID, config.RevisionID)
					require.NoError(t, err)
					_, err = conn.ExecContext(ctx, `INSERT INTO pool_configuration_operation_target(organization_id,operation_id,target_kind,target_id,assignment_version,reviewed_binding) SELECT organization_id,$1,target_kind,target_id,version,'{}' FROM pool_configuration_assignment WHERE organization_id=$2 AND device_id=$3`, removal.String(), scope.OrganizationID, target.DeviceID)
					require.NoError(t, err)
				} else {
					_, err := conn.ExecContext(ctx, `INSERT INTO pool_lifecycle_transition(transition_id,organization_id,device_id,asset_kind,asset_id,reason) VALUES($1,$2,$3,5,$3,'ownership')`, removal, scope.OrganizationID, target.DeviceID)
					require.NoError(t, err)
					_, err = q.PreparePoolLifecycleTransition(ctx, sqlc.PreparePoolLifecycleTransitionParams{TransitionID: removal, TargetKind: target.Kind, TargetID: target.ID, ReviewedBinding: "{}"})
					require.NoError(t, err)
				}
				service := devicewrite.NewService(conn)
				var id uuid.UUID
				err := service.WithRecordedHostAttempt(devicewrite.WithPoolOperation(ctx, removal), scope.OrganizationID, target.DeviceID, 0, commandtype.UpdateMiningPools, func(q sqlc.Querier, physical uuid.UUID) error {
					id = physical
					_, err := q.AcceptPoolRemoval(ctx, sqlc.AcceptPoolRemovalParams{RemovalID: removal, PhysicalAttemptID: uuid.NullUUID{UUID: physical, Valid: true}})
					return err
				}, func(ctx context.Context) error {
					return devicewrite.Dispatch(ctx, func(context.Context) error { return nil })
				})
				require.NoError(t, err)
				_, err = q.FinishPoolRemoval(ctx, sqlc.FinishPoolRemovalParams{RemovalID: removal, State: state, ResultCode: "clear_verification_unavailable"})
				require.NoError(t, err)
				candidates, err := service.ListLiveRecovery(ctx, scope.OrganizationID, uuid.Nil, 50)
				require.NoError(t, err)
				require.Len(t, candidates, 1)
				require.Equal(t, id, candidates[0].AttemptID)
				require.Equal(t, "complete", candidates[0].Status)
				preview, err := service.PreviewLiveRecovery(ctx, scope.OrganizationID, id)
				require.NoError(t, err)
				require.Equal(t, removal, preview.PoolRemovalID)
				require.Len(t, preview.Effects, 1)
				require.Equal(t, "failed / interrupted", preview.Effects[0].ResultingState)
				require.Equal(t, state+" / clear_verification_unavailable", preview.Effects[0].PriorState)
				result, err := service.ClearLiveRecovery(ctx, scope.OrganizationID, id, preview.Token, 1, 1)
				require.NoError(t, err)
				require.Equal(t, preview.Fence.Epoch+1, result.FenceEpoch)
				var actualState, code string
				if kind == "shared" {
					err = conn.QueryRowContext(ctx, `SELECT state,result_code FROM pool_configuration_operation_target WHERE operation_id=$1`, removal.String()).Scan(&actualState, &code)
				} else {
					err = conn.QueryRowContext(ctx, `SELECT state,result_code FROM pool_lifecycle_transition WHERE transition_id=$1`, removal).Scan(&actualState, &code)
				}
				require.NoError(t, err)
				require.Equal(t, "failed", actualState)
				require.Equal(t, "interrupted", code)
				var status, auditStatus string
				require.NoError(t, conn.QueryRowContext(ctx, `SELECT a.status,r.evidence->>'resulting_status' FROM device_write_attempt a JOIN device_write_recovery r USING(attempt_id) WHERE a.attempt_id=$1`, id).Scan(&status, &auditStatus))
				require.Equal(t, "complete", status)
				require.Equal(t, "complete", auditStatus)
				candidates, err = service.ListLiveRecovery(ctx, scope.OrganizationID, uuid.Nil, 50)
				require.NoError(t, err)
				require.Empty(t, candidates)
			})
		}
	}
}

func TestLiveRecoveryDirectPoolApply(t *testing.T) {
	const terminalState = "superseded"
	for _, state := range []string{"applying", "failed", terminalState} {
		t.Run(state, func(t *testing.T) {
			conn, scope, repo, target, config := defaultRetirementFixture(t)
			ctx := t.Context()
			op, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (Operation, error) {
				return repo.Assign(ctx, q, scope, 1, config.ID, config.RevisionID, []AssignmentChange{{Target: target, ReviewedBinding: "{}"}})
			})
			require.NoError(t, err)
			service := devicewrite.NewService(conn)
			var id uuid.UUID
			err = service.WithRecordedHostAttempt(ctx, scope.OrganizationID, target.DeviceID, 0, commandtype.UpdateMiningPools, func(q sqlc.Querier, physical uuid.UUID) error {
				id = physical
				attempt, err := q.ClaimPoolConfigurationTarget(ctx, sqlc.ClaimPoolConfigurationTargetParams{OrganizationID: scope.OrganizationID, OperationID: op.ID, TargetKind: target.Kind, TargetID: target.ID, DeviceID: target.DeviceID})
				if err != nil {
					return err
				}
				_, err = q.LinkPoolConfigurationAttempt(ctx, sqlc.LinkPoolConfigurationAttemptParams{OrganizationID: scope.OrganizationID, OperationID: op.ID, TargetKind: target.Kind, TargetID: target.ID, Attempt: attempt, AttemptID: uuid.NullUUID{UUID: physical, Valid: true}})
				return err
			}, func(context.Context) error { return nil })
			require.NoError(t, err)
			_, err = conn.ExecContext(ctx, `UPDATE device_write_attempt SET status='unknown',finished_at=clock_timestamp() WHERE attempt_id=$1`, id)
			require.NoError(t, err)
			_, err = conn.ExecContext(ctx, `UPDATE pool_configuration_operation_target SET state=$2,result_code='write_uncertain',physical_attempt_id=$3 WHERE operation_id=$1`, op.ID, state, id)
			require.NoError(t, err)
			p, err := service.PreviewLiveRecovery(ctx, scope.OrganizationID, id)
			require.NoError(t, err)
			require.Len(t, p.Effects, 1)
			require.Equal(t, state+" / "+resultWriteUncertain, p.Effects[0].PriorState)
			expectedState, expectedCode := "failed", "interrupted"
			if state == terminalState {
				expectedState, expectedCode = state, resultWriteUncertain
			}
			require.Equal(t, expectedState+" / "+expectedCode, p.Effects[0].ResultingState)
			_, err = service.ClearLiveRecovery(ctx, scope.OrganizationID, id, p.Token, 1, 1)
			require.NoError(t, err)
			var actualState, actualCode, prior string
			require.NoError(t, conn.QueryRowContext(ctx, `SELECT state,result_code FROM pool_configuration_operation_target WHERE operation_id=$1`, op.ID).Scan(&actualState, &actualCode))
			require.Equal(t, expectedState, actualState)
			require.Equal(t, expectedCode, actualCode)
			require.NoError(t, conn.QueryRowContext(ctx, `SELECT e->>'PriorState' FROM device_write_recovery r,jsonb_array_elements(r.evidence->'prior'->'effects') e WHERE r.attempt_id=$1 AND e->>'Kind'='pool target'`, id).Scan(&prior))
			require.Equal(t, state+" / "+resultWriteUncertain, prior)
		})
	}
}
