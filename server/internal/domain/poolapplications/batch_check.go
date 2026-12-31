package poolapplications

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// ReadDevicePools shares only an in-request observation, never cached evidence.
// Each controller has its own admission and transaction so a failed controller
// cannot discard another controller's results. Results retain request order.
func (c *Checker) ReadDevicePools(ctx context.Context, p poolconfigurations.Principal, targets []poolconfigurations.AssignmentTarget) []poolconfigurations.CheckResult {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	results := make([]poolconfigurations.CheckResult, len(targets))
	grouped := make(map[int64][]int)
	for i, target := range targets {
		results[i] = poolconfigurations.CheckResult{State: codeUnavailable, ResultCode: removalReadbackUnavailable}
		if target.DeviceID > 0 {
			grouped[target.DeviceID] = append(grouped[target.DeviceID], i)
		}
	}
	jobs := make(chan []int, len(grouped))
	devices := make([]int64, 0, len(grouped))
	for device := range grouped {
		devices = append(devices, device)
	}
	slices.Sort(devices)
	for _, device := range devices {
		jobs <- grouped[device]
	}
	close(jobs)
	var workers sync.WaitGroup
	for range min(poolconfigurations.MaxReadbackControllers, len(grouped)) {
		workers.Go(func() {
			for indices := range jobs {
				if ctx.Err() != nil {
					return
				}
				selection := make([]poolconfigurations.AssignmentTarget, len(indices))
				for i, index := range indices {
					selection[i] = targets[index]
				}
				readings := c.readControllerPoolsSafely(ctx, p, selection)
				for i, reading := range readings {
					results[indices[i]] = reading
				}
			}
		})
	}
	workers.Wait()
	return results
}

// Recover per controller so one faulty driver cannot terminate fleetd or stop
// sibling jobs. Never expose driver messages, panic values, or partial results.
func (c *Checker) readControllerPoolsSafely(ctx context.Context, p poolconfigurations.Principal, targets []poolconfigurations.AssignmentTarget) (readings []poolconfigurations.CheckResult) {
	deviceID := targets[0].DeviceID
	defer func() {
		if recovered := recover(); recovered != nil {
			readings = nil
			slog.ErrorContext(ctx, "panic reading device pools", "device_id", deviceID, "error_type", fmt.Sprintf("%T", recovered))
		}
	}()
	readings, err := c.readControllerPools(ctx, p, targets)
	if err != nil {
		slog.WarnContext(ctx, "failed to read device pools", "device_id", deviceID, "error_type", fmt.Sprintf("%T", err))
		return nil
	}
	return readings
}

type devicePoolBinding struct {
	owner      string
	board      BoardBinding
	assignment sqlc.GetPoolConfigurationAssignmentRow
}

// authorizeDevicePoolRead retains the same physical and ownership locks used by
// explicit verification. Assignment, location and ownership are checked again
// in the non-retrying I/O transaction; an ineligible target never gains access
// merely because a sibling on its controller is authorized.
func (c *Checker) authorizeDevicePoolRead(ctx context.Context, q sqlc.Querier, p poolconfigurations.Principal, targets []poolconfigurations.AssignmentTarget) (sqlc.GetPoolConfigurationRuntimeRow, map[int]devicePoolBinding, error) {
	var runtime sqlc.GetPoolConfigurationRuntimeRow
	current, err := c.library.AuthorizePoolConfiguration(ctx, q, p.AccountID, poolconfigurations.Observe)
	if err != nil {
		return runtime, nil, err
	}
	if current.Scope != p.Scope || current.ActorID != p.ActorID {
		return runtime, nil, fleeterror.NewForbiddenError("equipment access changed")
	}
	if err := lockPoolBindings(ctx, q, p.Scope, targets, true); err != nil {
		return runtime, nil, err
	}
	owners, err := c.reviewer.authority.AuthorizePoolEquipmentBatch(ctx, q, p.Scope, p.ActorID, targets)
	if err != nil {
		return runtime, nil, err
	}
	deviceIDs := []int64{targets[0].DeviceID}
	var installations []int64
	for _, target := range targets {
		if target.Kind == poolconfigurations.TargetInstallation {
			installations = append(installations, target.ID)
		} else {
			deviceIDs = append(deviceIDs, target.ID)
		}
	}
	assignments, err := q.ListActivePoolAssignmentsForTargets(ctx, sqlc.ListActivePoolAssignmentsForTargetsParams{OrganizationID: p.Scope.OrganizationID, DeviceIds: deviceIDs, InstallationIds: installations})
	if err != nil {
		return runtime, nil, err
	}
	assigned := make(map[poolconfigurations.AssignmentTarget]sqlc.ListActivePoolAssignmentsForTargetsRow, len(assignments))
	for _, assignment := range assignments {
		assigned[poolconfigurations.AssignmentTarget{Kind: assignment.TargetKind, ID: assignment.TargetID}] = assignment
	}
	boards, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: p.Scope.OrganizationID, InstallationIds: installations})
	if err != nil {
		return runtime, nil, err
	}
	byID := make(map[int64]BoardBinding, len(boards))
	usesContainerPools := make(map[int64]bool, len(boards))
	for _, board := range boards {
		if board.Ready && board.DeviceID == targets[0].DeviceID {
			usesContainerPools[board.InstallationID] = board.UsesContainerPools
			byID[board.InstallationID] = BoardBinding{InstallationID: board.InstallationID, HashboardID: board.HashboardID, ModuleID: board.ModuleID, Position: board.Position, MAC: board.MacAddress, WorkerName: board.WorkerName, WorkerNameSet: board.WorkerNameSet, WorkerNameMode: board.WorkerNameMode, InheritedWorkerName: board.InheritedWorkerName}
		}
	}
	bindings := make(map[int]devicePoolBinding, len(owners))
	for i, owner := range owners {
		binding := devicePoolBinding{owner: owner}
		assignment, hasAssignment := assigned[poolconfigurations.AssignmentTarget{Kind: targets[i].Kind, ID: targets[i].ID}]
		if !hasAssignment && targets[i].Kind == poolconfigurations.TargetInstallation && usesContainerPools[targets[i].ID] {
			assignment, hasAssignment = assigned[poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: targets[i].DeviceID}]
			// Match GetBoardAssignments: adopted container pools have no board intent.
			hasAssignment = hasAssignment && assignment.OperationID.Valid
		}
		if hasAssignment {
			if assignment.AccountID.Int64 != p.Scope.AccountID || assignment.DeviceID != targets[i].DeviceID {
				continue
			}
			if assignment.WorkState == "pending" || assignment.WorkState == stateApplying {
				continue
			}
			binding.assignment = sqlc.GetPoolConfigurationAssignmentRow{
				OrganizationID: assignment.OrganizationID, TargetKind: assignment.TargetKind, TargetID: assignment.TargetID,
				DeviceID: assignment.DeviceID, ConfigurationID: assignment.ConfigurationID, RevisionID: assignment.RevisionID,
				Version: assignment.Version, OperationID: assignment.OperationID, AccountID: assignment.AccountID,
				UpdatedAt: assignment.UpdatedAt, InheritedWorkerName: assignment.InheritedWorkerName,
			}
		}
		bindings[i] = binding
	}

	for i, binding := range bindings {
		if targets[i].Kind == poolconfigurations.TargetInstallation {
			board, ok := byID[targets[i].ID]
			if !ok {
				delete(bindings, i)
				continue
			}
			binding.board = board
			bindings[i] = binding
		}
	}
	runtime, err = q.GetPoolConfigurationRuntime(ctx, sqlc.GetPoolConfigurationRuntimeParams{OrgID: p.Scope.OrganizationID, ID: targets[0].DeviceID})
	return runtime, bindings, err
}

func (c *Checker) readControllerPools(ctx context.Context, p poolconfigurations.Principal, targets []poolconfigurations.AssignmentTarget) ([]poolconfigurations.CheckResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var initial map[int]devicePoolBinding
	runtime, err := db.WithTransaction(ctx, c.conn, func(q sqlc.Querier) (sqlc.GetPoolConfigurationRuntimeRow, error) {
		r, bindings, err := c.authorizeDevicePoolRead(ctx, q, p, targets)
		initial = bindings
		return r, err
	})
	if err != nil {
		return nil, err
	}
	if len(initial) == 0 {
		return nil, nil
	}
	results := make([]poolconfigurations.CheckResult, len(targets))
	for i := range results {
		results[i] = poolconfigurations.CheckResult{State: codeUnavailable, ResultCode: removalReadbackUnavailable}
	}
	err = c.writes.WithHostObservation(ctx, p.Scope.OrganizationID, targets[0].DeviceID, runtime.Epoch, func(ctx context.Context) error {
		return c.writes.WithBindingTransaction(ctx, func(ctx context.Context, q sqlc.Querier) error {
			runtime, bindings, err := c.authorizeDevicePoolRead(ctx, q, p, targets)
			if err != nil {
				return err
			}
			for i, binding := range bindings {
				if previous, ok := initial[i]; !ok || binding != previous {
					delete(bindings, i)
				}
			}
			if len(bindings) == 0 {
				return nil
			}
			write, err := poolReadbackWriteStatus(ctx, q, p.Scope.OrganizationID, targets[0].DeviceID)
			if err != nil {
				return err
			}
			for i, binding := range bindings {
				results[i].ConfigurationID = binding.assignment.ConfigurationID
				results[i].OperationID = binding.assignment.OperationID.String
				if writeStatus := write.forTarget(targets[i]); writeStatus != "" {
					results[i].ResultCode = writeStatus
				}
			}
			var deviceIDs, installationIDs []int64
			for _, binding := range bindings {
				a := binding.assignment
				if a.ConfigurationID == "" {
					continue
				}
				if a.TargetKind == poolconfigurations.TargetDevice {
					deviceIDs = append(deviceIDs, a.TargetID)
				} else {
					installationIDs = append(installationIDs, a.TargetID)
				}
			}
			expectedSlots := make(map[poolconfigurations.AssignmentTarget][]poolconfigurations.StoredSlot)
			if len(deviceIDs)+len(installationIDs) > 0 {
				rows, err := q.ListPoolReadbackSlots(ctx, sqlc.ListPoolReadbackSlotsParams{OrganizationID: p.Scope.OrganizationID, AccountID: sql.NullInt64{Int64: p.Scope.AccountID, Valid: p.Scope.AccountID != 0}, DeviceID: targets[0].DeviceID, DeviceIds: deviceIDs, InstallationIds: installationIDs})
				if err != nil {
					return err
				}
				for _, row := range rows {
					slots, err := poolconfigurations.DecodeSlots(row.Slots)
					if err != nil {
						return err
					}
					expectedSlots[poolconfigurations.AssignmentTarget{Kind: row.TargetKind, ID: row.TargetID}] = slots
				}
			}
			caps := c.reviewer.capabilities.GetRawCapabilitiesForDevice(ctx, runtime.DriverName, runtime.Manufacturer, runtime.Model)
			err = c.writes.WithBindingObservation(ctx, targets[0].DeviceID, func(sqlc.Querier) error { return nil }, func(ctx context.Context) error {
				miner, err := c.miners.GetMinerForCommand(ctx, targets[0].DeviceID)
				if err != nil {
					slog.WarnContext(ctx, "device unavailable for pool readback", "device_id", targets[0].DeviceID, "error_type", fmt.Sprintf("%T", err))
					return nil
				}
				var observed sdk.MiningGroupResult
				if commonpb.DeviceClass(runtime.DeviceClass) == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER {
					groups, ok := miner.(sdk.DeviceMiningGroups)
					if !ok {
						return nil
					}
					observed, err = groups.MiningGroups(ctx, sdk.MiningGroupRequest{Action: "observe"})
					if err != nil {
						slog.WarnContext(ctx, "mining groups unavailable for pool readback", "device_id", targets[0].DeviceID, "error_type", fmt.Sprintf("%T", err))
						return nil
					}
					var macs []string
					for i, binding := range bindings {
						if targets[i].Kind == poolconfigurations.TargetInstallation {
							macs = append(macs, binding.board.MAC)
						}
					}
					if len(macs) > 0 {
						observed = sdk.WithDefaultMiningPools(observed, func() (sdk.MiningGroup, error) {
							return sdk.ReadDefaultMiningGroup(ctx, groups)
						}, macs...)
					}
				}
				// Hashboards without groups inherit the one whole-container stack.
				// Keep that observation shared across the authorized board selection.
				var whole boardPoolReadback
				wholeRead := false
				readWhole := func() boardPoolReadback {
					if !wholeRead {
						whole = readCurrentPoolStack(ctx, miner, targets[0].DeviceID, wholeContainerPoolMode(observed))
						wholeRead = true
					}
					return whole
				}
				checkedAt := time.Now()
				comparisons := make(map[poolconfigurations.AssignmentTarget]poolconfigurations.CheckResult)
				for i, binding := range bindings {
					if binding.assignment.ConfigurationID != "" {
						target := poolconfigurations.AssignmentTarget{Kind: binding.assignment.TargetKind, ID: binding.assignment.TargetID, DeviceID: binding.assignment.DeviceID}
						if result, ok := comparisons[target]; ok {
							results[i] = result
							continue
						}
						result := poolconfigurations.CheckResult{State: resultUnverified, ResultCode: removalReadbackUnavailable, CheckedAt: checkedAt, ConfigurationID: binding.assignment.ConfigurationID, OperationID: binding.assignment.OperationID.String}
						slots, ok := expectedSlots[poolconfigurations.AssignmentTarget{Kind: target.Kind, ID: target.ID}]
						if !ok {
							return fleeterror.NewFailedPreconditionError("assignment changed; refresh its status")
						}
						workerName := equipmentWorkerName(caps, runtime.WorkerName, runtime.WorkerNameSet, runtime.MacAddress)
						if target.Kind == poolconfigurations.TargetInstallation {
							workerName = boardWorkerName(caps, binding.board)
						}
						desired, expected, err := c.renderExpectedPools(slots, runtime.DeviceIdentifier, workerName)
						if err != nil {
							return err
						}
						result.Expected = expected
						if target.Kind == poolconfigurations.TargetInstallation {
							result.State, result.ResultCode, result.Reported = CheckBoardPools(observed, binding.board.MAC, expected)
						} else if commonpb.DeviceClass(runtime.DeviceClass) != commonpb.DeviceClass_DEVICE_CLASS_CONTAINER || wholeContainerPoolMode(observed) {
							result.State, result.ResultCode, result.Reported = readPools(ctx, miner, desired)
						}
						result.ReadbackAvailable = result.State != resultUnverified || len(result.Reported) > 0
						if result.ResultCode == codeReadbackUnavailable {
							result.ResultCode = removalReadbackUnavailable
						}
						if writeStatus := write.forTarget(target); writeStatus != "" {
							result.ResultCode = writeStatus
						}

						results[i] = result
						comparisons[target] = result
						continue
					}
					var reading boardPoolReadback
					if targets[i].Kind == poolconfigurations.TargetInstallation {
						if wholeContainerPoolMode(observed) {
							reading = readWhole()
						} else {
							reading = reportedBoardPools(observed, binding.board.MAC)
						}
					} else {
						if commonpb.DeviceClass(runtime.DeviceClass) == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER && (!observed.Supported || observed.Enabled || observed.Pending || observed.Suspended) {
							continue
						}
						reading = readWhole()
					}
					if !reading.Available {
						continue
					}
					results[i] = poolconfigurations.CheckResult{ReadbackAvailable: true, UnsupportedPoolSettings: reading.UnsupportedPoolSettings, Reported: reading.Pools, CheckedAt: checkedAt, ResultCode: write.forTarget(targets[i])}
					if targets[i].Kind == poolconfigurations.TargetInstallation && wholeContainerPoolMode(observed) {
						results[i].State = stateContainerConfiguration
					} else if len(reading.Pools) > 0 {
						results[i].State = "device_configuration"
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			// Persist even unavailable reads so details and table recovery agree.
			saved := make(map[poolconfigurations.AssignmentTarget]poolconfigurations.CheckResult)
			for i, binding := range bindings {
				a := binding.assignment
				if a.ConfigurationID == "" {
					continue
				}
				target := poolconfigurations.AssignmentTarget{Kind: a.TargetKind, ID: a.TargetID}
				if result, ok := saved[target]; ok {
					results[i] = result
					continue
				}
				result := results[i]
				if result.State == codeUnavailable {
					result.State = resultUnverified
				}
				observedAt, err := q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{OrganizationID: p.Scope.OrganizationID, TargetKind: a.TargetKind, TargetID: a.TargetID, AssignmentVersion: a.Version, State: result.State, ResultCode: result.ResultCode})
				if err != nil {
					return err
				}
				result.CheckedAt = observedAt
				results[i], saved[target] = result, result
			}
			return nil
		})
	})
	return results, err
}

const stateContainerConfiguration = "container_configuration"

func wholeContainerPoolMode(observed sdk.MiningGroupResult) bool {
	return observed.Supported && !observed.Enabled && !observed.Pending && !observed.Suspended
}

func readCurrentPoolStack(ctx context.Context, miner interfaces.Miner, deviceID int64, checkStored bool) boardPoolReadback {
	pools, err := miner.GetMiningPools(ctx)
	if err != nil {
		slog.WarnContext(ctx, "device pools unavailable for readback", "device_id", deviceID, "error_type", fmt.Sprintf("%T", err))
		return boardPoolReadback{}
	}
	reading := boardPoolReadback{Available: true}
	for _, pool := range pools {
		reading.Pools = append(reading.Pools, poolconfigurations.PoolReading{Priority: pool.Priority, URL: pool.URL, Username: pool.Username})
	}
	slices.SortFunc(reading.Pools, func(a, b poolconfigurations.PoolReading) int { return int(a.Priority) - int(b.Priority) })
	// CT1 omits disabled slots from runtime. Only offer to save a container
	// stack if the stored configuration confirms all its public settings.
	if checkStored && len(reading.Pools) > 0 {
		reading.UnsupportedPoolSettings = !storedStackMatches(ctx, miner, reading.Pools)
	}
	return reading
}

func storedStackMatches(ctx context.Context, miner interfaces.Miner, active []poolconfigurations.PoolReading) bool {
	reader, ok := miner.(interfaces.StoredMiningPoolReader)
	if !ok {
		return false
	}
	stored, err := reader.GetStoredMiningPools(ctx)
	if err != nil || len(stored) != len(active) {
		return false
	}
	slices.SortFunc(stored, func(a, b interfaces.MinerStoredPool) int { return int(a.Priority) - int(b.Priority) })
	for i, pool := range stored {
		if pool.Priority != active[i].Priority || pool.URL != active[i].URL || pool.Username != active[i].Username {
			return false
		}
	}
	return true
}
