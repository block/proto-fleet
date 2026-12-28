package poolapplications

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

const readbackWorkers = 16

// RunReadbacks is an internal, read-only hardware observer. It never restores a
// human session or authorizes a write. Account visibility is checked on reads.
// Durable leases bound work across replicas; each controller has at most one active readback lease.

func (c *Checker) RunReadbacks(ctx context.Context) {
	c.runReadbacks(ctx, c.checkControllerPoolsSafely)
}

func (c *Checker) runReadbacks(ctx context.Context, check func(context.Context, int64) error) {
	q := db.NewFailoverResettingQuerier(db.NewRetryDB(c.conn))
	register := func() {
		if err := q.RegisterPoolReadbackControllers(ctx); err != nil {
			slog.WarnContext(ctx, "unable to register pool readback controllers")
		}
	}
	register()
	var pending sync.WaitGroup
	for range readbackWorkers {
		pending.Go(func() { runReadbackWorker(ctx, q, check) })
	}
	defer pending.Wait()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			register()
		}
	}
}

func runReadbackWorker(ctx context.Context, q sqlc.Querier, check func(context.Context, int64) error) {
	for ctx.Err() == nil {
		ids, err := q.ClaimPoolReadbackControllers(ctx)
		if err != nil {
			slog.WarnContext(ctx, "unable to claim pool readback controllers")
		}
		if err != nil || len(ids) == 0 {
			// Poll only while idle. Ready controllers do not wait for a timer
			// or for another worker's hardware read to finish.
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		id := ids[0] // Each worker leases only the controller it can run now.
		checkCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		checkErr := check(checkCtx, id)
		cancel()
		if checkErr != nil {
			slog.WarnContext(ctx, "pool readback did not complete", "device_id", id)
		}
		if err := q.FinishPoolReadbackController(ctx, sqlc.FinishPoolReadbackControllerParams{DeviceID: id, Failed: checkErr != nil}); err != nil {
			slog.WarnContext(ctx, "unable to schedule pool readback", "device_id", id)
		}
	}
}

// CheckControllerPools reads hardware without holding an organization lock.
// A changed snapshot invalidates the entire observation before publication.
func (c *Checker) CheckControllerPools(ctx context.Context, deviceID int64) error {
	q := db.NewFailoverResettingQuerier(db.NewRetryDB(c.conn))
	orgID, err := q.GetPoolReadbackController(ctx, deviceID)
	if err != nil {
		return err
	}
	runtime, err := q.GetPoolConfigurationRuntime(ctx, sqlc.GetPoolConfigurationRuntimeParams{OrgID: orgID, ID: deviceID})
	if err != nil {
		return err
	}
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	unavailable := false
	err = c.writes.WithHostObservation(ctx, orgID, deviceID, runtime.Epoch, func(ctx context.Context) (err error) {
		// Recover before WithHostObservation finishes its durable admission.
		defer func() {
			if recover() != nil {
				err = fleeterror.NewInternalError("pool readback failed")
			}
		}()
		var snapshot []byte
		var boards []sqlc.ListPoolSelectionBoardsRow
		var desired []dto.MiningPool
		var wholeSlots []poolconfigurations.StoredSlot
		var wholeSV2Bridged bool
		var wholeConfiguration string
		target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: deviceID, DeviceID: deviceID}
		err = c.writes.WithBindingUpdateTransaction(ctx, func(ctx context.Context, q sqlc.Querier) error {
			if err := lockPoolBindings(ctx, q, scope, []poolconfigurations.AssignmentTarget{target}, true); err != nil {
				return err
			}
			ids, err := q.ListPoolReadbackInstallations(ctx, deviceID)
			if err != nil {
				return err
			}
			boards, err = q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: orgID, InstallationIds: ids})
			if err != nil {
				return err
			}
			desired, wholeSlots, wholeSV2Bridged, wholeConfiguration = nil, nil, false, ""
			a, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: orgID, TargetKind: target.Kind, TargetID: target.ID})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && !a.RetiredAt.Valid {
				if a.OperationID.Valid {
					work, err := q.GetPoolConfigurationWork(ctx, sqlc.GetPoolConfigurationWorkParams{OrganizationID: orgID, OperationID: a.OperationID.String, TargetKind: target.Kind, TargetID: target.ID})
					if err != nil {
						return err
					}
					wholeSV2Bridged = reviewedBindingUsesSV2Bridge(work.ReviewedBinding)
				}
				revision, err := q.GetPoolConfigurationRevision(ctx, sqlc.GetPoolConfigurationRevisionParams{OrganizationID: orgID, AccountID: a.AccountID, ConfigurationID: a.ConfigurationID, RevisionID: a.RevisionID})
				if err != nil {
					return err
				}
				rawSlots, err := poolconfigurations.DecodeSlots(revision.Slots)
				if err != nil {
					return err
				}
				slots, err := poolconfigurations.RenderAssignmentSlots(ctx, q, scope, a, c.reviewer)
				if err != nil {
					return err
				}
				wholeSlots = rawSlots
				wholeConfiguration = a.ConfigurationID
				desired = nil
				for i, slot := range slots {
					password, err := c.secrets.Decrypt(slot.PasswordCiphertext)
					if err != nil {
						return fleeterror.NewInternalError("configuration credential unavailable")
					}
					desired = append(desired, dto.MiningPool{Priority: uint32(i), URL: slot.URL, Username: slot.Username, Password: string(password)}) // #nosec G115 -- at most three pools.
				}
			}
			snapshot, err = q.GetPoolReadbackSnapshot(ctx, deviceID)
			return err
		})
		if err != nil || len(boards) == 0 {
			return err
		}
		var observed sdk.MiningGroupResult
		var whole boardPoolReadback
		wholeChecks := map[string]poolconfigurations.CheckResult{}
		err = c.writes.WithBindingObservation(ctx, deviceID, func(sqlc.Querier) error { return nil }, func(ctx context.Context) error {
			miner, err := c.miners.GetMinerForCommand(ctx, deviceID)
			if err != nil {
				return nil //nolint:nilerr // Persist unavailable without driver details.
			}
			groups, ok := miner.(sdk.DeviceMiningGroups)
			if !ok {
				return nil
			}
			observed, err = groups.MiningGroups(ctx, sdk.MiningGroupRequest{Action: "observe"})
			if err != nil {
				observed = sdk.MiningGroupResult{}
				return nil //nolint:nilerr // Driver errors can contain credentials.
			}
			macs := make([]string, 0, len(boards))
			for _, b := range boards {
				macs = append(macs, b.MacAddress)
			}
			observed = sdk.WithDefaultMiningPools(observed, func() (sdk.MiningGroup, error) {
				group, err := sdk.ReadDefaultMiningGroup(ctx, groups)
				unavailable = err != nil
				return group, err
			}, macs...)
			if wholeContainerPoolMode(observed) {
				whole = readCurrentPoolStack(ctx, miner)
				if wholeConfiguration != "" {
					var minerIP string
					if wholeSV2Bridged && c.sv2Bridge != nil && hasSV2StoredSlot(wholeSlots) {
						minerIP = string(miner.GetConnectionInfo().IPAddress)
					}
					verifyDesired, translatedURLs := c.resolveSV2Desired(ctx, orgID, wholeSV2Bridged, minerIP, wholeSlots, desired)
					result := poolconfigurations.CheckResult{}
					result.State, result.ResultCode, result.Reported = readPools(ctx, miner, verifyDesired)
					markSV2TranslatedReadings(result.Reported, translatedURLs)
					result.ReadbackAvailable = result.State != resultUnverified || len(result.Reported) > 0
					if result.ResultCode == codeReadbackUnavailable {
						result.ResultCode = removalReadbackUnavailable
					}
					wholeChecks[wholeConfiguration] = result
					unavailable = !result.ReadbackAvailable
				}
				unavailable = unavailable || !whole.Available
			}
			// Missing board evidence is saved per board; it must not back off siblings.
			return nil
		})
		if err != nil {
			return err
		}
		unavailable = unavailable || !observed.Supported || observed.Pending || observed.Suspended
		return c.writes.WithBindingUpdateTransaction(ctx, func(ctx context.Context, q sqlc.Querier) error {
			if err := lockPoolBindings(ctx, q, scope, []poolconfigurations.AssignmentTarget{target}, true); err != nil {
				return err
			}
			current, err := q.GetPoolReadbackSnapshot(ctx, deviceID)
			if err != nil {
				return err
			}
			if !bytes.Equal(snapshot, current) {
				return fleeterror.NewUnavailableErrorf("pool readback binding changed")
			}
			writeStatus, err := poolReadbackWriteStatus(ctx, q, orgID, deviceID)
			if err != nil {
				return err
			}
			boundaries, err := q.ListPoolReadbackBoundaries(ctx, deviceID)
			if err != nil {
				return err
			}
			settled := map[int64]bool{}
			for _, b := range boundaries {
				settled[b.InstallationID] = b.Settled.Valid && b.Settled.Bool
			}
			owners := map[int64]bool{}
			savedWhole := map[string]bool{}
			for _, board := range boards {
				if !settled[board.InstallationID] {
					if err := q.DeleteHashboardReadback(ctx, board.InstallationID); err != nil {
						return err
					}
					continue
				}
				if wholeContainerPoolMode(observed) {
					allowed, checked := owners[board.AccountID]
					if !checked {
						devices, err := q.ListPoolEquipmentAssignments(ctx, sqlc.ListPoolEquipmentAssignmentsParams{OrganizationID: orgID, AccountID: sql.NullInt64{Int64: board.AccountID, Valid: board.AccountID != 0}, DeviceIds: []int64{deviceID}})
						if err != nil {
							return err
						}
						allowed = len(devices) == 1
						owners[board.AccountID] = allowed
					}
					if !allowed {
						if err := q.DeleteHashboardReadback(ctx, board.InstallationID); err != nil {
							return err
						}
						continue
					}
				}
				if err := c.saveBoardReadback(ctx, q, scope, board, observed, whole, writeStatus.forTarget(poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: board.InstallationID, DeviceID: board.DeviceID}), wholeChecks, savedWhole); err != nil {
					return err
				}
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	if unavailable {
		return fleeterror.NewUnavailableErrorf("pool readback unavailable")
	}
	return nil
}

func (c *Checker) saveBoardReadback(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, board sqlc.ListPoolSelectionBoardsRow, observed sdk.MiningGroupResult, whole boardPoolReadback, writeStatus string, wholeChecks map[string]poolconfigurations.CheckResult, savedWhole map[string]bool) error {
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: board.InstallationID, DeviceID: board.DeviceID}
	a, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	assigned := err == nil && !a.RetiredAt.Valid
	// Only consider a whole-container assignment for its current owner.
	if !assigned && wholeContainerPoolMode(observed) {
		deviceAssignment, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: scope.OrganizationID, TargetKind: poolconfigurations.TargetDevice, TargetID: board.DeviceID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && !deviceAssignment.RetiredAt.Valid && deviceAssignment.AccountID.Int64 == board.AccountID {
			a = deviceAssignment
			assigned = true
			target.Kind = poolconfigurations.TargetDevice
			target.ID = board.DeviceID
		}
	}
	if assigned && a.AccountID.Int64 != board.AccountID {
		return nil
	}
	version, configuration := int64(0), ""
	expected := []poolconfigurations.PoolReading{}
	if assigned {
		version, configuration = a.Version, a.ConfigurationID
		if a.OperationID.Valid {
			work, err := q.GetPoolConfigurationWork(ctx, sqlc.GetPoolConfigurationWorkParams{OrganizationID: scope.OrganizationID, OperationID: a.OperationID.String, TargetKind: target.Kind, TargetID: target.ID})
			if err != nil {
				return err
			}
			if work.State == "pending" || work.State == stateApplying || work.State == "failed" {
				return nil
			}
		}
		slots, err := poolconfigurations.RenderAssignmentSlots(ctx, q, scope, a, c.reviewer)
		if err != nil {
			return err
		}
		for i, slot := range slots {
			expected = append(expected, poolconfigurations.PoolReading{Priority: int32(i), URL: slot.URL, Username: slot.Username}) // #nosec G115 -- at most three pools.
		}

	}
	readback := reportedBoardPools(observed, board.MacAddress)
	if wholeContainerPoolMode(observed) {
		readback = whole
	}
	if !board.Ready || assigned && target.Kind == poolconfigurations.TargetInstallation && wholeContainerPoolMode(observed) {
		readback = boardPoolReadback{}
	}
	state, code := "unavailable", removalReadbackUnavailable
	if assigned {
		state = resultUnverified
	}
	observedAt := sql.NullTime{}
	if readback.Available {
		observedAt = sql.NullTime{Time: time.Now(), Valid: true}
		state, code = "", ""
		if len(readback.Pools) > 0 {
			state = stateDeviceConfiguration
		}
		if wholeContainerPoolMode(observed) {
			state = stateContainerConfiguration
		}
		if assigned {
			state = resultVerified
			if readback.UnsupportedPolicy || !slices.Equal(readback.Pools, expected) {
				state, code = resultDifferent, codeSettingsDiffer
			}
		}
	}

	if assigned && target.Kind == poolconfigurations.TargetDevice && wholeContainerPoolMode(observed) {
		result := wholeChecks[a.ConfigurationID]
		// The controller result is independent of any individual board's readiness.
		if !savedWhole[a.ConfigurationID] {
			state, code := result.State, result.ResultCode
			if writeStatus != "" {
				code = writeStatus
			}
			if _, err := q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{OrganizationID: scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID, AssignmentVersion: version, State: state, ResultCode: code}); err != nil {
				return err
			}
			savedWhole[a.ConfigurationID] = true
		}
		if board.Ready {
			state, code, readback.Pools = result.State, result.ResultCode, result.Reported
			observedAt = sql.NullTime{Time: time.Now(), Valid: result.ReadbackAvailable}
		}
	}

	if writeStatus != "" {
		code = writeStatus
	}
	expectedJSON, err := json.Marshal(expected)
	if err != nil {
		return fleeterror.NewInternalError("encode pool evidence")
	}
	reportedJSON, err := json.Marshal(poolconfigurations.PublicPoolReadings(readback.Pools))
	if err != nil {
		return fleeterror.NewInternalError("encode pool evidence")
	}
	if assigned && target.Kind != poolconfigurations.TargetDevice {
		if _, err := q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{OrganizationID: scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID, AssignmentVersion: version, State: state, ResultCode: code}); err != nil {
			return err
		}
	}
	if err := q.SaveHashboardReadback(ctx, sqlc.SaveHashboardReadbackParams{OrganizationID: scope.OrganizationID, InstallationID: board.InstallationID, AccountID: board.AccountID, AssignmentVersion: version, ConfigurationID: configuration, State: state, ResultCode: code, Expected: expectedJSON, Reported: reportedJSON, ObservedAt: observedAt}); err != nil {
		return err
	}
	return nil
}

// Explicit checks update the same cache as scheduled observations.
func saveExplicitBoardReadback(ctx context.Context, q sqlc.Querier, p poolconfigurations.Principal, target poolconfigurations.AssignmentTarget, configID string, version int64, result poolconfigurations.CheckResult) error {
	if target.Kind == poolconfigurations.TargetDevice {
		ids, err := q.ListPoolReadbackInstallations(ctx, target.DeviceID)
		if err != nil {
			return err
		}
		boards, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: p.Scope.OrganizationID, InstallationIds: ids})
		if err != nil {
			return err
		}
		for _, board := range boards {
			if board.AccountID != p.Scope.AccountID {
				continue
			}
			// Separate board assignments take precedence over container intent.
			assignment, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: p.Scope.OrganizationID, TargetKind: poolconfigurations.TargetInstallation, TargetID: board.InstallationID})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && !assignment.RetiredAt.Valid {
				continue
			}
			boardResult := result
			if !board.Ready {
				// Controller verification does not establish this board's readiness.
				boardResult.State, boardResult.ResultCode = codeUnavailable, removalReadbackUnavailable
				if configID != "" {
					boardResult.State = resultUnverified
				}
				boardResult.ReadbackAvailable = false
				boardResult.Reported = nil
			}
			if err := saveExplicitBoardReadback(ctx, q, p, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: board.InstallationID, DeviceID: target.DeviceID}, configID, version, boardResult); err != nil {
				return err
			}
		}
		return nil
	}
	// Explicit checks can inspect hardware while lifecycle work remains open.
	// Do not publish that evidence to the portal until ownership has settled.
	boundaries, err := q.ListPoolReadbackBoundaries(ctx, target.DeviceID)
	if err != nil {
		return err
	}
	for _, boundary := range boundaries {
		if boundary.InstallationID == target.ID && (!boundary.Settled.Valid || !boundary.Settled.Bool) {
			return q.DeleteHashboardReadback(ctx, target.ID)
		}
	}
	expected, err := json.Marshal(result.Expected)
	if err != nil {
		return fleeterror.NewInternalError("encode pool evidence")
	}
	reported, err := json.Marshal(poolconfigurations.PublicPoolReadings(result.Reported))
	if err != nil {
		return fleeterror.NewInternalError("encode pool evidence")
	}
	observed := sql.NullTime{Time: result.CheckedAt, Valid: result.ReadbackAvailable}
	return q.SaveHashboardReadback(ctx, sqlc.SaveHashboardReadbackParams{OrganizationID: p.Scope.OrganizationID, InstallationID: target.ID, AccountID: p.Scope.AccountID, AssignmentVersion: version, ConfigurationID: configID, State: result.State, ResultCode: result.ResultCode, Expected: expected, Reported: reported, ObservedAt: observed})
}

// Driver panics must not terminate the server or expose driver arguments.
func (c *Checker) checkControllerPoolsSafely(ctx context.Context, deviceID int64) (err error) {
	defer func() {
		if recover() != nil {
			err = fleeterror.NewInternalError("pool readback failed")
		}
	}()
	return c.CheckControllerPools(ctx, deviceID)
}
