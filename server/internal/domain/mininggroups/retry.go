package mininggroups

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
)

// The HA runtime owns execution. After each pass, check preparation expiry
// before scheduling retries. Dispatched controller work retains its reservation.
func (s *Service) reconcileScheduled(ctx context.Context, row sqlc.ListMiningGroupControllersRow) error {
	return s.reconcileScheduledWithTimeout(ctx, row, reconciliationTimeout)
}

func (s *Service) reconcileScheduledWithTimeout(ctx context.Context, row sqlc.ListMiningGroupControllersRow, timeout time.Duration) error {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	var err error
	if row.Readiness {
		err = s.refreshAllocationReadiness(callCtx, row.OrganizationID, row.DeviceID, row.DeviceIdentifier)
	} else {
		err = s.Reconcile(callCtx, row.OrganizationID, row.DeviceID, row.DeviceIdentifier)
	}
	cancel()
	if ctx.Err() != nil {
		return err
	}
	var preparationCleanupFailed bool
	if !row.Readiness {
		// A controller read can cross the preparation deadline. Recheck after
		// its transaction closes, before scheduling another retry. Use a fresh
		// context because the controller call may have exhausted its timeout.
		cleanupCtx, stopCleanup := context.WithTimeout(ctx, 5*time.Second)
		current, cleanupErr := s.queries.GetMiningGroupState(cleanupCtx, sqlc.GetMiningGroupStateParams{OrganizationID: row.OrganizationID, DeviceID: row.DeviceID})
		if cleanupErr == nil && current.AttemptID == row.AttemptID && active(current.Status) {
			_, cleanupErr = s.expireActivation(cleanupCtx, current)
		}
		stopCleanup()
		preparationCleanupFailed = cleanupErr != nil
		if cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("expire mining group preparation after reconciliation: %w", cleanupErr))
		}
	}
	// Use the active lifetime, not the expired attempt context, so timeouts and
	// transaction rollbacks also get backoff. HA shutdown cancels both contexts.
	recordCtx, stopRecord := context.WithTimeout(ctx, 5*time.Second)
	defer stopRecord()
	if recordErr := s.queries.ScheduleMiningGroupReconciliation(recordCtx, sqlc.ScheduleMiningGroupReconciliationParams{
		DeviceID: row.DeviceID, OrganizationID: row.OrganizationID, AttemptID: row.AttemptID,
		PreparationCleanupFailed: preparationCleanupFailed, Failed: err != nil, FailureDelayMs: reconciliationFailureDelay(row.RetryCount).Milliseconds(),
	}); recordErr != nil {
		return errors.Join(err, fmt.Errorf("schedule mining group reconciliation: %w", recordErr))
	}
	return err
}

func reconciliationFailureDelay(failures int32) time.Duration {
	// The persisted count is bounded too. Clamp here before shifting so this
	// remains safe even if the schema's bound changes.
	ceiling := min(5*time.Second<<min(max(failures, 0), 7), 5*time.Minute)
	return ceiling*4/5 + time.Duration(rand.Int64N(int64(ceiling/5)+1)) //nolint:gosec // Scheduling jitter is not security-sensitive.
}
