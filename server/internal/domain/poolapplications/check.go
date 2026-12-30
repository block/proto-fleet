package poolapplications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/domain/sv2"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

const stateApplying = "applying"
const codeUnavailable = "unavailable"
const stateDeviceConfiguration = "device_configuration"

type SV2EndpointResolver interface {
	ExpectedEndpoint(ctx context.Context, organizationID int64, upstreamURL, username, minerIP string) (localURL, localPassword string, ok bool, err error)
}

type Checker struct {
	boardRemovals BoardRemovalCoordinator
	sv2Bridge     SV2EndpointResolver
	conn          *sql.DB
	reviewer      *Reviewer
	miners        MinerGetter
	secrets       *encrypt.Service
	library       poolconfigurations.Authority
	writes        *devicewrite.Service
}

func NewChecker(conn *sql.DB, reviewer *Reviewer, miners MinerGetter, secrets *encrypt.Service, library poolconfigurations.Authority) *Checker {
	return &Checker{conn: conn, reviewer: reviewer, miners: miners, secrets: secrets, library: library, writes: devicewrite.NewService(conn)}
}

func (c *Checker) WithSV2Bridge(bridge SV2EndpointResolver) *Checker {
	c.sv2Bridge = bridge
	return c
}

// CheckConfiguration observes current hardware without changing settings or
// resolving write attempts. Authority and the exact assignment are held through
// I/O; evidence cannot be attached to a replacement board or newer assignment.
func (c *Checker) CheckConfiguration(ctx context.Context, p poolconfigurations.Principal, configID string, target poolconfigurations.AssignmentTarget) (poolconfigurations.CheckResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var result poolconfigurations.CheckResult
	inheritedContainerPools := false
	var version int64
	authorize := func(q sqlc.Querier) (sqlc.GetPoolConfigurationAssignmentRow, sqlc.GetPoolConfigurationRuntimeRow, error) {
		var runtime sqlc.GetPoolConfigurationRuntimeRow
		current, err := c.library.AuthorizePoolConfiguration(ctx, q, p.AccountID, poolconfigurations.Observe)
		if err != nil {
			return sqlc.GetPoolConfigurationAssignmentRow{}, runtime, err
		}
		if current.Scope != p.Scope || current.ActorID != p.ActorID {
			return sqlc.GetPoolConfigurationAssignmentRow{}, runtime, fleeterror.NewForbiddenError("equipment access changed")
		}
		if err := lockPoolBindings(ctx, q, p.Scope, []poolconfigurations.AssignmentTarget{target}, true); err != nil {
			return sqlc.GetPoolConfigurationAssignmentRow{}, runtime, err
		}
		if _, err := c.reviewer.authority.AuthorizePoolEquipment(ctx, q, p.Scope, p.ActorID, target); err != nil {
			return sqlc.GetPoolConfigurationAssignmentRow{}, runtime, err
		}
		a, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: p.Scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID})
		if configID == "" {
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return a, runtime, err
			}
			if err == nil && !a.RetiredAt.Valid {
				return a, runtime, fleeterror.NewFailedPreconditionError("assignment changed; refresh its status")
			}
			runtime, err = q.GetPoolConfigurationRuntime(ctx, sqlc.GetPoolConfigurationRuntimeParams{OrgID: p.Scope.OrganizationID, ID: target.DeviceID})
			return sqlc.GetPoolConfigurationAssignmentRow{}, runtime, err
		}
		if err != nil {
			return a, runtime, err
		}
		if a.RetiredAt.Valid || a.ConfigurationID != configID || a.AccountID.Int64 != p.Scope.AccountID || a.DeviceID != target.DeviceID || version != 0 && a.Version != version {
			return a, runtime, fleeterror.NewFailedPreconditionError("assignment changed; refresh its status")
		}
		runtime, err = q.GetPoolConfigurationRuntime(ctx, sqlc.GetPoolConfigurationRuntimeParams{OrgID: p.Scope.OrganizationID, ID: target.DeviceID})
		return a, runtime, err
	}
	runtime, err := db.WithTransaction(ctx, c.conn, func(q sqlc.Querier) (sqlc.GetPoolConfigurationRuntimeRow, error) {
		a, r, err := authorize(q)
		version = a.Version
		return r, err
	})
	if err != nil {
		return result, err
	}
	err = c.writes.WithHostObservation(ctx, p.Scope.OrganizationID, target.DeviceID, runtime.Epoch, func(ctx context.Context) error {
		return c.writes.WithBindingTransaction(ctx, func(ctx context.Context, q sqlc.Querier) error {
			a, runtime, err := authorize(q)
			if err != nil {
				return err
			}
			var sv2Bridged bool
			if a.OperationID.Valid {
				work, err := q.GetPoolConfigurationWork(ctx, sqlc.GetPoolConfigurationWorkParams{OrganizationID: p.Scope.OrganizationID, OperationID: a.OperationID.String, TargetKind: target.Kind, TargetID: target.ID})
				if err != nil {
					return err
				}
				if work.State == "pending" || work.State == stateApplying {
					return fleeterror.NewFailedPreconditionError("the pool configuration update is still running")
				}
				if work.State == "failed" && target.Kind == poolconfigurations.TargetInstallation {
					return fleeterror.NewFailedPreconditionError("retry the failed update before verifying its credentials")
				}
				sv2Bridged = reviewedBindingUsesSV2Bridge(work.ReviewedBinding)
			}
			var desired []dto.MiningPool
			var checkedSlots []poolconfigurations.StoredSlot
			if configID != "" {
				checkedSlots, desired, result.Expected, err = c.expectedPools(ctx, q, p, target, runtime, a)
				if err != nil {
					return err
				}
			}
			write, err := poolReadbackWriteStatus(ctx, q, p.Scope.OrganizationID, target.DeviceID)
			if err != nil {
				return err
			}
			writeStatus := write.forTarget(target)
			err = c.writes.WithBindingObservation(ctx, target.DeviceID, func(sqlc.Querier) error { return nil }, func(ctx context.Context) error {
				result.State, result.ResultCode = resultUnverified, codeReadbackUnavailable
				miner, err := c.miners.GetMinerForCommand(ctx, target.DeviceID)
				if err != nil {
					return nil //nolint:nilerr // Persist unavailable readback; driver errors may contain credentials.
				}
				if target.Kind == poolconfigurations.TargetDevice {
					if commonpb.DeviceClass(runtime.DeviceClass) == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER {
						groups, ok := miner.(sdk.DeviceMiningGroups)
						if !ok {
							return nil
						}
						observed, err := groups.MiningGroups(ctx, sdk.MiningGroupRequest{Action: "observe"})
						if err != nil || !observed.Supported || observed.Enabled || observed.Pending || observed.Suspended {
							return nil //nolint:nilerr // Persist the unavailable observation without exposing driver errors.
						}
					}
					if configID == "" {
						pools, readErr := miner.GetMiningPools(ctx)
						if readErr == nil {
							result.ReadbackAvailable = true
							for _, pool := range pools {
								result.Reported = append(result.Reported, poolconfigurations.PoolReading{Priority: pool.Priority, URL: pool.URL, Username: pool.Username})
							}
							slices.SortFunc(result.Reported, func(a, b poolconfigurations.PoolReading) int { return int(a.Priority) - int(b.Priority) })
						}
					} else {
						var minerIP string
						if sv2Bridged && c.sv2Bridge != nil && hasSV2StoredSlot(checkedSlots) {
							minerIP = string(miner.GetConnectionInfo().IPAddress)
						}
						verifyDesired, translatedURLs := c.resolveSV2Desired(ctx, p.Scope.OrganizationID, sv2Bridged, minerIP, checkedSlots, desired)
						result.State, result.ResultCode, result.Reported = readPools(ctx, miner, verifyDesired)
						markSV2TranslatedReadings(result.Reported, translatedURLs)
						result.ReadbackAvailable = result.State != resultUnverified || len(result.Reported) > 0
					}
					return nil
				}
				boards, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: p.Scope.OrganizationID, InstallationIds: []int64{target.ID}})
				if err != nil {
					return err
				}
				if len(boards) != 1 || !boards[0].Ready || boards[0].DeviceID != target.DeviceID {
					return fleeterror.NewFailedPreconditionError("hashboard location is unavailable; check the controller's module mapping")
				}
				groups, ok := miner.(sdk.DeviceMiningGroups)
				if !ok {
					return nil
				}
				observed, err := groups.MiningGroups(ctx, sdk.MiningGroupRequest{Action: "observe"})
				if err != nil {
					return nil //nolint:nilerr // Persist the unavailable observation without exposing driver errors.
				}
				observed = sdk.WithDefaultMiningPools(observed, func() (sdk.MiningGroup, error) {
					return sdk.ReadDefaultMiningGroup(ctx, groups)
				}, boards[0].MacAddress)
				if configID == "" {
					readback := reportedBoardPools(observed, boards[0].MacAddress)
					if wholeContainerPoolMode(observed) {
						visible, err := q.ListPoolEquipmentAssignments(ctx, sqlc.ListPoolEquipmentAssignmentsParams{OrganizationID: p.Scope.OrganizationID, AccountID: sql.NullInt64{Int64: p.Scope.AccountID, Valid: p.Scope.AccountID != 0}, DeviceIds: []int64{target.DeviceID}})
						if err != nil {
							return err
						}
						if len(visible) != 1 {
							return nil
						}
						readback = readCurrentPoolStack(ctx, miner)
						inheritedContainerPools = readback.Available
					}
					result.Reported, result.ReadbackAvailable = readback.Pools, readback.Available
				} else {
					result.State, result.ResultCode, result.Reported = CheckBoardPools(observed, boards[0].MacAddress, result.Expected)
					result.ReadbackAvailable = result.State != resultUnverified
				}
				return nil
			})
			if err != nil {
				return err
			}
			if configID == "" {
				result.State, result.ResultCode = codeUnavailable, "check_unavailable"
				if result.ReadbackAvailable {
					result.State, result.ResultCode = "", ""
					if inheritedContainerPools {
						result.State = stateContainerConfiguration
					} else if len(result.Reported) > 0 {
						result.State = "device_configuration"
					}
				}
				if writeStatus != "" {
					result.ResultCode = writeStatus
				}
				result.CheckedAt = time.Now()
				return saveExplicitBoardReadback(ctx, q, p, target, "", 0, result)
			}
			if writeStatus != "" {
				result.ResultCode = writeStatus
			}
			if result.ResultCode == codeReadbackUnavailable {
				result.ResultCode = "check_unavailable"
			}
			observedAt, err := q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{OrganizationID: p.Scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID, AssignmentVersion: a.Version, State: result.State, ResultCode: result.ResultCode})
			if err != nil {
				return err
			}
			result.CheckedAt = observedAt
			return saveExplicitBoardReadback(ctx, q, p, target, configID, a.Version, result)
		})
	})
	result.Reported = poolconfigurations.PublicPoolReadings(result.Reported)
	return result, err
}

// CheckBoardPools compares one physical board against a shared, fresh controller observation.
func CheckBoardPools(observed sdk.MiningGroupResult, mac string, expected []poolconfigurations.PoolReading) (string, string, []poolconfigurations.PoolReading) {
	readback := reportedBoardPools(observed, mac)
	if !readback.Available {
		return resultUnverified, codeReadbackUnavailable, nil
	}
	if !readback.matches(expected) {
		return resultDifferent, codeSettingsDiffer, readback.Pools
	}
	return resultVerified, "", readback.Pools
}

type boardPoolReadback struct {
	Pools                   []poolconfigurations.PoolReading
	Available               bool
	UnsupportedPoolSettings bool
}

func (r boardPoolReadback) matches(expected []poolconfigurations.PoolReading) bool {
	return r.Available && !r.UnsupportedPoolSettings && slices.Equal(r.Pools, expected)
}

func reportedBoardPools(observed sdk.MiningGroupResult, mac string) boardPoolReadback {
	var result boardPoolReadback
	if !observed.Supported || !observed.Enabled || observed.Pending || observed.Suspended {
		return result
	}
	found := 0
	for _, group := range observed.Groups {
		if !slices.Contains(group.MACs, mac) {
			continue
		}
		if group.ID == "default" && group.Pools == nil {
			return result
		}
		found++
		// Custom power and PLL settings restrict group moves, not pool verification.
		for _, pool := range group.Pools {
			// Preserve all readable settings for display, even when the firmware policy
			// cannot represent an ordered configuration for verification.
			result.UnsupportedPoolSettings = result.UnsupportedPoolSettings || !pool.Enabled || pool.ShareWeight != nil
			result.Pools = append(result.Pools, poolconfigurations.PoolReading{Priority: pool.Priority, URL: pool.URL, Username: pool.Username})
		}
	}
	slices.SortFunc(result.Pools, func(a, b poolconfigurations.PoolReading) int { return int(a.Priority) - int(b.Priority) })
	result.Available = found == 1
	return result
}

// expectedPools uses the same revision and worker-name inputs for manual and automatic checks.
func (c *Checker) expectedPools(ctx context.Context, q sqlc.Querier, p poolconfigurations.Principal, target poolconfigurations.AssignmentTarget, runtime sqlc.GetPoolConfigurationRuntimeRow, a sqlc.GetPoolConfigurationAssignmentRow) ([]poolconfigurations.StoredSlot, []dto.MiningPool, []poolconfigurations.PoolReading, error) {
	revision, err := q.GetPoolConfigurationRevision(ctx, sqlc.GetPoolConfigurationRevisionParams{OrganizationID: p.Scope.OrganizationID, AccountID: a.AccountID, ConfigurationID: a.ConfigurationID, RevisionID: a.RevisionID})
	if err != nil {
		return nil, nil, nil, err
	}
	slots, err := poolconfigurations.DecodeSlots(revision.Slots)
	if err != nil {
		return nil, nil, nil, err
	}
	if target.Kind == poolconfigurations.TargetInstallation && !a.OperationID.Valid {
		frozen, err := q.GetAdoptedPoolBoardSnapshot(ctx, sqlc.GetAdoptedPoolBoardSnapshotParams{OrganizationID: p.Scope.OrganizationID, TargetID: target.ID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil, err
		}
		if err == nil {
			slots, err = poolconfigurations.DecodeSlots(frozen)
			if err != nil {
				return nil, nil, nil, err
			}
		}
	}
	workerID, workerName, err := c.reviewer.WorkerInputs(ctx, q, p.Scope, target, runtime)
	if err != nil {
		return nil, nil, nil, err
	}
	desired, expected, err := c.renderExpectedPools(slots, workerID, workerName)
	return slots, desired, expected, err
}

func (c *Checker) renderExpectedPools(slots []poolconfigurations.StoredSlot, workerID, workerName string) ([]dto.MiningPool, []poolconfigurations.PoolReading, error) {
	var expected []poolconfigurations.PoolReading
	desired := make([]dto.MiningPool, len(slots))
	for i, slot := range slots {
		username, err := poolconfigurations.RenderWorker(slot.Username, slot.WorkerTemplate, workerID, workerName)
		if err != nil {
			return nil, nil, err
		}
		password, err := c.secrets.Decrypt(slot.PasswordCiphertext)
		if err != nil {
			return nil, nil, fleeterror.NewInternalError("configuration credential unavailable")
		}
		desired[i] = dto.MiningPool{Priority: uint32(i), URL: slot.URL, Username: username, Password: string(password)}    // #nosec G115 -- configuration has at most three pools.
		expected = append(expected, poolconfigurations.PoolReading{Priority: int32(i), URL: slot.URL, Username: username}) // #nosec G115 -- at most three pools.
	}
	return desired, expected, nil
}

// Readback status is separate from controller-wide write admission. A known
// board application includes its targets and the active step's group members.
// Unknown delivery and unresolved board scope remain controller-wide.
type poolReadbackStatus struct {
	code            string
	installationIDs []int64
}

func (s poolReadbackStatus) forTarget(target poolconfigurations.AssignmentTarget) string {
	if target.Kind == poolconfigurations.TargetInstallation && len(s.installationIDs) > 0 && !slices.Contains(s.installationIDs, target.ID) {
		return ""
	}
	return s.code
}

func poolReadbackWriteStatus(ctx context.Context, q sqlc.Querier, organizationID, deviceID int64) (poolReadbackStatus, error) {
	var result poolReadbackStatus
	conflict := devicewrite.RequireNoConflictingPoolWrites(ctx, q, organizationID, deviceID)
	if conflict == nil {
		return result, nil
	}
	if !fleeterror.IsFailedPreconditionError(conflict) {
		return result, conflict
	}
	result.code = "update_in_progress"
	attempts, err := q.ListUnresolvedDeviceWriteAttempts(ctx, sqlc.ListUnresolvedDeviceWriteAttemptsParams{OrganizationID: organizationID, DeviceID: deviceID})
	if err != nil {
		return result, err
	}
	attempts = slices.DeleteFunc(attempts, func(attempt sqlc.DeviceWriteAttempt) bool {
		return !devicewrite.MayAffectPools(attempt.OperationKind, attempt.CommandType)
	})
	for _, attempt := range attempts {
		if attempt.Status == "unknown" {
			result.code = "write_uncertain"
			return result, nil
		}
	}
	if len(attempts) != 1 {
		return result, nil
	}
	journal, err := q.GetMiningGroupState(ctx, sqlc.GetMiningGroupStateParams{OrganizationID: organizationID, DeviceID: deviceID})
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if journal.OperationKind != "pools" || !journal.AttemptID.Valid || journal.AttemptID.UUID != attempts[0].AttemptID {
		return result, nil
	}
	// Other conflicts must not disappear when a scoped board application runs.
	commands, err := q.ListUnfinishedDeviceWriteCommands(ctx, sqlc.ListUnfinishedDeviceWriteCommandsParams{OrganizationID: organizationID, DeviceID: deviceID})
	if err != nil {
		return result, err
	}
	for _, command := range commands {
		if devicewrite.MayAffectPools("mutation", command) {
			return result, nil
		}
	}
	removals, err := q.ListActivePoolRemovals(ctx, sqlc.ListActivePoolRemovalsParams{OrganizationID: organizationID, DeviceID: deviceID})
	if err != nil || len(removals) > 0 {
		return result, err
	}
	retained, err := q.HasRetainedContainerPoolHandoff(ctx, sqlc.HasRetainedContainerPoolHandoffParams{OrganizationID: organizationID, DeviceID: deviceID})
	if err != nil || retained {
		return result, err
	}
	targets, err := q.ListPoolGroupAttemptTargets(ctx, sqlc.ListPoolGroupAttemptTargetsParams{OrganizationID: organizationID, PhysicalAttemptID: journal.AttemptID})
	if err != nil {
		return result, err
	}
	if len(targets) == 0 {
		return result, nil
	}
	if journal.Step.Valid {
		installations, err := poolStepInstallations(ctx, q, journal)
		if err != nil || installations == nil {
			return result, err
		}
		result.installationIDs = installations
	}
	for _, target := range targets {
		result.installationIDs = append(result.installationIDs, target.TargetID)
	}
	return result, nil
}

// Use the saved membership: live observations can change during an unfinished
// step. A nil result means the scope cannot be established completely.
// An empty slice means the step affects no boards.
func poolStepInstallations(ctx context.Context, q sqlc.Querier, journal sqlc.ContainerMiningGroupState) ([]int64, error) {
	var step struct {
		AffectedMACs []string `json:"affected_macs"`
	}
	if err := json.Unmarshal(journal.Step.RawMessage, &step); err != nil || step.AffectedMACs == nil {
		return nil, nil //nolint:nilerr // Unreadable step scope retains controller-wide update status.
	}
	if len(step.AffectedMACs) == 0 {
		return []int64{}, nil
	}
	boards, err := q.ListPoolAffectedBoards(ctx, sqlc.ListPoolAffectedBoardsParams{OrgID: journal.OrganizationID, ID: journal.DeviceID, MacAddresses: step.AffectedMACs})
	if err != nil {
		return nil, err
	}
	found := make(map[string]bool, len(boards))
	installations := make([]int64, 0, len(boards))
	for _, board := range boards {
		if found[board.MacAddress] {
			return nil, nil
		}
		found[board.MacAddress] = true
		installations = append(installations, board.InstallationID)
	}
	for _, mac := range step.AffectedMACs {
		if !found[mac] {
			return nil, nil
		}
	}
	return installations, nil
}

func hasSV2StoredSlot(slots []poolconfigurations.StoredSlot) bool {
	for _, slot := range slots {
		if sv2.IsSV2URL(slot.URL) {
			return true
		}
	}
	return false
}

func reviewedBindingUsesSV2Bridge(raw string) bool {
	if raw == "" {
		return false
	}
	var b Binding
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return false
	}
	return b.SV2Bridge
}

func (c *Checker) resolveSV2Desired(ctx context.Context, orgID int64, sv2Bridged bool, minerIP string, slots []poolconfigurations.StoredSlot, desired []dto.MiningPool) ([]dto.MiningPool, map[int]string) {
	verifyDesired := slices.Clone(desired)
	if !sv2Bridged || c.sv2Bridge == nil {
		return verifyDesired, nil
	}
	translatedURLs := make(map[int]string)
	for i, slot := range slots {
		if sv2.IsSV2URL(slot.URL) {
			localURL, localPass, ok, err := c.sv2Bridge.ExpectedEndpoint(ctx, orgID, slot.URL, slot.Username, minerIP)
			if err == nil && ok {
				verifyDesired[i].URL = localURL
				verifyDesired[i].Password = localPass
				translatedURLs[i] = localURL
			}
		}
	}
	return verifyDesired, translatedURLs
}

func markSV2TranslatedReadings(reported []poolconfigurations.PoolReading, translatedURLs map[int]string) {
	for i := range reported {
		if localURL, ok := translatedURLs[int(reported[i].Priority)]; ok && reported[i].URL == localURL {
			reported[i].SV2Translated = true
		}
	}
}
