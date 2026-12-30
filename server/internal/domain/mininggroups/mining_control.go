package mininggroups

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
)

const operationMining = "mining"

// The capture contains identities and revisions, never pool credentials.
type miningCapture struct {
	Group  sdk.MiningGroup                   `json:"group"`
	Boards []sqlc.ListDefaultReturnBoardsRow `json:"boards"`
	Mining bool                              `json:"mining"`
	Site   sql.NullInt64                     `json:"site"`
}
type MiningReview struct {
	Identifier string
	Capture    miningCapture
	Token      string
	BoardNames map[int64]string
}

func miningPermission(mining bool) string {
	if mining {
		return authz.PermMinerStartMining
	}
	return authz.PermMinerStopMining
}
func selectedMiningGroups(observed sdk.MiningGroupResult, macs []string) ([]sdk.MiningGroup, error) {
	if !observed.Supported || !observed.Enabled || observed.Suspended || observed.Pending {
		return nil, fleeterror.NewFailedPreconditionError("Wait for mining group changes to finish and refresh the container.")
	}
	membership := map[string]string{}
	selected := map[string]bool{}
	for _, g := range observed.Groups {
		for _, mac := range g.MACs {
			if _, ok := membership[mac]; ok {
				return nil, fleeterror.NewFailedPreconditionError("Controller reports conflicting hashboard membership.")
			}
			membership[mac] = g.ID
		}
	}
	for _, mac := range macs {
		id, ok := membership[mac]
		if !ok || mac == "" {
			return nil, fleeterror.NewFailedPreconditionError("Hashboard membership changed. Refresh and review again.")
		}
		selected[id] = true
	}
	var groups []sdk.MiningGroup
	for _, g := range observed.Groups {
		if selected[g.ID] {
			groups = append(groups, sdk.MiningGroup{ID: g.ID, Revision: g.Revision, Mining: g.Mining, MACs: slices.Clone(g.MACs)})
		}
	}
	slices.SortFunc(groups, func(a, b sdk.MiningGroup) int { return cmp.Compare(a.ID, b.ID) })
	for i := range groups {
		slices.Sort(groups[i].MACs)
	}
	return groups, nil
}

func (s *Service) ReviewMining(ctx context.Context, modules, ids []int64, mining bool) ([]MiningReview, error) {
	info, err := OperatorPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	if (len(modules) == 0) == (len(ids) == 0) {
		return nil, fleeterror.NewInvalidArgumentError("Select modules or hashboards.")
	}
	if len(modules) > 0 {
		rows, err := s.queries.ListPoolSelectionModules(ctx, sqlc.ListPoolSelectionModulesParams{OrgID: info.OrganizationID, ModuleIds: modules})
		if err != nil {
			return nil, err
		}
		if len(rows) != len(modules) {
			return nil, fleeterror.NewFailedPreconditionError("Selected modules are unavailable.")
		}
		for _, row := range rows {
			if !row.IdentityConfirmed || !row.Ready {
				return nil, fleeterror.NewFailedPreconditionError("Refresh the selected modules before changing mining.")
			}
		}
	}
	boards, err := s.queries.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: info.OrganizationID, ModuleIds: modules, HashboardIds: ids})
	if err != nil {
		return nil, err
	}
	if len(boards) == 0 || (len(ids) > 0 && len(boards) != len(ids)) {
		return nil, fleeterror.NewFailedPreconditionError("Selected hashboards are unavailable.")
	}
	selections := map[string][]string{}
	for _, board := range boards {
		if !board.Ready {
			return nil, fleeterror.NewFailedPreconditionError("Refresh the hashboard inventory before changing mining.")
		}
		selections[board.DeviceIdentifier] = append(selections[board.DeviceIdentifier], board.MacAddress)
	}
	identifiers := make([]string, 0, len(selections))
	for identifier := range selections {
		identifiers = append(identifiers, identifier)
	}
	slices.Sort(identifiers)
	var reviews []MiningReview
	for _, identifier := range identifiers {
		state, err := s.GetState(ctx, identifier)
		if err != nil {
			return nil, err
		}
		if !currentDefaultReturnObservation(state) || active(state.Record.Status) {
			return nil, fleeterror.NewFailedPreconditionError("Wait for pending changes and refresh the container.")
		}
		groups, err := selectedMiningGroups(state.Observed, selections[identifier])
		if err != nil {
			return nil, err
		}
		for _, group := range groups {
			review, err := s.reviewMiningGroup(ctx, s.queries, info.UserID, state.Record, group, mining)
			if err != nil {
				return nil, err
			}
			names, err := s.queries.ListDefaultReturnBoardNames(ctx, sqlc.ListDefaultReturnBoardNamesParams{OrganizationID: info.OrganizationID, HashboardIds: miningBoardIDs(review.Capture.Boards)})
			if err != nil {
				return nil, err
			}
			review.BoardNames = map[int64]string{}
			for _, name := range names {
				review.BoardNames[name.HashboardID] = name.Name
			}
			reviews = append(reviews, review)
		}
	}
	return reviews, nil
}
func miningBoardIDs(boards []sqlc.ListDefaultReturnBoardsRow) []int64 {
	ids := make([]int64, len(boards))
	for i, b := range boards {
		ids[i] = b.HashboardID
	}
	return ids
}
func (s *Service) reviewMiningGroup(ctx context.Context, q sqlc.Querier, userID int64, row sqlc.ContainerMiningGroupState, group sdk.MiningGroup, mining bool) (MiningReview, error) {
	target, err := q.GetPoolEquipmentDevice(ctx, sqlc.GetPoolEquipmentDeviceParams{OrgID: row.OrganizationID, ID: row.DeviceID})
	if err != nil {
		return MiningReview{}, err
	}
	if err := authorize(ctx, q, userID, row.OrganizationID, target.SiteID, miningPermission(mining)); err != nil {
		return MiningReview{}, err
	}
	if group.ID == "default" {
		action := "Sleep"
		if mining {
			action = "Wake"
		}
		return MiningReview{}, fleeterror.NewFailedPreconditionError("Choose " + action + " default mining group from the Fleet container menu.")
	}
	all, err := q.ListDefaultReturnBoards(ctx, sqlc.ListDefaultReturnBoardsParams{OrganizationID: row.OrganizationID, DeviceIdentifier: target.DeviceIdentifier})
	if err != nil {
		return MiningReview{}, err
	}
	review := MiningReview{Identifier: target.DeviceIdentifier, Capture: miningCapture{Group: group, Mining: mining, Site: target.SiteID}}
	seen := map[string]bool{}
	for _, board := range all {
		if slices.Contains(group.MACs, board.MacAddress) {
			if seen[board.MacAddress] {
				return review, fleeterror.NewFailedPreconditionError("Affected hashboard identities are ambiguous. Refresh the inventory.")
			}
			seen[board.MacAddress] = true
			if board.PendingPoolWork {
				return review, fleeterror.NewFailedPreconditionError("Wait for pending pool changes before changing mining.")
			}
			review.Capture.Boards = append(review.Capture.Boards, board)
		}
	}
	if len(review.Capture.Boards) != len(group.MACs) || len(group.MACs) == 0 {
		return review, fleeterror.NewFailedPreconditionError("Some affected hashboards are unavailable. Refresh the container inventory.")
	}
	ready, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: row.OrganizationID, HashboardIds: miningBoardIDs(review.Capture.Boards)})
	if err != nil {
		return review, err
	}
	if len(ready) != len(group.MACs) {
		return review, fleeterror.NewFailedPreconditionError("Affected hashboard installations changed. Review again.")
	}
	for _, board := range ready {
		if !board.Ready {
			return review, fleeterror.NewFailedPreconditionError("Refresh all affected hashboards before changing mining.")
		}
	}
	review.Token, err = digest([]any{row.OrganizationID, row.DeviceID, userID, review.Capture})
	return review, err
}

func (s *Service) SetMining(ctx context.Context, identifier, groupID, token, requestID string, ids []int64, mining bool) (uuid.UUID, error) {
	info, err := OperatorPrincipal(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	id, err := uuid.Parse(requestID)
	if err != nil || len(token) != 64 || len(ids) == 0 {
		return uuid.Nil, fleeterror.NewInvalidArgumentError("A reviewed selection and request ID are required.")
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	fingerprint, err := digest([]any{identifier, groupID, token, ids, mining})
	if err != nil {
		return uuid.Nil, err
	}
	target, err := s.ensure(ctx, info.OrganizationID, info.UserID, identifier)
	if err != nil {
		return uuid.Nil, err
	}
	replay := func(q sqlc.Querier) (bool, error) {
		prior, err := q.GetMiningGroupRequest(ctx, sqlc.GetMiningGroupRequestParams{OrganizationID: info.OrganizationID, RequestID: id})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if prior.DeviceID != target.ID || prior.Fingerprint != fingerprint {
			return false, fleeterror.NewInvalidArgumentError("Request ID already used for another change.")
		}
		return true, nil
	}
	if err := s.authorizePreflight(ctx, info.UserID, info.OrganizationID, target.SiteID, miningPermission(mining)); err != nil {
		return uuid.Nil, err
	}
	if done, err := replay(s.queries); done || err != nil {
		return id, err
	}
	// Refresh before admission. Dispatch repeats this check under the binding lock.
	if _, err := s.GetState(ctx, identifier); err != nil {
		return uuid.Nil, err
	}
	err = s.writes.BeginPoolWorkflow(ctx, info.OrganizationID, target.ID, func(ctx context.Context, q sqlc.Querier, attempt uuid.UUID, epoch int64) error {
		if done, err := replay(q); err != nil {
			return err
		} else if done {
			return errReplay
		}
		row, err := q.LockMiningGroupState(ctx, sqlc.LockMiningGroupStateParams{OrganizationID: info.OrganizationID, DeviceID: target.ID})
		if err != nil {
			return err
		}
		if active(row.Status) {
			return fleeterror.NewFailedPreconditionError("Wait for the pending container change.")
		}
		var observed sdk.MiningGroupResult
		if err := decode(row.Observed, &observed); err != nil {
			return err
		}
		var selected *sdk.MiningGroup
		for _, group := range observed.Groups {
			if group.ID == groupID {
				selected = &group
				break
			}
		}
		if selected == nil {
			return fleeterror.NewFailedPreconditionError("Mining group changed. Review again.")
		}
		groups, err := selectedMiningGroups(observed, selected.MACs)
		if err != nil {
			return err
		}
		if len(groups) != 1 || groups[0].ID != groupID {
			return fleeterror.NewFailedPreconditionError("Mining group membership changed. Review again.")
		}
		review, err := s.reviewMiningGroup(ctx, q, info.UserID, row, groups[0], mining)
		if err != nil {
			return err
		}
		if review.Token != token || !slices.Equal(miningBoardIDs(review.Capture.Boards), ids) {
			return fleeterror.NewFailedPreconditionError("Affected hashboards or mining settings changed. Review and confirm again.")
		}
		row.OperationID = uuid.NullUUID{UUID: id, Valid: true}
		row.AttemptID = uuid.NullUUID{UUID: attempt, Valid: true}
		row.ActorID = sql.NullInt64{Int64: info.UserID, Valid: true}
		row.OperationKind = operationMining
		row.Status = "pending"
		row.Message = "Mining change requested"
		row.WriteEpoch = epoch
		row.Revision++
		row.RetryCount = 0
		row.NextReconcileAt = time.Now().UTC()
		row.ControllerOperationID = ""
		action := "stop"
		if mining {
			action = "start"
		}
		key := uuid.New()
		request := sdk.MiningGroupRequest{Action: action, GroupID: groupID, Revision: selected.Revision, Key: key.String()}
		raw, err := encode(request)
		if err != nil {
			return err
		}
		ciphertext, err := s.secrets.Encrypt(raw)
		if err != nil {
			return err
		}
		journal, err := encode(savedStep{Ciphertext: ciphertext, AffectedMACs: selected.MACs, MiningReview: &review.Capture})
		if err != nil {
			return err
		}
		row.Step = pqtype.NullRawMessage{RawMessage: journal, Valid: true}
		row.StepKey = uuid.NullUUID{UUID: key, Valid: true}
		if err := q.RegisterMiningGroupStep(ctx, sqlc.RegisterMiningGroupStepParams{StepKey: key, AttemptID: attempt}); err != nil {
			return err
		}
		if err := q.RecordMiningGroupRequest(ctx, sqlc.RecordMiningGroupRequestParams{OrganizationID: row.OrganizationID, RequestID: id, DeviceID: row.DeviceID, Fingerprint: fingerprint}); err != nil {
			return err
		}
		if err := recordAcceptedActivity(ctx, q, row, identifier, target.SiteID, "", ids); err != nil {
			return err
		}
		return save(ctx, q, row)
	})
	if errors.Is(err, errReplay) {
		err = nil
	}
	return id, err
}

func (s *Service) reconcileMining(ctx context.Context, q sqlc.Querier, row sqlc.ContainerMiningGroupState) error {
	var step savedStep
	if err := decode(row.Step.RawMessage, &step); err != nil {
		return err
	}
	if step.MiningReview == nil {
		return fmt.Errorf("missing reviewed mining scope")
	}
	capture := step.MiningReview
	data, err := s.secrets.Decrypt(step.Ciphertext)
	if err != nil {
		return err
	}
	request, err := sdk.DecodeMiningGroupRequest(data)
	if err != nil {
		return err
	}
	if request.Key != row.StepKey.UUID.String() {
		return fmt.Errorf("mining request identity changed")
	}
	unsent, err := q.MiningGroupStepIsUnsent(ctx, sqlc.MiningGroupStepIsUnsentParams{StepKey: row.StepKey.UUID, AttemptID: row.AttemptID.UUID})
	if err != nil {
		return err
	}
	// Sent work is settled by observation, even if the original operator or
	// board installation no longer has authority to submit a new command.
	if !unsent {
		return s.pollMining(ctx, q, row, request, capture.Mining)
	}
	review, err := s.reviewMiningGroup(ctx, q, row.ActorID.Int64, row, capture.Group, capture.Mining)
	if err != nil {
		if fleeterror.IsForbiddenError(err) || fleeterror.IsFailedPreconditionError(err) || errors.Is(err, sql.ErrNoRows) {
			return s.finishMining(ctx, q, row, false, err.Error())
		}
		return err
	}
	if !reflect.DeepEqual(review.Capture, *capture) {
		return s.finishMining(ctx, q, row, false, "Affected hashboard ownership or installations changed. Review again.")
	}
	observed, err := s.call(ctx, row.DeviceID, sdk.MiningGroupRequest{Action: "observe"})
	if err != nil {
		return s.block(ctx, q, row, "Waiting for current mining group membership.")
	}
	groups, err := selectedMiningGroups(observed, capture.Group.MACs)
	if err != nil || len(groups) != 1 || !reflect.DeepEqual(groups[0], capture.Group) {
		return s.finishMining(ctx, q, row, false, "Mining group membership or settings changed. Review and confirm again.")
	}
	if capture.Group.Mining == capture.Mining {
		return s.finishMining(ctx, q, row, true, "The group already has the requested mining state. Check hashboard status for observed hashing.")
	}
	response, err := s.dispatchStep(ctx, row, request)
	if err != nil {
		return s.blockWithDiagnostic(ctx, q, row, "Controller has not confirmed the mining request: "+err.Error()+". Fleet will poll the controller for the requested state.", err)
	}
	if response.RevisionConflict {
		return s.finishMining(ctx, q, row, false, "Mining group changed. Review and confirm again.")
	}
	if response.Group == nil || response.Group.ID != request.GroupID || response.Group.Mining != capture.Mining {
		return s.block(ctx, q, row, "Waiting for the controller to confirm the requested mining state.")
	}
	message := "Stop requested for all affected hashboards."
	if capture.Mining {
		message = "Start requested for all affected hashboards."
	}
	return s.finishMining(ctx, q, row, true, message)
}

// pollMining runs under the original physical attempt and controller binding
// locks. Never replay a mutation whose delivery is uncertain.
func (s *Service) pollMining(ctx context.Context, q sqlc.Querier, row sqlc.ContainerMiningGroupState, request sdk.MiningGroupRequest, mining bool) error {
	observationRequest := sdk.MiningGroupRequest{Action: "observe"}
	observed, err := s.call(ctx, row.DeviceID, observationRequest)
	if err != nil || observed.Validate(observationRequest) != nil ||
		!observed.Supported || !observed.Enabled || observed.Pending || observed.Suspended ||
		time.Since(observed.ObservedAt) > 2*time.Minute || time.Until(observed.ObservedAt) > 5*time.Second {
		return s.block(ctx, q, row, "Waiting for a fresh, settled mining group observation.")
	}
	for _, group := range observed.Groups {
		if group.ID != request.GroupID {
			continue
		}
		// A newer revision fences out the original compare-and-swap request,
		// including a delayed request that has not reached the controller yet.
		if group.Revision > request.Revision {
			if group.Mining == mining {
				return s.finishMining(ctx, q, row, true, "Requested state confirmed by observation.")
			}
			return s.finishMining(ctx, q, row, false, "Superseded by a later change.")
		}
		break
	}
	return s.block(ctx, q, row, "Waiting for the mining group revision to advance. The request remains unconfirmed.")
}

func (s *Service) finishMining(ctx context.Context, q sqlc.Querier, row sqlc.ContainerMiningGroupState, success bool, message string) error {
	outcome := "failed"
	row.Status = "failed"
	if success {
		var step savedStep
		if err := decode(row.Step.RawMessage, &step); err != nil {
			return err
		}
		bindings := map[string]binding{}
		if err := decode(row.Bindings, &bindings); err != nil {
			return err
		}
		if existing, managed := bindings[step.MiningReview.Group.ID]; managed {
			existing.Paused = !step.MiningReview.Mining
			existing.ResumeAttempt = ""
			bindings[step.MiningReview.Group.ID] = existing
			var err error
			row.Bindings, err = encode(bindings)
			if err != nil {
				return err
			}
		}
		outcome = auditOutcomeCompleted
		row.Status = statusComplete
	}
	if err := recordOutcomeActivity(ctx, q, row, outcome); err != nil {
		return err
	}
	if err := devicewrite.CompleteWorkflow(ctx, q, row.AttemptID.UUID); err != nil {
		return err
	}
	row.Step = pqtype.NullRawMessage{}
	row.StepKey = uuid.NullUUID{}
	row.Message = message
	return save(ctx, q, row)
}
