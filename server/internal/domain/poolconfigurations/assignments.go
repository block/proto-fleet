package poolconfigurations

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/google/uuid"
)

const (
	TargetDevice       = "device"
	TargetInstallation = "hashboard_installation"
)

// AssignmentTarget identifies a whole miner/container or one physical board
// installation, never a module slot whose future occupant could inherit intent.
type AssignmentTarget struct {
	Kind         string
	ID, DeviceID int64
}

type AssignmentChange struct {
	// ReviewedBinding is private, credential-free dispatch context.
	ReviewedBinding string
	Target          AssignmentTarget
	ExpectedVersion int64
}

type OperationTarget struct {
	MACAddress              string
	UpdatedAt               time.Time
	Kind                    string
	ID, AssignmentVersion   int64
	State, ResultCode       string
	Label, DeviceIdentifier string
	SV2Bridge               bool
}

type Operation struct {
	Kind                            string
	Name                            string
	CreatedAt                       time.Time
	ID, ConfigurationID, RevisionID string
	Targets                         []OperationTarget
}

// Assign records already authorized, reviewed intent and its durable work in
// the caller's transaction. Authorization, capabilities, physical write fences,
// and audit are the service's responsibility; this method sends no device RPCs.
// Every writer takes the organization lock before configuration/assignment locks
// so switches and edits serialize, including insertion of previously absent rows.
func (r *Repository) Assign(ctx context.Context, q sqlc.Querier, scope Scope, actorID int64, configID, revisionID string, changes []AssignmentChange) (Operation, error) {
	if err := scope.validate(); err != nil {
		return Operation{}, err
	}
	automatic := actorID == 0 && LifecycleTransitionID(ctx) != uuid.Nil
	if (actorID <= 0 && !automatic) || len(changes) == 0 {
		return Operation{}, fleeterror.NewInvalidArgumentError("pool assignment requires an actor and equipment")
	}
	if _, err := q.LockPoolConfigurationImportOrganization(ctx, scope.OrganizationID); err != nil {
		return Operation{}, storageError(err)
	}
	config, err := q.LockPoolConfiguration(ctx, sqlc.LockPoolConfigurationParams{OrganizationID: scope.OrganizationID, AccountID: scope.account(), ConfigurationID: configID})
	if err != nil {
		return Operation{}, storageError(err)
	}
	if config.Archived || (!automatic && config.CurrentRevisionID.String != revisionID) {
		return Operation{}, fleeterror.NewFailedPreconditionError("configuration changed; refresh and review again")
	}
	changes = slices.Clone(changes)
	slices.SortFunc(changes, func(a, b AssignmentChange) int {
		return cmp.Or(cmp.Compare(a.Target.Kind, b.Target.Kind), cmp.Compare(a.Target.ID, b.Target.ID))
	})
	for i, change := range changes {
		if err := devicewrite.RequireNoPendingActivationPoolTarget(ctx, q, scope.OrganizationID, change.Target.DeviceID, change.Target.Kind, change.Target.ID); err != nil {
			return Operation{}, err
		}
		target := change.Target
		if automatic {
			event, err := AuthorizeLifecycleTransition(ctx, q, scope, target.DeviceID)
			if err != nil {
				return Operation{}, err
			}
			if event.ConfigurationID.String != configID || event.RevisionID.String != revisionID || event.TargetKind != target.Kind || event.TargetID != target.ID {
				return Operation{}, staleAssignment()
			}
		}
		if target.ID <= 0 || target.DeviceID <= 0 || change.ExpectedVersion < 0 ||
			(target.Kind != TargetDevice && target.Kind != TargetInstallation) || (target.Kind == TargetDevice && target.ID != target.DeviceID) ||
			(i > 0 && target.Kind == changes[i-1].Target.Kind && target.ID == changes[i-1].Target.ID) {
			return Operation{}, fleeterror.NewInvalidArgumentError("select unique pool assignment targets")
		}
		if _, err := q.GetPoolAssignmentDevice(ctx, sqlc.GetPoolAssignmentDeviceParams{OrgID: scope.OrganizationID, ID: target.DeviceID}); err != nil {
			return Operation{}, storageError(err)
		}
		// Return an actionable conflict before the mixed-kind consistency trigger
		// rejects the write as an opaque internal error. The automatic lifecycle path
		// retires the prior kind in order, so this guard is for operator writes; the
		// trigger remains the final consistency guard for both.
		if !automatic {
			conflict, err := q.HasPoolAssignmentKindConflict(ctx, sqlc.HasPoolAssignmentKindConflictParams{OrganizationID: scope.OrganizationID, DeviceID: target.DeviceID, TargetKind: target.Kind})
			if err != nil {
				return Operation{}, storageError(err)
			}
			if conflict {
				return Operation{}, assignmentKindConflict(target.Kind)
			}
		}
		if target.Kind == TargetInstallation {
			if _, err := q.GetPoolAssignmentInstallation(ctx, sqlc.GetPoolAssignmentInstallationParams{OrgID: scope.OrganizationID, ID: target.ID, DeviceID: target.DeviceID}); err != nil {
				return Operation{}, fleeterror.NewFailedPreconditionError("hashboard installation changed; refresh and review again")
			}
		}
		previous, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID})
		if errors.Is(err, sql.ErrNoRows) {
			if change.ExpectedVersion != 0 {
				return Operation{}, staleAssignment()
			}
		} else if err != nil {
			return Operation{}, storageError(err)
		} else {
			if !previous.RetiredAt.Valid && previous.AccountID != scope.account() {
				return Operation{}, fleeterror.NewForbiddenError("equipment belongs to another configuration owner")
			}
			if previous.Version != change.ExpectedVersion || previous.DeviceID != target.DeviceID {
				return Operation{}, staleAssignment()
			}
		}
	}
	var keyID sql.NullInt64
	if isAccountKey(ctx) {
		info, err := session.GetInfo(ctx)
		if err != nil || !info.AccountKey || info.APIKeyDatabaseID <= 0 {
			return Operation{}, fleeterror.NewForbiddenError("account key required")
		}
		keyID = sql.NullInt64{Int64: info.APIKeyDatabaseID, Valid: true}
	}
	var operation sqlc.PoolConfigurationOperation
	if automatic {
		operation, err = q.CreateAutomaticPoolConfigurationOperation(ctx, sqlc.CreateAutomaticPoolConfigurationOperationParams{OperationID: uuid.NewString(), OrganizationID: scope.OrganizationID, ConfigurationID: configID, RevisionID: revisionID, LifecycleID: uuid.NullUUID{UUID: LifecycleTransitionID(ctx), Valid: true}})
	} else {
		operation, err = q.CreatePoolConfigurationOperation(ctx, sqlc.CreatePoolConfigurationOperationParams{OperationID: uuid.NewString(), OrganizationID: scope.OrganizationID, ConfigurationID: configID, RevisionID: revisionID, ActorID: actorID, ApiKeyID: keyID})
	}
	if err != nil {
		return Operation{}, storageError(err)
	}
	result := Operation{Kind: operation.Kind, Name: config.Name, CreatedAt: operation.CreatedAt.UTC(), ID: operation.OperationID, ConfigurationID: configID, RevisionID: revisionID, Targets: make([]OperationTarget, 0, len(changes))}
	for _, change := range changes {
		target := change.Target
		if err := q.SupersedePoolConfigurationTarget(ctx, sqlc.SupersedePoolConfigurationTargetParams{OrganizationID: scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID}); err != nil {
			return Operation{}, storageError(err)
		}
		assignment, err := q.SetPoolConfigurationAssignment(ctx, sqlc.SetPoolConfigurationAssignmentParams{OrganizationID: scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID, DeviceID: target.DeviceID, ConfigurationID: configID, RevisionID: revisionID, OperationID: sql.NullString{String: result.ID, Valid: true}})
		if err != nil {
			return Operation{}, storageError(err)
		}
		row, err := q.CreatePoolConfigurationOperationTarget(ctx, sqlc.CreatePoolConfigurationOperationTargetParams{OrganizationID: scope.OrganizationID, OperationID: result.ID, TargetKind: target.Kind, TargetID: target.ID, AssignmentVersion: assignment.Version, ReviewedBinding: change.ReviewedBinding})
		if err != nil {
			return Operation{}, storageError(err)
		}
		result.Targets = append(result.Targets, publicOperationTarget(row))
	}
	return result, nil
}

func staleAssignment() error {
	return fleeterror.NewFailedPreconditionError("equipment assignment changed; refresh and review again")
}

// assignmentKindConflict reports that an incompatible active assignment of the
// other kind still holds the container. Whole-device and per-hashboard intent
// cannot coexist; the operator must remove the retained one before assigning.
func assignmentKindConflict(kind string) error {
	if kind == TargetInstallation {
		return fleeterror.NewFailedPreconditionError("A whole-container pool assignment is still active on this container. Remove it before assigning hashboards.")
	}
	return fleeterror.NewFailedPreconditionError("Hashboard pool assignments are still active on this container. Remove them before assigning the whole container.")
}

// RetireAssignment preserves the generation and history while ending ongoing
// updates. Mode transitions retire whole-container intent before establishing
// board intent; physical write fencing remains the transition's responsibility.
func (r *Repository) RetireAssignment(ctx context.Context, q sqlc.Querier, scope Scope, target AssignmentTarget, expectedVersion int64) error {
	if _, err := q.LockPoolConfigurationImportOrganization(ctx, scope.OrganizationID); err != nil {
		return storageError(err)
	}
	if err := devicewrite.RequireNoPendingActivationPoolTarget(ctx, q, scope.OrganizationID, target.DeviceID, target.Kind, target.ID); err != nil {
		return err
	}
	n, err := q.RetirePoolConfigurationAssignment(ctx, sqlc.RetirePoolConfigurationAssignmentParams{DeviceID: target.DeviceID, OrganizationID: scope.OrganizationID, AccountID: scope.account(), TargetKind: target.Kind, TargetID: target.ID, ExpectedVersion: expectedVersion})
	if err := targetMutationResult(n, err); err != nil {
		return err
	}
	if err := q.SupersedePoolConfigurationTarget(ctx, sqlc.SupersedePoolConfigurationTargetParams{OrganizationID: scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID}); err != nil {
		return storageError(err)
	}
	return nil
}

func publicOperationTarget(row sqlc.PoolConfigurationOperationTarget) OperationTarget {
	var display equipmentDisplay
	// Only display identity leaves the private dispatch binding.
	_ = json.Unmarshal([]byte(row.ReviewedBinding), &display)
	return OperationTarget{UpdatedAt: row.UpdatedAt.UTC(), Kind: row.TargetKind, ID: row.TargetID, AssignmentVersion: row.AssignmentVersion, State: row.State, ResultCode: row.ResultCode, Label: display.Label, DeviceIdentifier: display.Device.DeviceIdentifier, SV2Bridge: display.SV2Bridge}
}
