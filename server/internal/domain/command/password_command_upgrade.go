package command

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/runtimepolicy"
	"github.com/sqlc-dev/pqtype"
)

// upgradePendingPasswordCommands runs after restart recovery and before the
// worker accepts work. Each committed batch can be skipped on the next start.
func (es *ExecutionService) upgradePendingPasswordCommands(ctx context.Context) error {
	if es.conn == nil {
		return nil
	}
	const batchSize = 100
	for {
		n, err := db.WithTransactionTimeout(ctx, es.conn, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) (int, error) {
			rows, err := q.LockLegacyPasswordCommands(ctx, batchSize)
			if err != nil {
				return 0, err
			}
			for _, row := range rows {
				payload, err := es.upgradePasswordCommandPayload(row.DeviceID, row.Payload.RawMessage)
				if err != nil {
					return 0, err
				}
				changed, err := q.ReplaceLegacyPasswordCommandPayload(ctx, sqlc.ReplaceLegacyPasswordCommandPayloadParams{
					ID: row.ID, Payload: pqtype.NullRawMessage{RawMessage: payload, Valid: true},
				})
				if err != nil {
					return 0, err
				}
				if changed != 1 {
					return 0, fmt.Errorf("expected one locked password command, updated %d", changed)
				}
			}
			return len(rows), nil
		})
		if err != nil {
			return fmt.Errorf("upgrade pending password commands: %w", err)
		}
		if n < batchSize {
			return nil
		}
	}
}

func (es *ExecutionService) upgradePasswordCommandPayload(deviceID int64, raw json.RawMessage) (json.RawMessage, error) {
	var old dto.UpdateMinerPasswordPayload
	if !readPasswordFields(raw, 2, map[string]any{"current_password": &old.CurrentPassword, "new_password": &old.NewPassword}) ||
		old.CurrentPassword == "" || old.NewPassword == "" {
		// Let the worker record an ordinary invalid-command result for this
		// device. One invalid row must not stop other devices from starting.
		return json.RawMessage(`{"local_password_ciphertext":""}`), nil
	}
	envelope, err := encryptLocalPasswordUpdate(es.encryptService, deviceID, old)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("encode upgraded password command: %w", err)
	}
	return encoded, nil
}
