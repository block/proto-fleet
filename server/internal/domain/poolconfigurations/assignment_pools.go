package poolconfigurations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/block/proto-fleet/server/generated/sqlc"
)

// WorkerInputResolver reads the naming policy without contacting hardware.
type WorkerInputResolver interface {
	WorkerInputs(ctx context.Context, q sqlc.Querier, scope Scope, target AssignmentTarget, runtime sqlc.GetPoolConfigurationRuntimeRow) (string, string, error)
}

// RenderAssignmentSlots uses the immutable revision and current equipment naming.
// Passwords remain encrypted; callers must never return these slots directly.
func RenderAssignmentSlots(ctx context.Context, q sqlc.Querier, scope Scope, a sqlc.GetPoolConfigurationAssignmentRow, resolver WorkerInputResolver) ([]StoredSlot, error) {
	revision, err := q.GetPoolConfigurationRevision(ctx, sqlc.GetPoolConfigurationRevisionParams{OrganizationID: scope.OrganizationID, AccountID: a.AccountID, ConfigurationID: a.ConfigurationID, RevisionID: a.RevisionID})
	if err != nil {
		return nil, err
	}
	slots, err := DecodeSlots(revision.Slots)
	if err != nil {
		return nil, err
	}
	if a.TargetKind == TargetInstallation && !a.OperationID.Valid {
		frozen, err := q.GetAdoptedPoolBoardSnapshot(ctx, sqlc.GetAdoptedPoolBoardSnapshotParams{OrganizationID: scope.OrganizationID, TargetID: a.TargetID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			slots, err = DecodeSlots(frozen)
			if err != nil {
				return nil, err
			}
		}
	}
	runtime, err := q.GetPoolConfigurationRuntime(ctx, sqlc.GetPoolConfigurationRuntimeParams{OrgID: scope.OrganizationID, ID: a.DeviceID})
	if err != nil {
		return nil, err
	}
	workerID, workerName, err := resolver.WorkerInputs(ctx, q, scope, AssignmentTarget{Kind: a.TargetKind, ID: a.TargetID, DeviceID: a.DeviceID}, runtime)
	if err != nil {
		return nil, err
	}
	for i := range slots {
		slots[i].Username, err = RenderWorker(slots[i].Username, slots[i].WorkerTemplate, workerID, workerName)
		if err != nil {
			return nil, err
		}
	}
	return slots, nil
}
