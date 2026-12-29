// Package poolapplications translates reviewed pool assignments into device work.
package poolapplications

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/domain/sv2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

type Authority interface {
	AuthorizePoolEquipmentBatch(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, actorID int64, targets []poolconfigurations.AssignmentTarget) (map[int]string, error)
	VerifyPoolEquipmentCredentials(ctx context.Context, accountID, password string) (poolconfigurations.CredentialProof, error)
	AuthorizePoolEquipment(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, actorID int64, target poolconfigurations.AssignmentTarget) (string, error)
}

type Capabilities interface {
	GetRawCapabilitiesForDevice(ctx context.Context, driverName, manufacturer, model string) sdk.Capabilities
}

type SV2Bridge interface {
	Available() bool
}

type Reviewer struct {
	authority    Authority
	capabilities Capabilities
	sv2Bridge    SV2Bridge
}

func NewReviewer(authority Authority, capabilities Capabilities) *Reviewer {
	return &Reviewer{authority: authority, capabilities: capabilities}
}

func (r *Reviewer) WithSV2Bridge(bridge SV2Bridge) *Reviewer {
	r.sv2Bridge = bridge
	return r
}

func (r *Reviewer) BridgeEligible(ctx context.Context, driverName, manufacturer, model string, fleetNodePaired bool) bool {
	if r == nil || r.capabilities == nil || fleetNodePaired || r.sv2Bridge == nil || !r.sv2Bridge.Available() {
		return false
	}
	caps := r.capabilities.GetRawCapabilitiesForDevice(ctx, driverName, manufacturer, model)
	return caps[sdk.CapabilityPoolConfig] && !caps[sdk.CapabilityNativeStratumV2]
}

// Binding is private dispatch context. It deliberately excludes passwords and
// observation timestamps: refreshing unchanged telemetry must not invalidate a
// review. Ownership generations, physical identity, mode and worker inputs do.
type Binding struct {
	ActivationHandoff bool `json:"activation_handoff,omitempty"`
	// RetainedRecovery marks an operator-authorized, assignment-only retirement of a
	// retained whole-container assignment whose container has incomplete module
	// membership. Like ActivationHandoff it forbids clearing and any device write.
	RetainedRecovery bool `json:"retained_recovery,omitempty"`
	SV2Bridge        bool `json:"sv2_bridge,omitempty"`
	// EffectiveWorkerName includes the plugin default when metadata is unset.
	// Keep the raw metadata in Device/Board for stale-review and retry checks.
	EffectiveWorkerName string
	Version             int
	Label               string
	Ownership           string
	Device              sqlc.GetPoolConfigurationRuntimeRow
	Usernames           []string
	Board               *BoardBinding
	MiningGroups        bool
}

type BoardBinding struct {
	InstallationID, HashboardID, ModuleID int64
	Position                              int32
	MAC                                   string
	WorkerName                            string
	WorkerNameSet                         bool
	WorkerNameMode                        string
	InheritedWorkerName                   sql.NullString
}

func (r *Reviewer) ReviewTargets(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, actorID int64, targets []poolconfigurations.AssignmentTarget, slots []poolconfigurations.Endpoint) ([]poolconfigurations.TargetApproval, error) {
	return r.reviewTargets(ctx, q, scope, actorID, targets, slots, true)
}

// ReviewBindings rechecks authority, physical identity and configuration inputs
// without requiring a recent controller observation. Execution must check live
// controller mode under its physical admission before dispatching any mutation.
func (r *Reviewer) ReviewBindings(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, actorID int64, targets []poolconfigurations.AssignmentTarget, slots []poolconfigurations.Endpoint) ([]poolconfigurations.TargetApproval, error) {
	return r.reviewTargets(ctx, q, scope, actorID, targets, slots, false)
}

func (r *Reviewer) reviewTargets(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, actorID int64, targets []poolconfigurations.AssignmentTarget, slots []poolconfigurations.Endpoint, requireReadiness bool) ([]poolconfigurations.TargetApproval, error) {
	if r.authority == nil || r.capabilities == nil {
		return nil, fleeterror.NewInternalError("equipment review is unavailable")
	}
	if len(slots) < 1 || len(slots) > 3 {
		return nil, fleeterror.NewInvalidArgumentError("pool configurations require 1 to 3 pools")
	}
	if err := lockReviewBindings(ctx, q, scope, targets); err != nil {
		return nil, err
	}
	approvals := make([]poolconfigurations.TargetApproval, 0, len(targets))
	for _, target := range targets {
		owner, err := r.authority.AuthorizePoolEquipment(ctx, q, scope, actorID, target)
		if err != nil {
			return nil, err
		}
		device, err := q.GetPoolConfigurationRuntime(ctx, sqlc.GetPoolConfigurationRuntimeParams{OrgID: scope.OrganizationID, ID: target.DeviceID})
		if err != nil {
			return nil, err
		}
		if device.State != "host" || len(device.IdentityKeys) == 0 {
			return nil, fleeterror.NewFailedPreconditionError("equipment is reserved for another operation")
		}
		caps := r.capabilities.GetRawCapabilitiesForDevice(ctx, device.DriverName, device.Manufacturer, device.Model)
		if !caps[sdk.CapabilityPoolConfig] || len(slots) > 1 && !caps[sdk.CapabilityPoolPriority] {
			return nil, fleeterror.NewFailedPreconditionError("equipment does not support this ordered pool configuration")
		}
		hasSV2Slot := false
		for _, slot := range slots {
			if sv2.IsSV2URL(slot.URL) {
				hasSV2Slot = true
				break
			}
		}
		useSV2Bridge := false
		if hasSV2Slot && !caps[sdk.CapabilityNativeStratumV2] {
			if target.Kind != poolconfigurations.TargetDevice {
				return nil, fleeterror.NewFailedPreconditionError("equipment does not support native Stratum V2 pool destinations")
			}
			fleetNodePaired, err := q.IsDeviceFleetNodePaired(ctx, sqlc.IsDeviceFleetNodePairedParams{OrgID: scope.OrganizationID, DeviceID: target.DeviceID})
			if err != nil {
				return nil, err
			}
			if fleetNodePaired {
				return nil, fleeterror.NewFailedPreconditionError("Stratum V2 translation bridge is not supported for Fleet Node miners; use native Stratum V2 firmware or Stratum V1 pools")
			}
			if r.sv2Bridge == nil || !r.sv2Bridge.Available() {
				return nil, fleeterror.NewFailedPreconditionError("equipment does not support native Stratum V2 pool destinations and the Stratum V2 translation bridge is disabled; set SV2_TRANSLATOR_ENABLED=true on the Fleet server or use a Stratum V1 pool")
			}
			useSV2Bridge = true
		}
		label := cmp.Or(strings.TrimSpace(device.WorkerName), strings.TrimSpace(device.MacAddress), device.DeviceIdentifier)
		binding := Binding{SV2Bridge: useSV2Bridge, Version: 1, Label: label, Ownership: owner, Device: device, Usernames: make([]string, len(slots))}
		if commonpb.DeviceClass(device.DeviceClass) == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER {
			state, err := q.LockMiningGroupState(ctx, sqlc.LockMiningGroupStateParams{DeviceID: target.DeviceID, OrganizationID: scope.OrganizationID})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if err != nil {
				return nil, fleeterror.NewFailedPreconditionError("container mining-group mode is unknown")
			}
			if state.Status == "pending" || state.Status == stateApplying || state.Status == "blocked" {
				return nil, fleeterror.NewFailedPreconditionError("container has an unfinished mining-group operation")
			}
			// The reviewed target fixes the required mode. Execution validates it
			// against fresh hardware state, rather than an expiring cached read.
			binding.MiningGroups = target.Kind == poolconfigurations.TargetInstallation
			if requireReadiness {
				if !state.ObservedAt.Valid || time.Since(state.ObservedAt.Time) > 2*time.Minute || time.Until(state.ObservedAt.Time) > 5*time.Second {
					return nil, fleeterror.NewFailedPreconditionError("refresh container mining-group readiness before reviewing pools")
				}
				var observed sdk.MiningGroupResult
				if json.Unmarshal(state.Observed, &observed) != nil || !observed.Supported {
					return nil, fleeterror.NewFailedPreconditionError("container mining-group mode is unknown")
				}
				if observed.Pending || observed.Suspended {
					return nil, fleeterror.NewFailedPreconditionError("container has an unfinished mining-group operation")
				}
				if observed.Enabled != binding.MiningGroups {
					return nil, fleeterror.NewFailedPreconditionError("select whole containers with mining groups disabled, or installed hashboards with mining groups enabled")
				}
			}
			if target.Kind == poolconfigurations.TargetInstallation {
				boards, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: scope.OrganizationID, InstallationIds: []int64{target.ID}})
				if err != nil {
					return nil, err
				}
				if len(boards) != 1 || !boards[0].Ready || boards[0].DeviceID != target.DeviceID {
					return nil, fleeterror.NewFailedPreconditionError("selected board installation changed or is stale")
				}
				board := boards[0]
				binding.Board = &BoardBinding{InstallationID: board.InstallationID, HashboardID: board.HashboardID, ModuleID: board.ModuleID, Position: board.Position, MAC: board.MacAddress, WorkerName: board.WorkerName, WorkerNameSet: board.WorkerNameSet, WorkerNameMode: board.WorkerNameMode, InheritedWorkerName: board.InheritedWorkerName}
				binding.Label = fmt.Sprintf("%s · Hashboard %d", board.ModuleName, board.Position)
			}
			seen := map[string]bool{}
			for _, slot := range slots {
				parsed, err := url.Parse(slot.URL)
				key := strings.ToLower(slot.URL)
				allowedSV2 := !binding.MiningGroups && parsed != nil && parsed.Scheme == "stratum2+tcp" && binding.SV2Bridge
				if err != nil || (parsed.Scheme != "stratum+tcp" && parsed.Scheme != "stratum+ssl" && !allowedSV2) || seen[key] {
					return nil, fleeterror.NewFailedPreconditionError("container requires distinct TCP or TLS pool destinations")
				}
				if binding.MiningGroups && parsed.Scheme != "stratum+tcp" {
					return nil, fleeterror.NewFailedPreconditionError("mining groups require TCP pool destinations")
				}
				seen[key] = true
			}
		} else if target.Kind != poolconfigurations.TargetDevice {
			return nil, fleeterror.NewFailedPreconditionError("hashboard assignments require mining-group support")
		}
		identifier, name := device.DeviceIdentifier, equipmentWorkerName(caps, device.WorkerName, device.WorkerNameSet, device.MacAddress)
		if binding.Board != nil {
			name = equipmentWorkerName(caps, binding.Board.WorkerName, binding.Board.WorkerNameSet, binding.Board.MAC)
			if binding.Board.InheritedWorkerName.Valid {
				name = binding.Board.InheritedWorkerName.String
			}
		}
		binding.EffectiveWorkerName = name
		for i, slot := range slots {
			binding.Usernames[i], err = poolconfigurations.RenderWorker(slot.Username, slot.WorkerTemplate, identifier, name)
			if err != nil {
				return nil, err
			}
		}
		encoded, err := json.Marshal(binding)
		if err != nil {
			return nil, fleeterror.NewInternalError("encode equipment review failed")
		}
		approvals = append(approvals, poolconfigurations.TargetApproval{Target: target, Binding: string(encoded)})
	}
	return approvals, nil
}

// Reviews take organization -> identities -> physical binding -> fence locks.
// Acquire the union of stripes once so batches cannot reverse their order.
// Dispatch reuses its committed identity admission, keeping only organization
// and device-specific locks through I/O so unrelated devices sharing a bucket
// can still be admitted. Recheck that admission after locking the binding.
func lockReviewBindings(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, targets []poolconfigurations.AssignmentTarget) error {
	return lockPoolBindings(ctx, q, scope, targets, false)
}

func lockPoolBindings(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, targets []poolconfigurations.AssignmentTarget, observation bool) error {
	if _, err := q.LockPoolEquipmentOrganization(ctx, scope.OrganizationID); err != nil {
		return err
	}
	devices := make([]int64, 0, len(targets))
	for _, target := range targets {
		devices = append(devices, target.DeviceID)
	}
	slices.Sort(devices)
	devices = slices.Compact(devices)
	keys := []string{}
	byDevice := map[int64][]string{}
	identities, err := q.ListPoolEquipmentIdentities(ctx, sqlc.ListPoolEquipmentIdentitiesParams{OrgID: scope.OrganizationID, DeviceIds: devices})
	if err != nil {
		return err
	}
	if len(identities) != len(devices) {
		return fleeterror.NewForbiddenError("equipment access denied")
	}
	for _, device := range identities {
		if len(device.IdentityKeys) == 0 {
			return fleeterror.NewFailedPreconditionError("equipment physical identity is unavailable")
		}
		keys = append(keys, device.IdentityKeys...)
		byDevice[device.ID] = device.IdentityKeys
	}
	admitted, err := devicewrite.RecheckIdentityAdmission(ctx, q, scope.OrganizationID, devices)
	if err != nil {
		return err
	}
	if !admitted {
		if err := q.LockDeviceWriteIdentities(ctx, keys); err != nil {
			return err
		}
	}
	drained, err := q.IsRetiredDeviceWriteDrained(ctx, keys)
	if err != nil {
		return err
	}
	if !drained {
		return fleeterror.NewFailedPreconditionError("equipment has an unresolved prior write")
	}
	for _, id := range devices {
		discovery, err := q.LockMinerBindingDevice(ctx, id)
		if err != nil {
			return err
		}
		if _, err := q.LockMinerBindingDiscovery(ctx, discovery); err != nil {
			return err
		}
		if _, err := q.LockMinerBindingPairing(ctx, id); err != nil {
			return err
		}
		if _, err := q.LockMinerBindingCredentials(ctx, id); err != nil {
			return err
		}
		if _, err := q.LockMinerBindingRoutes(ctx, id); err != nil {
			return err
		}
		current, err := q.GetDeviceWriteIdentityKeys(ctx, id)
		if err != nil {
			return err
		}
		if !slices.Equal(current, byDevice[id]) {
			return fleeterror.NewFailedPreconditionError("equipment binding changed; refresh and review again")
		}
	}
	if err := q.EnsureDeviceWriteFences(ctx, devices); err != nil {
		return err
	}
	fences, err := q.LockDeviceWriteFences(ctx, devices)
	if err != nil {
		return err
	}
	if len(fences) != len(devices) {
		return fleeterror.NewFailedPreconditionError("equipment admission changed")
	}
	for _, fence := range fences {
		if !observation {
			if err := devicewrite.RequireNoConflictingPoolWrites(ctx, q, scope.OrganizationID, fence.DeviceID); err != nil {
				return err
			}
		}
		if fence.OrganizationID != scope.OrganizationID {
			return fleeterror.NewForbiddenError("equipment access denied")
		}
	}
	if admitted {
		_, err := devicewrite.RecheckIdentityAdmission(ctx, q, scope.OrganizationID, devices)
		return err
	}
	return nil
}

func (r *Reviewer) VerifyPoolEquipmentCredentials(ctx context.Context, accountID, password string) (poolconfigurations.CredentialProof, error) {
	return r.authority.VerifyPoolEquipmentCredentials(ctx, accountID, password)
}

func equipmentWorkerName(caps sdk.Capabilities, name string, explicit bool, mac string) string {
	if explicit {
		return name
	}
	return caps.DefaultWorkerName(mac)
}

// WorkerInputs resolves the same plugin policy used during review, for readback.
func (r *Reviewer) WorkerInputs(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, target poolconfigurations.AssignmentTarget, device sqlc.GetPoolConfigurationRuntimeRow) (string, string, error) {
	caps := r.capabilities.GetRawCapabilitiesForDevice(ctx, device.DriverName, device.Manufacturer, device.Model)
	if target.Kind == poolconfigurations.TargetInstallation {
		rows, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: scope.OrganizationID, InstallationIds: []int64{target.ID}})
		if err != nil {
			return "", "", err
		}
		if len(rows) != 1 || rows[0].DeviceID != target.DeviceID {
			return "", "", fleeterror.NewFailedPreconditionError("board installation changed")
		}
		board := rows[0]
		return device.DeviceIdentifier, boardWorkerName(caps, BoardBinding{WorkerName: board.WorkerName, WorkerNameSet: board.WorkerNameSet, MAC: board.MacAddress, InheritedWorkerName: board.InheritedWorkerName}), nil
	}
	return device.DeviceIdentifier, equipmentWorkerName(caps, device.WorkerName, device.WorkerNameSet, device.MacAddress), nil
}

func boardWorkerName(caps sdk.Capabilities, board BoardBinding) string {
	name := equipmentWorkerName(caps, board.WorkerName, board.WorkerNameSet, board.MAC)
	if board.InheritedWorkerName.Valid {
		name = board.InheritedWorkerName.String
	}
	return name
}
