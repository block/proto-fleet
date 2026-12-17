package poolapplications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// RunReadbacks is an internal, read-only hardware observer. It never restores a
// human session or authorizes a write. Account visibility is checked on reads.
// Durable leases bound work across replicas; each controller is read once per pass.
func (c *Checker) RunReadbacks(ctx context.Context) {
	q := db.NewFailoverResettingQuerier(db.NewRetryDB(c.conn))
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var nextRegistration time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if time.Now().After(nextRegistration) {
			if err := q.RegisterPoolReadbackControllers(ctx); err != nil {
				slog.WarnContext(ctx, "unable to register pool readback controllers")
				continue
			}
			nextRegistration = time.Now().Add(time.Minute)
		}
		ids, err := q.ClaimPoolReadbackControllers(ctx)
		if err != nil {
			slog.WarnContext(ctx, "unable to claim pool readback controllers")
			continue
		}
		var pending sync.WaitGroup
		for _, id := range ids {
			pending.Go(func() {
				checkCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
				defer cancel()
				checkErr := c.checkControllerPoolsSafely(checkCtx, id)
				if checkErr != nil {
					slog.WarnContext(ctx, "pool readback did not complete", "device_id", id)
				}
				if err := q.FinishPoolReadbackController(ctx, sqlc.FinishPoolReadbackControllerParams{DeviceID: id, Failed: checkErr != nil}); err != nil {
					slog.WarnContext(ctx, "unable to schedule pool readback", "device_id", id)
				}
			})
		}
		pending.Wait()
	}
}

// CheckControllerPools shares one fresh observation across current installations.
// Binding locks span I/O and persistence, excluding assignment and ownership changes.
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
	err = c.writes.WithHostObservation(ctx, orgID, deviceID, runtime.Epoch, func(ctx context.Context) error {
		return c.writes.WithBindingTransaction(ctx, func(ctx context.Context, q sqlc.Querier) error {
			target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: deviceID, DeviceID: deviceID}
			if err := lockPoolBindings(ctx, q, scope, []poolconfigurations.AssignmentTarget{target}, true); err != nil {
				return err
			}
			ids, err := q.ListPoolReadbackInstallations(ctx, deviceID)
			if err != nil {
				return err
			}
			boards, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: orgID, InstallationIds: ids})
			if err != nil {
				return err
			}
			if len(boards) == 0 {
				return nil
			}
			var observed sdk.MiningGroupResult
			var whole boardPoolReadback
			if err := c.writes.WithBindingObservation(ctx, deviceID, func(sqlc.Querier) error { return nil }, func(ctx context.Context) error {
				miner, err := c.miners.GetMinerForCommand(ctx, deviceID)
				if err != nil {
					return nil //nolint:nilerr // Store unavailable without exposing driver errors.
				}
				groups, ok := miner.(sdk.DeviceMiningGroups)
				if !ok {
					return nil
				}
				observed, err = groups.MiningGroups(ctx, sdk.MiningGroupRequest{Action: "observe"})
				if err != nil {
					observed = sdk.MiningGroupResult{}
					return nil //nolint:nilerr // Store unavailable without exposing driver errors.
				}
				macs := make([]string, 0, len(boards))
				for _, b := range boards {
					macs = append(macs, b.MacAddress)
				}
				observed = sdk.WithDefaultMiningPools(observed, func() (sdk.MiningGroup, error) { return sdk.ReadDefaultMiningGroup(ctx, groups) }, macs...)
				if wholeContainerPoolMode(observed) {
					whole = readCurrentPoolStack(ctx, miner)
				}
				return nil
			}); err != nil {
				return err
			}
			unavailable = !observed.Supported || observed.Pending || observed.Suspended
			conflict := devicewrite.RequireNoConflictingPoolWrites(ctx, q, orgID, deviceID)
			if conflict != nil && !fleeterror.IsFailedPreconditionError(conflict) {
				return conflict
			}
			uncertain := conflict != nil
			wholeChecks := map[string]poolconfigurations.CheckResult{}
			for _, board := range boards {
				if err := c.saveBoardReadback(ctx, q, scope, board, observed, whole, uncertain, wholeChecks); err != nil {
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

func (c *Checker) saveBoardReadback(ctx context.Context, q sqlc.Querier, scope poolconfigurations.Scope, board sqlc.ListPoolSelectionBoardsRow, observed sdk.MiningGroupResult, whole boardPoolReadback, uncertain bool, wholeChecks map[string]poolconfigurations.CheckResult) error {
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
			if work.State == "pending" || work.State == stateApplying {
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

	if assigned && target.Kind == poolconfigurations.TargetDevice && board.Ready && wholeContainerPoolMode(observed) {
		result, ok := wholeChecks[a.ConfigurationID]
		if !ok {
			slots, err := poolconfigurations.RenderAssignmentSlots(ctx, q, scope, a, c.reviewer)
			if err != nil {
				return err
			}
			desired := make([]dto.MiningPool, len(slots))
			for i, slot := range slots {
				password, err := c.secrets.Decrypt(slot.PasswordCiphertext)
				if err != nil {
					return fleeterror.NewInternalError("configuration credential unavailable")
				}
				desired[i] = dto.MiningPool{Priority: uint32(i), URL: slot.URL, Username: slot.Username, Password: string(password)} // #nosec G115 -- at most three pools.
			}
			result.State, result.ResultCode = resultUnverified, removalReadbackUnavailable
			err = c.writes.WithBindingObservation(ctx, board.DeviceID, func(sqlc.Querier) error { return nil }, func(ctx context.Context) error {
				miner, err := c.miners.GetMinerForCommand(ctx, board.DeviceID)
				if err != nil {
					return nil //nolint:nilerr // Driver errors can contain credentials.
				}
				result.State, result.ResultCode, result.Reported = readPools(ctx, miner, desired)
				result.ReadbackAvailable = result.State != resultUnverified || len(result.Reported) > 0
				return nil
			})
			if err != nil {
				return err
			}
			if result.ResultCode == codeReadbackUnavailable {
				result.ResultCode = removalReadbackUnavailable
			}
			wholeChecks[a.ConfigurationID] = result
		}
		state, code, readback.Pools = result.State, result.ResultCode, result.Reported
		observedAt = sql.NullTime{Time: time.Now(), Valid: result.ReadbackAvailable}
	}

	if uncertain && assigned {
		if state == resultVerified {
			state = resultUnverified
		}
		code = codeWriteUncertain
	}
	expectedJSON, err := json.Marshal(expected)
	if err != nil {
		return fleeterror.NewInternalError("encode pool evidence")
	}
	reportedJSON, err := json.Marshal(readback.Pools)
	if err != nil {
		return fleeterror.NewInternalError("encode pool evidence")
	}
	if assigned {
		if err := q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{OrganizationID: scope.OrganizationID, TargetKind: target.Kind, TargetID: target.ID, AssignmentVersion: version, State: state, ResultCode: code}); err != nil {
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
			if err := saveExplicitBoardReadback(ctx, q, p, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: board.InstallationID, DeviceID: target.DeviceID}, configID, version, result); err != nil {
				return err
			}
		}
		return nil
	}
	expected, err := json.Marshal(result.Expected)
	if err != nil {
		return fleeterror.NewInternalError("encode pool evidence")
	}
	reported, err := json.Marshal(result.Reported)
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
