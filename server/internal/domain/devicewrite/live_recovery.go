package devicewrite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/runtimepolicy"
	"github.com/google/uuid"
)

// LiveRecoveryPreview binds the exact attempt, fence and linked records.
// Revisions are hashes of persisted rows; command payloads never leave the server.
type LiveRecoveryPreview struct {
	Attempt          sqlc.DeviceWriteAttempt           `json:"attempt"`
	Fence            sqlc.DeviceWriteFence             `json:"fence"`
	DeviceIdentifier string                            `json:"device_identifier"`
	DeviceName       string                            `json:"device_name"`
	Effects          []sqlc.LockLiveRecoveryEffectsRow `json:"effects"`
	PoolRemovalID    uuid.UUID                         `json:"pool_removal_id"`
	Token            string                            `json:"-"`
}

func (s *Service) ListLiveRecovery(ctx context.Context, orgID int64, after uuid.UUID, size int32) ([]sqlc.ListLiveRecoveryCandidatesRow, error) {
	if size < 1 || size > 101 {
		return nil, fleeterror.NewInvalidArgumentError("page size must be between 1 and 101")
	}
	return s.queries.ListLiveRecoveryCandidates(ctx, sqlc.ListLiveRecoveryCandidatesParams{OrganizationID: orgID, AfterAttemptID: after, PageSize: size})
}

func (s *Service) PreviewLiveRecovery(ctx context.Context, orgID int64, id uuid.UUID) (LiveRecoveryPreview, error) {
	preview, err := db.WithTransactionTimeout(ctx, s.conn, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) (LiveRecoveryPreview, error) {
		return lockLiveRecovery(ctx, q, orgID, id)
	})
	return preview, liveRecoveryError(err)
}

func lockLiveRecovery(ctx context.Context, q sqlc.Querier, orgID int64, id uuid.UUID) (p LiveRecoveryPreview, err error) {
	if err = q.SetLiveRecoveryLockTimeout(ctx); err != nil {
		return p, err
	}
	// Match pool admission lock order. Do not take binding locks held by a hung adapter.
	if _, err := q.LockPoolConfigurationImportOrganization(ctx, orgID); err != nil {
		return p, err
	}
	deviceID, err := q.GetLiveRecoveryAttemptDevice(ctx, sqlc.GetLiveRecoveryAttemptDeviceParams{AttemptID: id, OrganizationID: orgID})
	if err != nil {
		return p, lookupError(err)
	}
	p.Fence, err = q.LockDeviceWriteFenceRecord(ctx, sqlc.LockDeviceWriteFenceRecordParams{DeviceID: deviceID, OrganizationID: orgID})
	if err != nil {
		return p, lookupError(err)
	}
	p.Attempt, err = q.LockDeviceWriteAttemptForRecovery(ctx, id)
	if err != nil {
		return p, lookupError(err)
	}
	if p.Attempt.Status == statusComplete {
		p.PoolRemovalID, err = q.GetUnfinishedCompletedPoolRemoval(ctx, sqlc.GetUnfinishedCompletedPoolRemovalParams{OrganizationID: orgID, DeviceID: deviceID, PhysicalAttemptID: uuid.NullUUID{UUID: id, Valid: true}})
		if errors.Is(err, sql.ErrNoRows) {
			return p, fleeterror.NewFailedPreconditionError("operation is no longer blocking; refresh the list")
		}
		if err != nil {
			return p, lookupError(err)
		}
	} else if p.Attempt.Status != "running" && p.Attempt.Status != "unknown" {
		return p, fleeterror.NewFailedPreconditionError("operation is no longer blocking; refresh the list")
	}
	device, err := q.GetLiveRecoveryDevice(ctx, sqlc.GetLiveRecoveryDeviceParams{ID: deviceID, OrgID: orgID})
	if err != nil {
		return p, lookupError(err)
	}
	p.DeviceIdentifier, p.DeviceName = device.DeviceIdentifier, device.DeviceName
	p.Effects, err = q.LockLiveRecoveryEffects(ctx, sqlc.LockLiveRecoveryEffectsParams{OrganizationID: orgID, DeviceID: deviceID, AttemptID: id, AttemptEpoch: p.Attempt.Epoch})
	if err != nil {
		return p, err
	}
	cutover, err := q.HasPoolConfigurationCutover(ctx, orgID)
	if err != nil {
		return p, err
	}
	if cutover {
		for i := range p.Effects {
			if p.Effects[i].Kind == "legacy pool intent" {
				p.Effects[i].ResultingState = p.Effects[i].PriorState
			}
		}
	}
	body, err := json.Marshal(p)
	if err != nil {
		return p, fmt.Errorf("encode recovery preview: %w", err)
	}
	p.Token = identityDigest(body)
	return p, nil
}

// ClearLiveRecovery deliberately accepts unresolved physical work. The handler
// must authorize a SUPER_ADMIN browser session and explicit risk acceptance.
// Audit fields never claim stopped dispatchers or verified device completion.
func (s *Service) ClearLiveRecovery(ctx context.Context, orgID int64, id uuid.UUID, token string, userID, sessionID int64) (RecoveryResult, error) {
	var empty RecoveryResult
	if userID <= 0 || sessionID <= 0 || len(token) != 64 {
		return empty, fleeterror.NewInvalidArgumentError("a current preview and authenticated operator are required")
	}
	var priorCommand, priorStatus string
	result, err := db.WithTransactionTimeout(ctx, s.conn, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) (RecoveryResult, error) {
		p, err := lockLiveRecovery(ctx, q, orgID, id)
		if err != nil {
			return empty, err
		}
		priorCommand, priorStatus = metricCommand(p.Attempt.CommandType), p.Attempt.Status
		if p.Attempt.OperationKind == operationObservation {
			priorCommand = "observation"
		}
		if token != p.Token {
			return empty, fleeterror.NewFailedPreconditionError("operation changed after preview; inspect it again before clearing")
		}
		resultingStatus := "resolved"
		if p.Attempt.Status == statusComplete {
			resultingStatus = statusComplete
		}
		audit := struct {
			Mode            string              `json:"mode"`
			UserID          int64               `json:"user_id"`
			SessionID       int64               `json:"session_database_id"`
			RiskAccepted    bool                `json:"late_completion_risk_accepted"`
			Prior           LiveRecoveryPreview `json:"prior"`
			ResultingStatus string              `json:"resulting_status"`
			ResultingEpoch  int64               `json:"resulting_fence_epoch"`
		}{"live_override", userID, sessionID, true, p, resultingStatus, p.Fence.Epoch + 1}
		body, err := json.Marshal(audit)
		if err != nil {
			return empty, fmt.Errorf("encode live recovery audit: %w", err)
		}
		binding := RecoveryEvidence{AttemptID: id, PoolRemovalID: p.PoolRemovalID, OrganizationID: orgID, DeviceID: p.Attempt.DeviceID, Operator: fmt.Sprintf("user:%d", userID)}
		result, err := applyRecovery(ctx, q, binding, p.Attempt, p.Fence, body)
		if err != nil {
			return empty, err
		}
		if err := q.InterruptRecoveredPoolApply(ctx, id); err != nil {
			return empty, fmt.Errorf("interrupt recovered pool apply: %w", err)
		}
		if err := q.InterruptRecoveredProcessingCommand(ctx, id); err != nil {
			return empty, fmt.Errorf("interrupt recovered command: %w", err)
		}
		return result, nil
	})
	if err == nil {
		metrics().Recovered(ctx, "live_override", priorCommand, priorStatus)
	}
	return result, liveRecoveryError(err)
}

// DescribeRecovery uses admitted command types, never payloads or error text.
func DescribeRecovery(kind, command string) (string, string) {
	if kind == operationObservation {
		return "Read device information", "The read may still finish. It cannot change device settings."
	}
	switch command {
	case "MiningGroups", "UpdateMiningPools":
		return "Change pool or mining-group configuration", "The old request may still change pools or mining groups and replace newer settings. Mining may use the old destination."
	case "Reboot":
		return "Restart device", "The device may still restart and interrupt mining after you clear this wait."
	case "FirmwareUpdate", "FrigateServerUpdate":
		return "Update device software", "The update may still install software or restart the controller and interrupt newer work."
	case "Unpair":
		return "Unpair device", "The device may still be unpaired and Fleet may lose access."
	case "UpdateMinerPassword":
		return "Change device password", "The old request may still replace credentials and prevent Fleet from connecting."
	case "RunDryCoolerFanReversal":
		return "Reverse dry-cooler fans", "The fan reversal may still start. A new request could overlap it and affect cooling."
	case "SetCoolingMode", "SetContainerControl", "ContainerAlarmAction":
		return "Change cooling or container controls", "The old request may still change plant controls and replace newer settings."
	case "SetPowerTarget", "ControlPowerFeed":
		return "Change power controls", "The old request may still change power or switch equipment off and interrupt mining."
	case "StartMining", "StopMining", "ContainerMining", "SetTankMining", "SetModuleMining", "Curtail", "Uncurtail", "ApplyCurtailmentConfig":
		return "Change mining or curtailment controls", "The old request may still start or stop mining, change power use, or replace newer control settings."
	case "BlinkLED", "SetBoardIdentify":
		return "Identify equipment", "The identification light may still change after this wait is cleared."
	case "DownloadLogs":
		return "Download device logs", "The log request may still finish and use device resources."
	default:
		return "Unclassified device operation", "Fleet cannot identify all effects. The old command may still change settings, restart equipment, or conflict with newer work."
	}
}

func liveRecoveryError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return fleeterror.NewFailedPreconditionError("active database work holds this operation; wait for the current request to end, then review again")
	}
	return err
}
