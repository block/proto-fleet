package mininggroups

import (
	"context"
	"database/sql"
	"errors"

	"github.com/block/proto-fleet/server/generated/sqlc"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
)

const activationRetryTimeoutMessage = "Fleet stopped retrying activation after five minutes. The controller outcome is unconfirmed. Check its mining-group state and resolve any reported prerequisite before trying again."

const activationPreparationTimeoutMessage = "Activation preparation timed out after five minutes. Fleet did not send the activation request. Check the controller connection and stop any remaining mining, including isolated boards, then try again."

// Expire preparation and activation retries before controller I/O or prerequisite checks. A failed
// read, stale inventory, or lost stop reply must not prevent timeout cleanup.
// A confirmed success continues through the existing verification workflow.
func (s *Service) expireActivation(ctx context.Context, initial sqlc.ContainerMiningGroupState) (bool, error) {
	if initial.OperationKind != operationActivate {
		return false, nil
	}
	// Avoid a second binding transaction on normal reconciliation passes.
	deadline, err := s.queries.GetMiningGroupActivationDeadline(ctx, initial.AttemptID.UUID)
	if err != nil || !deadline.Expired {
		return false, err
	}
	var ended bool
	err = s.writes.WithBindingUpdateTransaction(ctx, func(ctx context.Context, q sqlc.Querier) error {
		if _, err := q.LockPoolEquipmentOrganization(ctx, initial.OrganizationID); err != nil {
			return err
		}
		// No dispatch admission: a changed route must not prevent database cleanup.
		return s.writes.WithBindingObservation(ctx, initial.DeviceID, func(sqlc.Querier) error { return nil }, func(ctx context.Context) error {
			if _, err := q.LockDeviceWriteFenceRecord(ctx, sqlc.LockDeviceWriteFenceRecordParams{OrganizationID: initial.OrganizationID, DeviceID: initial.DeviceID}); err != nil {
				return err
			}
			row, err := q.LockMiningGroupState(ctx, sqlc.LockMiningGroupStateParams{OrganizationID: initial.OrganizationID, DeviceID: initial.DeviceID})
			if err != nil {
				return err
			}
			if row.AttemptID != initial.AttemptID || !active(row.Status) {
				return nil
			}
			ended, err = s.expireLockedActivation(ctx, q, row)
			return err
		})
	})
	return ended, err
}

// Recheck dispatch history under the same binding and journal locks as workers.
func (s *Service) expireLockedActivation(ctx context.Context, q sqlc.Querier, row sqlc.ContainerMiningGroupState) (bool, error) {
	if row.OperationKind != operationActivate {
		return false, nil
	}
	deadline, err := q.GetMiningGroupActivationDeadline(ctx, row.AttemptID.UUID)
	if err != nil || !deadline.Expired {
		return false, err
	}
	dispatched := deadline.Dispatched
	if row.Step.Valid && !dispatched {
		unsent, err := q.MiningGroupStepIsUnsent(ctx, sqlc.MiningGroupStepIsUnsentParams{StepKey: row.StepKey.UUID, AttemptID: row.AttemptID.UUID})
		if err != nil {
			return false, err
		}
		dispatched = !unsent
	}
	// An enabled observation with no outstanding request can continue verification.
	var observed sdk.MiningGroupResult
	if err := decode(row.Observed, &observed); err != nil {
		return false, err
	}
	if observed.Enabled && !row.Step.Valid {
		return false, nil
	}
	handoff, err := q.GetMiningGroupPoolHandoff(ctx, sqlc.GetMiningGroupPoolHandoffParams{OrganizationID: row.OrganizationID, DeviceID: row.DeviceID, OperationID: row.OperationID.UUID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err == nil {
		var capture activationPoolCapture
		if err := decode(handoff.Captured, &capture); err != nil {
			return false, err
		}
		if capture.Confirmed || handoff.CompletedAt.Valid {
			return false, nil
		}
	}
	message, resultCode, outcome := activationPreparationTimeoutMessage, "activation_preparation_timeout", "not_sent"
	if dispatched {
		message, resultCode, outcome = activationRetryTimeoutMessage, "activation_retry_timeout", "unconfirmed"
	}
	writeOutcome, err := encode(map[string]string{"activation": outcome, "reason": resultCode, "stop_outcome": "unconfirmed"})
	if err != nil {
		return false, err
	}
	if err := q.FinishPoolGroupAttempt(ctx, sqlc.FinishPoolGroupAttemptParams{OrganizationID: row.OrganizationID, PhysicalAttemptID: row.AttemptID, State: "failed", ResultCode: resultCode}); err != nil {
		return false, err
	}
	// The stop command can still take effect. Resolve Fleet's reservation without
	// claiming that stop completed or restarting mining to undo it.
	n, err := q.FinishDeviceWriteAttempt(ctx, sqlc.FinishDeviceWriteAttemptParams{AttemptID: row.AttemptID.UUID, Status: "resolved", WriteOutcome: writeOutcome})
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, sql.ErrNoRows
	}
	if err := recordOutcomeActivity(ctx, q, row, "failed"); err != nil {
		return false, err
	}
	row.Step = pqtype.NullRawMessage{}
	row.StepKey = uuid.NullUUID{}
	row.ControllerOperationID = ""
	row.Status = "failed"
	row.Message = message
	return true, save(ctx, q, row)
}

// Persist confirmation with the successful receipt, before waiting for readback.
func (s *Service) confirmActivation(ctx context.Context, q sqlc.Querier, row sqlc.ContainerMiningGroupState) error {
	capture, _, err := s.activationPoolCapture(ctx, q, row)
	if err != nil {
		return err
	}
	capture.Confirmed = true
	encoded, err := encode(capture)
	if err != nil {
		return err
	}
	return q.UpdateMiningGroupPoolHandoffCapture(ctx, sqlc.UpdateMiningGroupPoolHandoffCaptureParams{OrganizationID: row.OrganizationID, DeviceID: row.DeviceID, OperationID: row.OperationID.UUID, Captured: encoded})
}
