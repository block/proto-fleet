package poolconfigurations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ReadbackFreshness is shared by the Fleet projection and the portal endpoint.
const ReadbackFreshness = 3 * time.Minute
const (
	checkUnavailable   = "check_unavailable"
	stateApplying      = "applying"
	stateVerified      = "verified"
	stateUnverified    = "applied_unverified"
	stateUnavailable   = "unavailable"
	codeWriteUncertain = "write_uncertain"
)

func (s *Service) GetHashboardPoolStatus(ctx context.Context, accountID string, ids []int64) ([]*pb.HashboardPoolStatus, error) {
	if accountID == "" || len(ids) < 1 || len(ids) > 500 {
		return nil, fleeterror.NewInvalidArgumentError("select an account and between 1 and 500 hashboards")
	}
	return withAuthority(ctx, s, accountID, Read, func(q sqlc.Querier, p Principal) ([]*pb.HashboardPoolStatus, error) {
		assignments, err := s.boardAssignments(ctx, q, p, BoardSelection{HashboardIDs: ids})
		if err != nil {
			return nil, err
		}
		if len(assignments.Assignments) != len(ids) {
			return nil, fleeterror.NewForbiddenError("selected hashboards are unavailable")
		}
		if err := assignments.readbacks.loadRendering(ctx); err != nil {
			return nil, err
		}
		q = assignments.readbacks
		byID := map[int64]*pb.HashboardPoolStatus{}
		for _, a := range assignments.Assignments {
			status := &pb.HashboardPoolStatus{HashboardId: a.HashboardID, State: a.State, ResultCode: a.ResultCode, ConfigurationId: a.ConfigurationID, OperationId: a.OperationID, Stale: true}
			board, hasBoard := assignments.readbacks.boards[a.InstallationID]
			if board.WorkerNameSet {
				status.WorkerName = &pb.HashboardWorkerName{Mode: board.WorkerNameMode}
				if board.WorkerNameMode == "custom" {
					status.WorkerName.Name = board.WorkerName
				}
			}
			evidence, assignment, err := boardReadback(ctx, q, p.Scope, a)
			if runtime, ok := assignments.readbacks.runtimes[a.DeviceID]; hasBoard && ok {
				resolver, ok := s.equipment.(WorkerInputResolver)
				if !ok {
					return nil, fleeterror.NewInternalError("worker naming is unavailable")
				}
				target := AssignmentTarget{Kind: TargetInstallation, ID: a.InstallationID, DeviceID: a.DeviceID}
				if assignment.ConfigurationID != "" {
					target = AssignmentTarget{Kind: assignment.TargetKind, ID: assignment.TargetID, DeviceID: assignment.DeviceID}
				}
				_, name, err := resolver.WorkerInputs(ctx, q, p.Scope, target, runtime)
				if err != nil {
					return nil, err
				}
				status.EffectiveWorkerName = &name
			}
			status.AssignmentVersion = assignment.Version
			if assignment.ConfigurationID != "" {
				resolver, ok := s.equipment.(WorkerInputResolver)
				if !ok {
					return nil, fleeterror.NewInternalError("worker naming is unavailable")
				}
				slots, renderErr := RenderAssignmentSlots(ctx, q, p.Scope, assignment, resolver)
				if renderErr != nil {
					return nil, renderErr
				}
				for i, slot := range slots {
					status.Expected = append(status.Expected, &pb.ReportedPool{Priority: uint32(i), Url: slot.URL, Username: slot.Username}) // #nosec G115 -- at most three pools.
				}
			}
			if err == nil {
				status.CheckedAt = timestamppb.New(evidence.CheckedAt)
				status.CurrentAssignment = true
				status.Stale = !evidence.ReadbackAvailable || evidence.CheckedAt.Before(a.UpdatedAt) || !evidence.ObservedAt.Valid || time.Since(evidence.ObservedAt.Time) > ReadbackFreshness || evidence.ResultCode == checkUnavailable
				if evidence.ObservedAt.Valid {
					status.ObservedAt = timestamppb.New(evidence.ObservedAt.Time)
				}
				var reported []PoolReading
				if json.Unmarshal(evidence.Reported, &reported) != nil {
					return nil, fleeterror.NewInternalError("invalid pool readback evidence")
				}
				for _, pool := range reported {
					if pool.Priority < 0 {
						return nil, fleeterror.NewInternalError("invalid pool priority")
					}
					status.Reported = append(status.Reported, &pb.ReportedPool{Priority: uint32(pool.Priority), Url: PublicPoolURL(pool.URL), Username: pool.Username})
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			byID[a.HashboardID] = status
		}
		result := make([]*pb.HashboardPoolStatus, 0, len(ids))
		for _, id := range ids {
			if byID[id] == nil {
				return nil, fleeterror.NewForbiddenError("selected hashboards are unavailable")
			}
			result = append(result, byID[id])
		}
		return result, nil
	})
}

func boardReadback(ctx context.Context, q sqlc.Querier, scope Scope, a sqlc.ListPoolBoardAssignmentsRow) (sqlc.PoolHashboardReadback, sqlc.GetPoolConfigurationAssignmentRow, error) {
	version := int64(0)
	assignment, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: scope.OrganizationID, TargetKind: TargetInstallation, TargetID: a.InstallationID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return sqlc.PoolHashboardReadback{}, sqlc.GetPoolConfigurationAssignmentRow{}, err
	}
	if (err != nil || assignment.RetiredAt.Valid) && a.ConfigurationID != "" {
		assignment, err = q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: scope.OrganizationID, TargetKind: TargetDevice, TargetID: a.DeviceID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return sqlc.PoolHashboardReadback{}, sqlc.GetPoolConfigurationAssignmentRow{}, err
		}
	}
	if err == nil && !assignment.RetiredAt.Valid && assignment.AccountID == scope.account() && assignment.ConfigurationID == a.ConfigurationID {
		version = assignment.Version
	} else {
		assignment = sqlc.GetPoolConfigurationAssignmentRow{}
	}
	evidence, err := q.GetHashboardReadback(ctx, sqlc.GetHashboardReadbackParams{OrganizationID: scope.OrganizationID, InstallationID: a.InstallationID, AccountID: scope.AccountID, AssignmentVersion: version, ConfigurationID: a.ConfigurationID})
	return evidence, assignment, err
}

func projectBoardReadbacks(ctx context.Context, q sqlc.Querier, scope Scope, rows []sqlc.ListPoolBoardAssignmentsRow, protected map[int64]bool) error {
	for i := range rows {
		a := &rows[i]
		if protected[a.InstallationID] || a.State == "pending" || a.State == stateApplying {
			continue
		}
		evidence, assignment, err := boardReadback(ctx, q, scope, *a)
		if errors.Is(err, sql.ErrNoRows) {
			if a.State == stateVerified {
				invalid, queryErr := q.HasInvalidHashboardReadback(ctx, sqlc.HasInvalidHashboardReadbackParams{OrganizationID: scope.OrganizationID, InstallationID: a.InstallationID, AccountID: scope.AccountID, AssignmentVersion: assignment.Version, ConfigurationID: a.ConfigurationID})
				if queryErr != nil {
					return queryErr
				}
				if invalid {
					a.State, a.ResultCode = stateUnverified, checkUnavailable
				}
			}
			continue
		}
		if err != nil {
			return err
		}
		if evidence.CheckedAt.Before(a.UpdatedAt) {
			continue
		}
		if time.Since(evidence.CheckedAt) > ReadbackFreshness {
			uncertain := a.ResultCode == codeWriteUncertain || evidence.ResultCode == codeWriteUncertain
			a.State, a.ResultCode = stateUnavailable, checkUnavailable
			if a.ConfigurationID != "" {
				a.State = stateUnverified
			}
			if uncertain {
				a.ResultCode = codeWriteUncertain
			}
			continue
		}
		a.State, a.ResultCode, a.UpdatedAt = evidence.State, evidence.ResultCode, evidence.CheckedAt
	}
	return nil
}
