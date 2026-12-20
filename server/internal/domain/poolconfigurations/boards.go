package poolconfigurations

import (
	"context"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
)

// BoardSelection expands modules once, to their current physical installations.
// Neither future occupants nor a second reference to the same board add targets.
type BoardSelection struct{ ModuleIDs, HashboardIDs, DeviceIDs []int64 }

func (selection BoardSelection) validate() error {
	if len(selection.ModuleIDs)+len(selection.HashboardIDs) == 0 || len(selection.ModuleIDs) > 1000 || len(selection.HashboardIDs) > 3000 || len(selection.DeviceIDs) > 10000 {
		return fleeterror.NewInvalidArgumentError("select modules or hashboards")
	}
	for _, ids := range [][]int64{selection.ModuleIDs, selection.HashboardIDs, selection.DeviceIDs} {
		seen := map[int64]bool{}
		for _, id := range ids {
			if id <= 0 || seen[id] {
				return fleeterror.NewInvalidArgumentError("select unique valid equipment")
			}
			seen[id] = true
		}
	}
	return nil
}

func resolveBoards(ctx context.Context, q sqlc.Querier, p Principal, selection BoardSelection, fresh bool) ([]sqlc.ListPoolSelectionBoardsRow, error) {
	if err := selection.validate(); err != nil {
		return nil, err
	}
	modules, err := q.ListPoolSelectionModules(ctx, sqlc.ListPoolSelectionModulesParams{OrgID: p.Scope.OrganizationID, ModuleIds: selection.ModuleIDs})
	if err != nil {
		return nil, storageError(err)
	}
	if len(modules) != len(selection.ModuleIDs) {
		return nil, fleeterror.NewForbiddenError("selected modules are unavailable")
	}
	for _, module := range modules {
		if fresh && !module.Ready {
			if !module.IdentityConfirmed {
				return nil, fleeterror.NewFailedPreconditionErrorf("module %d has an unconfirmed identity or location; check the controller's module mapping before assigning pools", module.ID)
			}
			return nil, fleeterror.NewFailedPreconditionErrorf("module %d has stale or incomplete inventory; wait for a complete inventory update before assigning pools", module.ID)
		}
	}
	rows, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: p.Scope.OrganizationID, ModuleIds: selection.ModuleIDs, HashboardIds: selection.HashboardIDs})
	if err != nil {
		return nil, storageError(err)
	}
	found := map[int64]bool{}
	for _, row := range rows {
		found[row.HashboardID] = true
		if fresh && !row.Ready {
			return nil, fleeterror.NewFailedPreconditionError("selected boards changed or their inventory is stale")
		}
	}
	for _, id := range selection.HashboardIDs {
		if !found[id] {
			return nil, fleeterror.NewFailedPreconditionError("selected board installation is unavailable")
		}
	}
	if fresh && len(rows) == 0 {
		return nil, fleeterror.NewFailedPreconditionError("selected modules have no installed hashboards")
	}
	return rows, nil
}

func (s *Service) ReviewBoards(ctx context.Context, accountID, id string, version int64, selection BoardSelection) (Review, error) {
	targets, err := withAuthority(ctx, s, accountID, Read, func(q sqlc.Querier, p Principal) ([]AssignmentTarget, error) {
		rows, err := resolveBoards(ctx, q, p, selection, true)
		if err != nil {
			return nil, err
		}
		targets := make([]AssignmentTarget, 0, len(rows)+len(selection.DeviceIDs))
		for _, row := range rows {
			targets = append(targets, AssignmentTarget{Kind: TargetInstallation, ID: row.InstallationID, DeviceID: row.DeviceID})
		}
		for _, id := range selection.DeviceIDs {
			targets = append(targets, AssignmentTarget{Kind: TargetDevice, ID: id, DeviceID: id})
		}
		return targets, nil
	})
	if err != nil {
		return Review{}, err
	}
	return s.ReviewAssignment(ctx, accountID, id, version, targets)
}

type BoardAssignments struct {
	Assignments   []sqlc.ListPoolBoardAssignmentsRow
	SelectedCount int64
	readbacks     *readbackQueries
}

func (s *Service) GetBoardAssignments(ctx context.Context, accountID string, selection BoardSelection) (BoardAssignments, error) {
	if err := selection.validate(); err != nil {
		return BoardAssignments{}, err
	}
	return withAuthority(ctx, s, accountID, Read, func(q sqlc.Querier, p Principal) (BoardAssignments, error) {
		return s.boardAssignments(ctx, q, p, selection)
	})
}

func (s *Service) boardAssignments(ctx context.Context, q sqlc.Querier, p Principal, selection BoardSelection) (BoardAssignments, error) {
	pending, err := q.ListPendingActivationBoardAssignments(ctx, sqlc.ListPendingActivationBoardAssignmentsParams{OrganizationID: p.Scope.OrganizationID, AccountID: p.Scope.account(), HashboardIds: selection.HashboardIDs, ModuleIds: selection.ModuleIDs})
	if err != nil {
		return BoardAssignments{}, storageError(err)
	}
	pendingIDs := map[int64]bool{}
	for _, row := range pending {
		pendingIDs[row.HashboardID] = true
	}
	mapped := selection
	mapped.HashboardIDs = nil
	for _, id := range selection.HashboardIDs {
		if !pendingIDs[id] {
			mapped.HashboardIDs = append(mapped.HashboardIDs, id)
		}
	}
	var rows []sqlc.ListPoolSelectionBoardsRow
	if len(mapped.HashboardIDs)+len(mapped.ModuleIDs) > 0 {
		rows, err = resolveBoards(ctx, q, p, mapped, false)
	} else {
		err = selection.validate()
	}
	if err != nil {
		return BoardAssignments{}, err
	}
	visible, err := s.authority.PoolEquipmentVisibility(ctx, q, p)
	if err != nil {
		return BoardAssignments{}, err
	}
	ids := make([]int64, 0, len(rows))
	deviceIDs := make([]int64, 0)
	seenDevices := map[int64]bool{}
	for _, row := range rows {
		if row.AccountID == p.Scope.AccountID && visible(row.SiteID) {
			ids = append(ids, row.InstallationID)
			if row.UsesContainerPools && !seenDevices[row.DeviceID] {
				deviceIDs = append(deviceIDs, row.DeviceID)
				seenDevices[row.DeviceID] = true
			}
		}
	}
	assignments, err := q.ListPoolBoardAssignments(ctx, sqlc.ListPoolBoardAssignmentsParams{OrganizationID: p.Scope.OrganizationID, AccountID: p.Scope.account(), InstallationIds: ids})
	if err != nil {
		return BoardAssignments{}, storageError(err)
	}
	byID := map[int64]bool{}
	for _, a := range assignments {
		byID[a.InstallationID] = true
	}
	for _, row := range rows {
		if row.AccountID == p.Scope.AccountID && visible(row.SiteID) && !byID[row.InstallationID] {
			assignments = append(assignments, sqlc.ListPoolBoardAssignmentsRow{State: "unavailable", InstallationID: row.InstallationID, HashboardID: row.HashboardID, ModuleID: row.ModuleID, DeviceID: row.DeviceID, DeviceIdentifier: row.DeviceIdentifier, SiteID: row.SiteID})
		}
	}
	// Reuse whole-device visibility: a container's status is private to its
	// owner and can cover boards only while all installed boards share it.
	devices, err := q.ListPoolEquipmentAssignments(ctx, sqlc.ListPoolEquipmentAssignmentsParams{OrganizationID: p.Scope.OrganizationID, AccountID: p.Scope.account(), DeviceIds: deviceIDs})
	if err != nil {
		return BoardAssignments{}, storageError(err)
	}
	deviceIDs = deviceIDs[:0]
	for _, device := range devices {
		deviceIDs = append(deviceIDs, device.DeviceID)
	}
	events, err := lifecycleStates(ctx, q, p.Scope, deviceIDs, ids)
	if err != nil {
		return BoardAssignments{}, err
	}
	protected := map[int64]bool{}
	byDevice := map[int64]sqlc.ListPoolEquipmentAssignmentsRow{}
	for _, device := range devices {
		applyDeviceLifecycleStatus(&device, events)
		byDevice[device.DeviceID] = device
	}
	for i := range assignments {
		a := &assignments[i]
		event, hasEvent := events[AssignmentTarget{Kind: TargetInstallation, ID: a.InstallationID, DeviceID: a.DeviceID}]
		parent, hasParent := events[AssignmentTarget{Kind: TargetDevice, ID: a.DeviceID, DeviceID: a.DeviceID}]
		if device, visible := byDevice[a.DeviceID]; visible && device.OperationID != "" {
			container, ok := events[AssignmentTarget{Kind: TargetDevice, ID: a.DeviceID, DeviceID: a.DeviceID}]
			if ok && !event.CreatedAt.After(container.CreatedAt) {
				// Retained sibling clears must show the newer container recovery.
				hasEvent = false
			}
		}
		if hasEvent && a.ConfigurationID == "" {
			a.State = lifecycleDisplayState(event)
			a.ResultCode = lifecycleDisplayResultCode(event)
			a.OperationID = event.TransitionID.String()
			a.UpdatedAt = event.UpdatedAt
			a.ConfigurationID = event.ConfigurationID.String
			a.Name = event.ConfigurationName
			protected[a.InstallationID] = a.State != stateVerified && a.State != "cleared"
		} else if device, ok := byDevice[a.DeviceID]; ok && a.ConfigurationID == "" && device.OperationID != "" {
			// Keep the board identity for table selection; its operation
			// retains the whole-container target for details and actions.
			a.State = device.State
			a.ResultCode = device.ResultCode
			a.OperationID = device.OperationID
			a.UpdatedAt = device.UpdatedAt
			a.ConfigurationID = device.ConfigurationID
			a.Name = device.Name
			if _, exists := events[AssignmentTarget{Kind: TargetDevice, ID: a.DeviceID, DeviceID: a.DeviceID}]; exists {
				protected[a.InstallationID] = a.State != stateVerified && a.State != "cleared"
			}
		} else if hasParent && parent.AssetKind == 0 && parent.State == "pending" && parent.ResultCode == "inventory_unavailable" && a.ConfigurationID == "" {
			// The authorized pairing parent blocks these boards before child
			// tasks exist. Expose preparation status, not captured defaults.
			a.State = parent.State
			a.ResultCode = parent.ResultCode
			a.OperationID = parent.TransitionID.String()
			a.UpdatedAt = parent.UpdatedAt
			protected[a.InstallationID] = true
		}
	}
	// Pending intent has no writable installation. It remains visible by
	// physical identity even when its former slot disappeared.
	filtered := assignments[:0]
	for _, a := range assignments {
		if !pendingIDs[a.HashboardID] {
			filtered = append(filtered, a)
		}
	}
	assignments = filtered
	for _, a := range pending {
		if visible(a.SiteID) {
			assignments = append(assignments, sqlc.ListPoolBoardAssignmentsRow{InstallationID: a.InstallationID, HashboardID: a.HashboardID, ModuleID: a.ModuleID, DeviceID: a.DeviceID, DeviceIdentifier: a.DeviceIdentifier, SiteID: a.SiteID, ConfigurationID: a.ConfigurationID, Name: a.Name, State: a.State, UpdatedAt: a.UpdatedAt.Time})
		}
	}
	selected := map[int64]bool{}
	for _, row := range rows {
		if row.AccountID == p.Scope.AccountID && visible(row.SiteID) {
			selected[row.HashboardID] = true
		}
	}
	for _, row := range pending {
		if visible(row.SiteID) {
			selected[row.HashboardID] = true
		}
	}
	readbacks, err := loadReadbackQueries(ctx, q, p.Scope, rows, byDevice)
	if err != nil {
		return BoardAssignments{}, err
	}
	if err := projectBoardReadbacks(ctx, readbacks, p.Scope, assignments, protected); err != nil {
		return BoardAssignments{}, err
	}
	return BoardAssignments{Assignments: assignments, SelectedCount: int64(len(selected)), readbacks: readbacks}, nil
}
