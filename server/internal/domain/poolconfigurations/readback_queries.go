package poolconfigurations

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/block/proto-fleet/server/generated/sqlc"
)

// readbackQueries keeps the projection and portal response on the same evidence.
// Only reads used by assignment rendering are overridden; all data is scoped to
// this authorized selection and lives for one request.
type readbackQueries struct {
	sqlc.Querier
	assignments            map[AssignmentTarget]sqlc.GetPoolConfigurationAssignmentRow
	evidence               map[int64]sqlc.ListHashboardReadbacksRow
	boards                 map[int64]sqlc.ListPoolSelectionBoardsRow
	runtimes               map[int64]sqlc.GetPoolConfigurationRuntimeRow
	revisions              map[string]sqlc.PoolConfigurationRevision
	adopted                map[int64][]byte
	scope                  Scope
	installations, devices []int64
}

func loadReadbackQueries(ctx context.Context, q sqlc.Querier, scope Scope, rows []sqlc.ListPoolSelectionBoardsRow, visibleDevices map[int64]sqlc.ListPoolEquipmentAssignmentsRow) (*readbackQueries, error) {
	r := &readbackQueries{Querier: q, scope: scope, assignments: map[AssignmentTarget]sqlc.GetPoolConfigurationAssignmentRow{}, evidence: map[int64]sqlc.ListHashboardReadbacksRow{}, boards: map[int64]sqlc.ListPoolSelectionBoardsRow{}}
	seen := map[int64]bool{}
	for _, b := range rows {
		if b.AccountID != scope.AccountID {
			continue
		}
		r.installations = append(r.installations, b.InstallationID)
		r.boards[b.InstallationID] = b
		if !seen[b.DeviceID] {
			r.devices = append(r.devices, b.DeviceID)
			seen[b.DeviceID] = true
		}
	}
	assignments, err := q.ListPoolReadbackAssignments(ctx, sqlc.ListPoolReadbackAssignmentsParams{OrganizationID: scope.OrganizationID, InstallationIds: r.installations, DeviceIds: r.devices})
	if err != nil {
		return nil, err
	}
	for _, a := range assignments {
		r.assignments[AssignmentTarget{Kind: a.TargetKind, ID: a.TargetID}] = sqlc.GetPoolConfigurationAssignmentRow(a)
	}
	evidence, err := q.ListHashboardReadbacks(ctx, sqlc.ListHashboardReadbacksParams{OrganizationID: scope.OrganizationID, AccountID: scope.AccountID, InstallationIds: r.installations})
	if err != nil {
		return nil, err
	}
	for _, e := range evidence {
		b := r.boards[e.PoolHashboardReadback.InstallationID]
		if b.UsesContainerPools {
			if _, ok := visibleDevices[b.DeviceID]; !ok {
				continue
			}
		}
		r.evidence[e.PoolHashboardReadback.InstallationID] = e
	}
	return r, nil
}

func (r *readbackQueries) GetPoolConfigurationAssignment(_ context.Context, p sqlc.GetPoolConfigurationAssignmentParams) (sqlc.GetPoolConfigurationAssignmentRow, error) {
	a, ok := r.assignments[AssignmentTarget{Kind: p.TargetKind, ID: p.TargetID}]
	if !ok {
		return a, sql.ErrNoRows
	}
	return a, nil
}
func (r *readbackQueries) GetHashboardReadback(_ context.Context, p sqlc.GetHashboardReadbackParams) (sqlc.PoolHashboardReadback, error) {
	e, ok := r.evidence[p.InstallationID]
	a := e.PoolHashboardReadback
	if !ok || !e.BindingValid || a.AssignmentVersion != p.AssignmentVersion || a.ConfigurationID != p.ConfigurationID {
		return sqlc.PoolHashboardReadback{}, sql.ErrNoRows
	}
	return a, nil
}
func (r *readbackQueries) HasInvalidHashboardReadback(_ context.Context, p sqlc.HasInvalidHashboardReadbackParams) (bool, error) {
	e, ok := r.evidence[p.InstallationID]
	a := e.PoolHashboardReadback
	return ok && (!e.BindingValid) && a.AssignmentVersion == p.AssignmentVersion && a.ConfigurationID == p.ConfigurationID, nil
}

func (r *readbackQueries) loadRendering(ctx context.Context) error {
	ids := []string{}
	for _, a := range r.assignments {
		if !a.RetiredAt.Valid && a.AccountID == r.scope.account() {
			ids = append(ids, a.RevisionID)
		}
	}
	revisions, err := r.Querier.ListPoolReadbackRevisions(ctx, sqlc.ListPoolReadbackRevisionsParams{OrganizationID: r.scope.OrganizationID, AccountID: r.scope.account(), RevisionIds: ids})
	if err != nil {
		return err
	}
	r.revisions = map[string]sqlc.PoolConfigurationRevision{}
	for _, v := range revisions {
		r.revisions[v.RevisionID] = v
	}
	runtimes, err := r.Querier.ListPoolReadbackRuntimes(ctx, sqlc.ListPoolReadbackRuntimesParams{OrgID: r.scope.OrganizationID, DeviceIds: r.devices})
	if err != nil {
		return err
	}
	r.runtimes = map[int64]sqlc.GetPoolConfigurationRuntimeRow{}
	for _, v := range runtimes {
		r.runtimes[v.ID] = sqlc.GetPoolConfigurationRuntimeRow(v)
	}
	adopted, err := r.Querier.ListPoolReadbackAdoptedSlots(ctx, sqlc.ListPoolReadbackAdoptedSlotsParams{OrganizationID: r.scope.OrganizationID, InstallationIds: r.installations})
	if err != nil {
		return err
	}
	r.adopted = map[int64][]byte{}
	for _, v := range adopted {
		r.adopted[v.TargetID] = v.Slots
	}
	return nil
}
func (r *readbackQueries) GetPoolConfigurationRevision(_ context.Context, p sqlc.GetPoolConfigurationRevisionParams) (sqlc.PoolConfigurationRevision, error) {
	v, ok := r.revisions[p.RevisionID]
	if !ok || v.ConfigurationID != p.ConfigurationID {
		return v, sql.ErrNoRows
	}
	return v, nil
}
func (r *readbackQueries) GetPoolConfigurationRuntime(_ context.Context, p sqlc.GetPoolConfigurationRuntimeParams) (sqlc.GetPoolConfigurationRuntimeRow, error) {
	v, ok := r.runtimes[p.ID]
	if !ok {
		return v, sql.ErrNoRows
	}
	return v, nil
}
func (r *readbackQueries) GetAdoptedPoolBoardSnapshot(_ context.Context, p sqlc.GetAdoptedPoolBoardSnapshotParams) (json.RawMessage, error) {
	v, ok := r.adopted[p.TargetID]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return v, nil
}
func (r *readbackQueries) ListPoolSelectionBoards(_ context.Context, p sqlc.ListPoolSelectionBoardsParams) ([]sqlc.ListPoolSelectionBoardsRow, error) {
	rows := make([]sqlc.ListPoolSelectionBoardsRow, 0, len(p.InstallationIds))
	for _, id := range p.InstallationIds {
		if row, ok := r.boards[id]; ok {
			rows = append(rows, row)
		}
	}
	return rows, nil
}
