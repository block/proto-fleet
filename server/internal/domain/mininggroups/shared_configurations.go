package mininggroups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"connectrpc.com/authn"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
)

func (s *Service) WithPoolConfigurations(repository *poolconfigurations.Repository, reviewer *poolapplications.Reviewer) *Service {
	s.sharedRepository = repository
	s.sharedReviewer = reviewer
	return s
}

// ExecutePoolConfiguration hands off all current targets on one controller in
// one transaction. Claims, encrypted snapshots and the physical workflow journal
// commit together, so a crash cannot leave partially admitted board work.
func (s *Service) ExecutePoolConfiguration(ctx context.Context, orgID int64, operationID string, deviceID int64) error {
	rows, err := s.queries.ListPoolGroupWork(ctx, sqlc.ListPoolGroupWorkParams{OrganizationID: orgID, OperationID: operationID, DeviceID: deviceID})
	if err != nil || len(rows) == 0 {
		return err
	}
	if s.sharedRepository == nil || s.sharedReviewer == nil {
		return fleeterror.NewInternalError("shared board applications are unavailable")
	}
	first, err := s.queries.GetPoolConfigurationWork(ctx, sqlc.GetPoolConfigurationWorkParams{OrganizationID: orgID, OperationID: operationID, TargetKind: poolconfigurations.TargetHashboard, TargetID: rows[0].TargetID})
	if err != nil {
		return err
	}
	if first.LifecycleID.Valid {
		ctx = poolconfigurations.WithLifecycleTransition(ctx, first.LifecycleID.UUID)
	}
	scope := poolconfigurations.Scope{OrganizationID: orgID, AccountID: first.AccountID.Int64}
	ctx, err = poolActorContext(ctx, orgID, first.ActorID, first.ExternalAccountID)
	if err != nil {
		return err
	}
	// An existing controller workflow retains exclusive admission; leave later
	// requests pending until it settles instead of turning contention into failure.
	state, err := s.queries.GetMiningGroupState(ctx, sqlc.GetMiningGroupStateParams{OrganizationID: orgID, DeviceID: deviceID})
	if err != nil {
		return err
	}
	if active(state.Status) {
		return nil
	}
	// Admission checks durable authority and binding only. Reconciliation owns
	// the fresh controller observation before planning any hardware mutation.
	err = s.writes.BeginBoardPoolWorkflow(ctx, orgID, deviceID, func(ctx context.Context, q sqlc.Querier, attempt uuid.UUID, epoch int64) error {
		current, err := q.ListPoolGroupWork(ctx, sqlc.ListPoolGroupWorkParams{OrganizationID: orgID, OperationID: operationID, DeviceID: deviceID})
		if err != nil {
			return err
		}
		if len(current) == 0 {
			return errReplay
		}
		targets := make([]poolconfigurations.AssignmentTarget, len(current))
		works := make([]sqlc.GetPoolConfigurationWorkRow, len(current))
		for i, row := range current {
			targets[i] = poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetHashboard, ID: row.TargetID, DeviceID: deviceID}
			works[i], err = q.GetPoolConfigurationWork(ctx, sqlc.GetPoolConfigurationWorkParams{OrganizationID: orgID, OperationID: operationID, TargetKind: targets[i].Kind, TargetID: targets[i].ID})
			if err != nil {
				return err
			}
		}
		slots, err := poolconfigurations.DecodeSlots(first.Slots)
		if err != nil {
			return err
		}
		endpoints := make([]poolconfigurations.Endpoint, len(slots))
		for i, slot := range slots {
			endpoints[i] = poolconfigurations.Endpoint{ID: slot.ID, URL: slot.URL, Username: slot.Username, WorkerTemplate: slot.WorkerTemplate, HasPassword: slot.HasPassword}
		}
		approvals, err := s.sharedReviewer.ReviewBindings(ctx, q, scope, first.ActorID, targets, endpoints)
		if err != nil {
			return err
		}
		snapshotIDs := make([]string, len(approvals))
		createdSnapshots := make(map[string]bool, len(approvals))
		for i, approval := range approvals {
			if approval.Binding != works[i].ReviewedBinding {
				return fleeterror.NewFailedPreconditionError("reviewed board binding changed")
			}
			var rendered poolapplications.Binding
			if err := decode([]byte(approval.Binding), &rendered); err != nil {
				return err
			}
			if len(rendered.Usernames) != len(slots) {
				return fleeterror.NewFailedPreconditionError("reviewed pool rendering is unavailable")
			}
			key, err := encode([]any{deviceID, first.RevisionID, rendered.Usernames})
			if err != nil {
				return err
			}
			snapshotIDs[i] = uuid.NewSHA1(uuid.NameSpaceOID, key).String()
			if createdSnapshots[snapshotIDs[i]] {
				continue
			}
			createdSnapshots[snapshotIDs[i]] = true
			renderedSlots := slices.Clone(slots)
			for j := range renderedSlots {
				renderedSlots[j].Username = rendered.Usernames[j]
				renderedSlots[j].WorkerTemplate = ""
			}
			encoded, err := encode(renderedSlots)
			if err != nil {
				return err
			}
			if err := q.CreatePoolGroupSnapshot(ctx, sqlc.CreatePoolGroupSnapshotParams{SnapshotID: snapshotIDs[i], OrganizationID: orgID, DeviceID: deviceID, ConfigurationID: first.ConfigurationID, RevisionID: first.RevisionID, Slots: encoded}); err != nil {
				return err
			}
		}
		boards := make([]int64, len(targets))
		for i, target := range targets {
			claimed, err := s.sharedRepository.ClaimTarget(ctx, q, scope, operationID, target)
			if err != nil {
				return err
			}
			n, err := q.LinkPoolConfigurationAttempt(ctx, sqlc.LinkPoolConfigurationAttemptParams{OrganizationID: orgID, OperationID: operationID, TargetKind: target.Kind, TargetID: target.ID, Attempt: claimed, AttemptID: uuid.NullUUID{UUID: attempt, Valid: true}})
			if err != nil {
				return err
			}
			if n != 1 {
				return fleeterror.NewFailedPreconditionError("board application changed")
			}
			n, err = q.LinkPoolGroupSnapshot(ctx, sqlc.LinkPoolGroupSnapshotParams{OrganizationID: orgID, OperationID: operationID, TargetID: target.ID, Attempts: claimed, GroupSnapshotID: sql.NullString{String: snapshotIDs[i], Valid: true}})
			if err != nil {
				return err
			}
			if n != 1 {
				return fleeterror.NewFailedPreconditionError("board snapshot changed")
			}
			var binding poolapplications.Binding
			if err := decode([]byte(works[i].ReviewedBinding), &binding); err != nil {
				return err
			}
			boards[i] = binding.Board.HashboardID
		}
		hashboardIDs := make([]int64, len(targets))
		for i, target := range targets {
			hashboardIDs[i] = target.ID
		}
		cutover, err := q.HasPoolConfigurationCutover(ctx, orgID)
		if err != nil {
			return err
		}
		if !cutover {
			if err := q.DeleteReplacedLegacyPoolIntents(ctx, sqlc.DeleteReplacedLegacyPoolIntentsParams{OrganizationID: orgID, HashboardIds: hashboardIDs}); err != nil {
				return err
			}
		}
		row, err := q.LockMiningGroupState(ctx, sqlc.LockMiningGroupStateParams{OrganizationID: orgID, DeviceID: deviceID})
		if err != nil {
			return err
		}
		if active(row.Status) {
			return fleeterror.NewFailedPreconditionError("a mining group change is already pending")
		}
		row.OperationID = uuid.NullUUID{UUID: uuid.New(), Valid: true}
		row.AttemptID = uuid.NullUUID{UUID: attempt, Valid: true}
		row.ActorID = sql.NullInt64{Int64: first.ActorID, Valid: first.ActorID > 0}
		row.OperationKind = "pools"
		row.WriteEpoch = epoch
		row.Status = "pending"
		row.Message = messageWaitingToApply
		row.Step = pqtype.NullRawMessage{}
		row.StepKey = uuid.NullUUID{}
		row.ControllerOperationID = ""
		row.Revision++
		row.RetryCount = 0
		row.TransferFailureCount = 0
		row.NextReconcileAt = time.Now().UTC()
		device, err := q.GetPoolEquipmentDevice(ctx, sqlc.GetPoolEquipmentDeviceParams{OrgID: orgID, ID: deviceID})
		if err != nil {
			return err
		}
		if err := recordAcceptedActivity(ctx, q, row, device.DeviceIdentifier, device.SiteID, first.RevisionID, boards); err != nil {
			return err
		}
		return save(ctx, q, row)
	})
	return s.finishPoolConfigurationAdmission(ctx, scope, operationID, rows, err)
}

// Transient preparation failures leave work pending. Only explicit admission
// rejections become terminal, so reconnecting does not require a new request.
func (s *Service) finishPoolConfigurationAdmission(ctx context.Context, scope poolconfigurations.Scope, operationID string, rows []sqlc.ListPoolGroupWorkRow, err error) error {
	if errors.Is(err, errReplay) {
		return nil
	}
	if err == nil {
		return nil
	}
	// Conflicting queued or unresolved writes can settle without invalidating
	// this request. Leave it pending for a fresh admission check on the next pass.
	if devicewrite.IsMutationConflict(err) {
		return err
	}
	if !fleeterror.IsFailedPreconditionError(err) && !fleeterror.IsForbiddenError(err) {
		return err
	}
	// Admission was rejected before any firmware change was dispatched.
	// Preserve the durable failure so the UI can offer a fresh reviewed retry.
	return db.WithTransactionNoResult(ctx, s.conn, func(q sqlc.Querier) error {
		for _, row := range rows {
			target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetHashboard, ID: row.TargetID, DeviceID: row.DeviceID}
			attempt, claimErr := s.sharedRepository.ClaimTarget(ctx, q, scope, operationID, target)
			if fleeterror.IsFailedPreconditionError(claimErr) {
				continue
			}
			if claimErr != nil {
				return claimErr
			}
			if err := s.sharedRepository.FinishTarget(ctx, q, scope, operationID, target, attempt, "failed", "rejected"); err != nil {
				return err
			}
		}
		return nil
	})
}

func poolActorContext(ctx context.Context, orgID, actorID int64, accountID string) (context.Context, error) {
	ctx = authn.SetInfo(ctx, &session.Info{UserID: actorID, OrganizationID: orgID, AuthMethod: session.AuthMethodSession})
	if accountID != "" {
		return hostedaccounts.WithRequestAccountID(ctx, accountID)
	}
	return ctx, nil
}

// groupCredentials reads immutable execution material. The legacy reader exists
// only for retained pre-cutover controller bindings, never for new assignments.
func (s *Service) groupCredentials(ctx context.Context, q sqlc.Querier, orgID, deviceID int64, id string) ([]sdk.MiningGroupPoolInput, error) {
	if poolconfigurations.IsClearedPoolIntent(id) {
		return nil, nil
	}
	snapshot, err := q.GetPoolGroupSnapshot(ctx, sqlc.GetPoolGroupSnapshotParams{OrganizationID: orgID, DeviceID: deviceID, SnapshotID: id})
	if errors.Is(err, sql.ErrNoRows) {
		cutover, gateErr := q.HasPoolConfigurationCutover(ctx, orgID)
		if gateErr != nil {
			return nil, gateErr
		}
		if !cutover {
			return s.pools.HostGroupCredentials(ctx, q, orgID, id)
		}
	}
	if err != nil {
		return nil, err
	}
	slots, err := poolconfigurations.DecodeSlots(snapshot.Slots)
	if err != nil {
		return nil, err
	}
	pools := make([]sdk.MiningGroupPoolInput, len(slots))
	for i, slot := range slots {
		password, err := s.secrets.Decrypt(slot.PasswordCiphertext)
		if err != nil {
			return nil, err
		}
		pools[i] = sdk.MiningGroupPoolInput{URL: slot.URL, Username: slot.Username, Password: string(password)}
	}
	request := sdk.MiningGroupRequest{Action: "replace_pools", GroupID: "validation", Revision: 1, Key: "validation", Pools: pools}
	return pools, request.Validate()
}

// Every new mutation rechecks the initiating user's current account authority,
// ownership and exact physical installation. Receipt polling stays read-only.
func (s *Service) authorizeSharedWorkflow(ctx context.Context, q sqlc.Querier, row sqlc.ContainerMiningGroupState) (bool, error) {
	targets, err := q.ListPoolGroupAttemptTargets(ctx, sqlc.ListPoolGroupAttemptTargetsParams{OrganizationID: row.OrganizationID, PhysicalAttemptID: row.AttemptID})
	if err != nil {
		return false, err
	}
	if len(targets) == 0 {
		return s.authorizeRemovalWorkflow(ctx, q, row, nil)
	}
	for _, target := range targets {
		work, err := q.GetPoolConfigurationWork(ctx, sqlc.GetPoolConfigurationWorkParams{OrganizationID: row.OrganizationID, OperationID: target.OperationID, TargetKind: target.TargetKind, TargetID: target.TargetID})
		if errors.Is(err, sql.ErrNoRows) || (err == nil && work.State != statusApplying) {
			return true, newWorkflowChangedError("Board assignment changed. Review the boards again.")
		}
		if err != nil {
			return true, err
		}
		lifecycleCtx := ctx
		if work.LifecycleID.Valid {
			lifecycleCtx = poolconfigurations.WithLifecycleTransition(ctx, work.LifecycleID.UUID)
		}
		actorCtx, err := poolActorContext(lifecycleCtx, row.OrganizationID, target.ActorID, target.ExternalAccountID)
		if err != nil {
			return true, err
		}
		scope := poolconfigurations.Scope{OrganizationID: row.OrganizationID, AccountID: target.AccountID.Int64}
		selected := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetHashboard, ID: target.TargetID, DeviceID: row.DeviceID}
		ownership, err := s.authorizeWorkflowBoard(actorCtx, q, scope, target.ActorID, selected)
		if err != nil {
			return true, err
		}
		var saved poolapplications.Binding
		if err := json.Unmarshal([]byte(target.ReviewedBinding), &saved); err != nil {
			return true, fmt.Errorf("decode reviewed board binding: %w", err)
		}
		if saved.Ownership != ownership {
			return true, newWorkflowChangedError("Equipment ownership changed. Review the boards again.")
		}
		runtime, err := q.GetPoolConfigurationRuntime(ctx, sqlc.GetPoolConfigurationRuntimeParams{OrgID: row.OrganizationID, ID: row.DeviceID})
		if err != nil {
			return true, err
		}
		if !reflect.DeepEqual(runtime, saved.Device) {
			return true, newWorkflowChangedError("Device settings changed. Review the boards again.")
		}
		boards, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: row.OrganizationID, HashboardIds: []int64{target.TargetID}})
		if err != nil {
			return true, err
		}
		if saved.Board == nil {
			return true, fmt.Errorf("missing reviewed board binding")
		}
		if len(boards) == 0 {
			return true, boardUnavailable(ctx, q, row.DeviceID, target.TargetID)
		}
		if len(boards) != 1 || boards[0].MacAddress != saved.Board.MAC || boards[0].DeviceID != row.DeviceID || boards[0].WorkerName != saved.Board.WorkerName || boards[0].WorkerNameSet != saved.Board.WorkerNameSet || boards[0].WorkerNameMode != saved.Board.WorkerNameMode || boards[0].InheritedWorkerName != saved.Board.InheritedWorkerName {
			return true, newWorkflowChangedError("Board installation or worker settings changed. Review the boards again.")
		}
	}
	return true, nil
}

func (s *Service) sharedIntents(ctx context.Context, q sqlc.Querier, row sqlc.ContainerMiningGroupState, affected []string) (map[string]string, error) {
	intents, err := q.ListPoolGroupIntents(ctx, sqlc.ListPoolGroupIntentsParams{OrganizationID: row.OrganizationID, DeviceID: row.DeviceID})
	if err != nil {
		return nil, err
	}
	requiredBoards := []poolconfigurations.AssignmentTarget{}
	desired := map[string]string{}
	pending, err := q.ListActivationPoolBoardIntents(ctx, sqlc.ListActivationPoolBoardIntentsParams{OrganizationID: row.OrganizationID, DeviceID: row.DeviceID})
	if err != nil {
		return nil, err
	}
	for _, intent := range pending {
		for _, mac := range affected {
			if mac == intent.MacAddress {
				return nil, newInventoryStaleError("Pool changes cannot affect a board waiting for placement recovery.")
			}
		}
		desired[intent.MacAddress] = intent.SnapshotID
	}
	if len(intents) == 0 {
		return desired, nil
	}
	hashboards := make([]int64, len(intents))
	for i, intent := range intents {
		hashboards[i] = intent.HashboardID
	}
	boards, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: row.OrganizationID, HashboardIds: hashboards})
	if err != nil {
		return nil, err
	}
	byBoard := make(map[int64]sqlc.ListPoolSelectionBoardsRow, len(boards))
	for _, board := range boards {
		byBoard[board.HashboardID] = board
	}
	for _, intent := range intents {
		board, found := byBoard[intent.HashboardID]
		if !found {
			return nil, boardUnavailable(ctx, q, row.DeviceID, intent.HashboardID)
		}
		if board.DeviceID != row.DeviceID || board.MacAddress != intent.MacAddress {
			return nil, newWorkflowChangedError("Board moved. Review the boards again.")
		}
		required := intent.PhysicalAttemptID == row.AttemptID
		for _, mac := range affected {
			required = required || mac == intent.MacAddress
		}
		if required && !board.Ready {
			return nil, newInventoryStaleError("Board inventory is stale. Waiting for a fresh inventory.")
		}
		if required {
			requiredBoards = append(requiredBoards, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetHashboard, ID: intent.HashboardID, DeviceID: row.DeviceID})
		}
		if desired[intent.MacAddress] != "" {
			return nil, newWorkflowChangedError("Board identity is ambiguous. Review the boards again.")
		}
		desired[intent.MacAddress] = intent.GroupSnapshotID.String
	}
	return desired, s.authorizeWorkflowBoards(ctx, q, row, requiredBoards)
}

// A controller plan can touch previously configured boards as well as its new
// selection. Shared operations must authorize those affected boards even when
// their retained intent came from the legacy configuration model.
func (s *Service) authorizeWorkflowBoards(ctx context.Context, q sqlc.Querier, row sqlc.ContainerMiningGroupState, boards []poolconfigurations.AssignmentTarget) error {
	if len(boards) == 0 {
		return nil
	}
	authority, err := q.ListPoolGroupAttemptTargets(ctx, sqlc.ListPoolGroupAttemptTargetsParams{OrganizationID: row.OrganizationID, PhysicalAttemptID: row.AttemptID})
	if err != nil {
		return err
	}
	if len(authority) == 0 {
		_, err := s.authorizeRemovalWorkflow(ctx, q, row, boards)
		return err
	}
	actor := authority[0]
	work, err := q.GetPoolConfigurationWork(ctx, sqlc.GetPoolConfigurationWorkParams{OrganizationID: row.OrganizationID, OperationID: actor.OperationID, TargetKind: actor.TargetKind, TargetID: actor.TargetID})
	if errors.Is(err, sql.ErrNoRows) {
		return newWorkflowChangedError("Board assignment changed. Review the boards again.")
	}
	if err != nil {
		return err
	}
	if work.LifecycleID.Valid {
		ctx = poolconfigurations.WithLifecycleTransition(ctx, work.LifecycleID.UUID)
	}
	actorCtx, err := poolActorContext(ctx, row.OrganizationID, actor.ActorID, actor.ExternalAccountID)
	if err != nil {
		return err
	}
	for _, board := range boards {
		if _, err := s.authorizeWorkflowBoard(actorCtx, q, poolconfigurations.Scope{OrganizationID: row.OrganizationID, AccountID: actor.AccountID.Int64}, actor.ActorID, board); err != nil {
			return err
		}
	}
	return nil
}

// A board removed from the controller keeps its assignment, but the workflow
// cannot write it. End the workflow instead of waiting for the board to return.
func boardUnavailable(ctx context.Context, q sqlc.Querier, deviceID, hashboardID int64) error {
	installed, err := q.IsHashboardInstalledOnDevice(ctx, sqlc.IsHashboardInstalledOnDeviceParams{HashboardID: hashboardID, DeviceID: deviceID})
	if err != nil {
		return err
	}
	if !installed {
		return newWorkflowChangedError("A board was removed from the controller. Its assignment was kept; submit a new request when the board is installed again.")
	}
	return newInventoryStaleError("Board inventory is unavailable or stale. Waiting for a fresh inventory.")
}

func (s *Service) authorizeWorkflowBoard(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, actorID int64, target poolconfigurations.AssignmentTarget) (string, error) {
	ownership, err := s.pools.AuthorizePoolEquipment(ctx, q, scope, actorID, target)
	if err == nil || (!fleeterror.IsForbiddenError(err) && !fleeterror.IsFailedPreconditionError(err)) {
		return ownership, err
	}
	// Equipment authorization also rejects incomplete inventory. Diagnose that
	// case before treating its rejection as a lasting authority change.
	boards, inventoryErr := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: scope.OrganizationID, HashboardIds: []int64{target.ID}})
	if inventoryErr != nil {
		return "", inventoryErr
	}
	if len(boards) == 0 {
		return "", boardUnavailable(ctx, q, target.DeviceID, target.ID)
	}
	if len(boards) != 1 || !boards[0].Ready {
		return "", newInventoryStaleError("Board inventory is unavailable or stale. Waiting for a fresh inventory.")
	}
	owners, inventoryErr := q.ListPoolEquipmentModuleOwners(ctx, sqlc.ListPoolEquipmentModuleOwnersParams{OrgID: scope.OrganizationID, ID: target.DeviceID})
	if inventoryErr != nil {
		return "", inventoryErr
	}
	moduleReady := false
	for _, owner := range owners {
		if owner.AssetID != boards[0].ModuleID {
			continue
		}
		if owner.HashboardID == 0 || owner.AccountID < 0 {
			return "", newInventoryStaleError("Module inventory is incomplete. Waiting for a fresh inventory.")
		}
		moduleReady = true
	}
	if !moduleReady {
		return "", newInventoryStaleError("Module inventory is incomplete or stale. Waiting for a fresh inventory.")
	}
	return "", err
}

func (s *Service) authorizeAffectedWorkflowBoards(ctx context.Context, q sqlc.Querier, row sqlc.ContainerMiningGroupState, affected []string) error {
	if len(affected) == 0 {
		return nil
	}
	authority, err := q.ListPoolGroupAttemptTargets(ctx, sqlc.ListPoolGroupAttemptTargetsParams{OrganizationID: row.OrganizationID, PhysicalAttemptID: row.AttemptID})
	if err != nil {
		return err
	}
	if len(authority) == 0 {
		removal, err := s.authorizeRemovalWorkflow(ctx, q, row, nil)
		if err != nil || !removal {
			return err
		}
	}
	boards, err := q.ListPoolAffectedBoards(ctx, sqlc.ListPoolAffectedBoardsParams{OrgID: row.OrganizationID, ID: row.DeviceID, MacAddresses: affected})
	if err != nil {
		return err
	}
	found := map[string]bool{}
	targets := make([]poolconfigurations.AssignmentTarget, len(boards))
	for i, board := range boards {
		if found[board.MacAddress] {
			return newWorkflowChangedError("Board identity is ambiguous. Review the boards again.")
		}
		found[board.MacAddress] = true
		targets[i] = poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetHashboard, ID: board.HashboardID, DeviceID: row.DeviceID}
	}
	for _, mac := range affected {
		if !found[mac] {
			return newInventoryStaleError("Board inventory is unavailable or stale. Waiting for a fresh inventory.")
		}
	}
	return s.authorizeWorkflowBoards(ctx, q, row, targets)
}
