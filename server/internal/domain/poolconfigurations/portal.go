package poolconfigurations

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type portalEquipmentKey struct{}

// WithPortalEquipment marks the dedicated machine submission/dispatch path.
// It grants no authority: equipment admission still validates the live key.
func WithPortalEquipment(ctx context.Context) context.Context {
	return context.WithValue(ctx, portalEquipmentKey{}, true)
}
func PortalEquipment(ctx context.Context) bool {
	v, _ := ctx.Value(portalEquipmentKey{}).(bool)
	return v
}

func (s *Service) SetHashboardPools(ctx context.Context, req *pb.SetHashboardPoolsRequest) (string, error) {
	info, err := session.GetInfo(ctx)
	if err != nil || !info.AccountKey || info.AuthMethod != session.AuthMethodAPIKey || info.APIKeyDatabaseID <= 0 || req.AccountId == "" {
		return "", fleeterror.NewForbiddenError("hashboard pool submission requires a client account key")
	}
	requestID, err := uuid.Parse(req.RequestId)
	if err != nil || requestID == uuid.Nil {
		return "", fleeterror.NewInvalidArgumentError("request ID must be a nonzero UUID")
	}
	ids := slices.Clone(req.HashboardIds)
	slices.Sort(ids)
	if len(ids) < 1 || len(ids) > 500 {
		return "", fleeterror.NewInvalidArgumentError("select between 1 and 500 hashboards")
	}
	for i, id := range ids {
		if id <= 0 || i > 0 && ids[i-1] == id {
			return "", fleeterror.NewInvalidArgumentError("select unique hashboards")
		}
	}
	naming, err := portalWorkerNameOptions(req.WorkerName)
	if err != nil {
		return "", err
	}
	options := RevisionOptions{Name: "Portal " + requestID.String()}
	for _, pool := range req.Pools {
		if pool == nil {
			return "", fleeterror.NewInvalidArgumentError("pool is required")
		}
		password := pool.Password
		options.Slots = append(options.Slots, SlotOptions{URL: pool.Url, Username: pool.Username, Password: &password, WorkerTemplate: "{miner_name}"})
	}
	options, err = Validate(options)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(struct {
		Boards     []int64
		Pools      []SlotOptions
		WorkerName *pb.HashboardWorkerName `json:",omitempty"`
	}{ids, options.Slots, req.WorkerName})
	if err != nil {
		return "", fleeterror.NewInternalError("encode pool submission")
	}
	mac := hmac.New(sha256.New, s.repository.secrets.SigningKey("portal-pool-request-v1"))
	_, _ = mac.Write(payload)
	fingerprint := mac.Sum(nil)
	ctx = WithPortalEquipment(ctx)
	// Replay precedes readiness I/O: a completed request remains replayable when
	// hardware is offline. Live account/key permissions are still checked.
	replay, err := withAuthority(ctx, s, req.AccountId, Manage, func(q sqlc.Querier, p Principal) (string, error) {
		return s.portalReplay(ctx, q, p, requestID, fingerprint)
	})
	if err != nil || replay != "" {
		return replay, err
	}
	selectTargets := func(q sqlc.Querier, p Principal) ([]AssignmentTarget, error) {
		rows, err := resolveBoards(ctx, q, p, BoardSelection{HashboardIDs: ids}, true)
		if err != nil {
			return nil, err
		}
		targets := make([]AssignmentTarget, len(rows))
		for i, row := range rows {
			targets[i] = AssignmentTarget{Kind: TargetInstallation, ID: row.InstallationID, DeviceID: row.DeviceID}
		}
		return targets, nil
	}
	if err := s.refreshReadiness(ctx, req.AccountId, Manage, selectTargets); err != nil {
		return "", err
	}
	return withAuthority(ctx, s, req.AccountId, Manage, func(q sqlc.Querier, p Principal) (string, error) {
		if _, err := q.LockPoolConfigurationImportOrganization(ctx, p.Scope.OrganizationID); err != nil {
			return "", err
		}
		replay, err := s.portalReplay(ctx, q, p, requestID, fingerprint)
		if err != nil || replay != "" {
			return replay, err
		}
		targets, err := selectTargets(q, p)
		if err != nil {
			return "", err
		}
		config, err := s.repository.create(ctx, q, p.Scope, options, true)
		if err != nil {
			return "", err
		}
		if naming != nil {
			if err := s.savePortalWorkerNames(ctx, q, p, targets, config.Slots, *naming); err != nil {
				return "", err
			}
		}
		review, err := s.repository.ReviewAssignment(ctx, q, p.Scope, p.ActorID, config.ID, config.Version, targets, s.equipment)
		if err != nil {
			return "", err
		}
		saved, err := s.repository.ConfirmReview(ctx, q, p.Scope, p.ActorID, review.ID, s.equipment, nil)
		if err != nil {
			return "", err
		}
		if saved.Operation == nil {
			return "", fleeterror.NewInternalError("pool submission did not create work")
		}
		id := saved.Operation.ID
		if err := q.SavePortalPoolRequest(ctx, sqlc.SavePortalPoolRequestParams{OrganizationID: p.Scope.OrganizationID, AccountID: p.Scope.AccountID, RequestID: requestID, RequestMac: fingerprint, OperationID: id}); err != nil {
			return "", err
		}
		if err := configurationAudit(ctx, q, p, EventApply, config.ID, config.RevisionID); err != nil {
			return "", err
		}
		return id, nil
	})
}

// This runs only inside the authorized portal submission transaction. Lock and
// authorize the entire selection before changing any equipment metadata. The
// ordinary assignment review then validates and freezes the final pool/name pair.
func (s *Service) savePortalWorkerNames(ctx context.Context, q sqlc.Querier, p Principal, targets []AssignmentTarget, slots []Endpoint, naming WorkerNameOptions) error {
	// The old suffix does not belong to the proposed configuration. Validate
	// destinations and ownership now, and render with the new names below.
	admissionSlots := slices.Clone(slots)
	for i := range admissionSlots {
		admissionSlots[i].WorkerTemplate = ""
	}
	if _, err := reviewTargets(ctx, q, p.Scope, p.ActorID, targets, admissionSlots, s.equipment); err != nil {
		return err
	}
	ids := make([]int64, len(targets))
	for i, target := range targets {
		ids[i] = target.ID
	}
	boards, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: p.Scope.OrganizationID, InstallationIds: ids})
	if err != nil {
		return err
	}
	if len(boards) != len(targets) {
		return staleAssignment()
	}
	for _, board := range boards {
		name, err := naming.Name(board.MacAddress)
		if err != nil {
			return err
		}
		assignment, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: p.Scope.OrganizationID, TargetKind: TargetInstallation, TargetID: board.InstallationID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			if _, err := q.ClearInheritedPoolWorkerName(ctx, sqlc.ClearInheritedPoolWorkerNameParams{OrganizationID: p.Scope.OrganizationID, TargetKind: TargetInstallation, TargetID: board.InstallationID, Version: assignment.Version}); err != nil {
				return err
			}
		}
		n, err := q.UpdateHashboardWorkerName(ctx, sqlc.UpdateHashboardWorkerNameParams{OrgID: p.Scope.OrganizationID, HashboardID: board.HashboardID, WorkerName: name, WorkerNameMode: naming.mode()})
		if err := targetMutationResult(n, err); err != nil {
			return err
		}
	}
	return nil
}

// Validate at the service boundary as well as the RPC boundary.
func portalWorkerNameOptions(choice *pb.HashboardWorkerName) (*WorkerNameOptions, error) {
	if choice == nil {
		return nil, nil
	}
	options := &WorkerNameOptions{}
	switch choice.Mode {
	case "custom":
		if choice.Name == "" || !validWorkerName(choice.Name) {
			return nil, fleeterror.NewInvalidArgumentError("invalid custom worker name")
		}
		options.Custom = choice.Name
	case workerNameMACAddress, "none":
		if choice.Name != "" {
			return nil, fleeterror.NewInvalidArgumentError("only custom worker naming accepts a name")
		}
		options.MACAddress = choice.Mode == workerNameMACAddress
	default:
		return nil, fleeterror.NewInvalidArgumentError("select custom, mac_address, or none worker naming")
	}
	return options, nil
}

func (s *Service) portalReplay(ctx context.Context, q sqlc.Querier, p Principal, id uuid.UUID, mac []byte) (string, error) {
	row, err := q.GetPortalPoolRequest(ctx, sqlc.GetPortalPoolRequestParams{OrganizationID: p.Scope.OrganizationID, AccountID: p.Scope.AccountID, RequestID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	visible, err := s.authority.PoolEquipmentVisibility(ctx, q, p)
	if err != nil {
		return "", err
	}
	sites, err := q.ListPoolConfigurationOperationSites(ctx, sqlc.ListPoolConfigurationOperationSitesParams{OrganizationID: p.Scope.OrganizationID, OperationID: row.OperationID})
	if err != nil {
		return "", err
	}
	for _, site := range sites {
		if !visible(site) {
			return "", fleeterror.NewForbiddenError("equipment access denied")
		}
	}
	if !hmac.Equal(mac, row.RequestMac) {
		return "", fleeterror.NewAlreadyExistsError("request ID already has different pool settings or boards")
	}
	return row.OperationID, nil
}

// ReadbackFreshness is shared by the Fleet projection and the portal endpoint.
const ReadbackFreshness = 3 * time.Minute
const (
	checkUnavailable = "check_unavailable"
	stateApplying    = "applying"
	stateVerified    = "verified"
	stateUnverified  = "applied_unverified"
	stateUnavailable = "unavailable"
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
			board := assignments.readbacks.boards[a.InstallationID]
			if board.WorkerNameSet {
				status.WorkerName = &pb.HashboardWorkerName{Mode: board.WorkerNameMode}
				if board.WorkerNameMode == "custom" {
					status.WorkerName.Name = board.WorkerName
				}
			}
			if runtime, ok := assignments.readbacks.runtimes[a.DeviceID]; ok {
				resolver, ok := s.equipment.(WorkerInputResolver)
				if !ok {
					return nil, fleeterror.NewInternalError("worker naming is unavailable")
				}
				_, name, err := resolver.WorkerInputs(ctx, q, p.Scope, AssignmentTarget{Kind: TargetInstallation, ID: a.InstallationID, DeviceID: a.DeviceID}, runtime)
				if err != nil {
					return nil, err
				}
				status.EffectiveWorkerName = &name
			}
			evidence, assignment, err := boardReadback(ctx, q, p.Scope, a)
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
				status.Stale = evidence.CheckedAt.Before(a.UpdatedAt) || !evidence.ObservedAt.Valid || time.Since(evidence.ObservedAt.Time) > ReadbackFreshness || evidence.ResultCode == checkUnavailable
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
			a.State, a.ResultCode = stateUnavailable, checkUnavailable
			continue
		}
		a.State, a.ResultCode, a.UpdatedAt = evidence.State, evidence.ResultCode, evidence.CheckedAt
	}
	return nil
}
