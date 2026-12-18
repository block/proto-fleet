-- name: CreateQueueMessage :exec
INSERT INTO queue_message (
    command_batch_log_uuid,
    command_type,
    device_id,
    status,
    retry_count,
    payload,
    write_epoch
) VALUES (
     $1,
     $2,
     $3,
     $4,
     $5,
     $6,
     COALESCE((SELECT epoch FROM device_write_fence WHERE device_id=$3),0)
);

-- name: CreateQueueMessages :exec
INSERT INTO queue_message (
    command_batch_log_uuid,
    command_type,
    device_id,
    status,
    retry_count,
    payload,
    write_epoch
)
SELECT
    sqlc.arg('command_batch_log_uuid'),
    sqlc.arg('command_type'),
    devices.device_id,
    'PENDING'::queue_status_enum,
    0,
    payloads.payload::JSONB,
    epochs.write_epoch
FROM unnest(sqlc.arg('device_ids')::BIGINT[]) WITH ORDINALITY AS devices(device_id, ord)
JOIN unnest(sqlc.arg('payloads')::TEXT[]) WITH ORDINALITY AS payloads(payload, ord) USING (ord)
JOIN unnest(sqlc.arg('write_epochs')::BIGINT[]) WITH ORDINALITY AS epochs(write_epoch, ord) USING (ord);

-- name: GetQueueMessagesByBatch :many
SELECT id, device_id, status, error_info, payload
FROM queue_message
WHERE command_batch_log_uuid = $1;

-- name: CountQueueMessagesByBatch :one
SELECT COUNT(*)
FROM queue_message
WHERE command_batch_log_uuid = $1;

-- name: SetLocalTransactionTimeout :exec
SELECT set_config(
    'transaction_timeout',
    sqlc.arg('timeout_milliseconds')::BIGINT::TEXT || 'ms',
    TRUE
);

-- name: UpdateMessageStatus :execresult
UPDATE queue_message
SET status = $1,
    updated_at = CURRENT_TIMESTAMP
WHERE id = $2
  AND status = 'PROCESSING';

-- name: UpdateMessageAfterFailure :execresult
UPDATE queue_message
SET status = CASE
        WHEN retry_count + 1 >= $1 THEN 'FAILED'::queue_status_enum
        ELSE 'PENDING'::queue_status_enum
        END,
    retry_count = retry_count + 1,
    error_info = $2,
    updated_at = CURRENT_TIMESTAMP
WHERE id = $3
  AND status = 'PROCESSING';

-- name: UpdateMessagePermanentlyFailed :execresult
UPDATE queue_message
SET status = 'FAILED'::queue_status_enum,
    error_info = $1,
    updated_at = CURRENT_TIMESTAMP
WHERE id = $2
  AND status = 'PROCESSING';

-- name: TouchProcessingMessage :exec
-- Records that a PROCESSING command's device reported progress, so periodic
-- reaping measures its idle time from that report.
UPDATE queue_message
SET updated_at = CURRENT_TIMESTAMP
WHERE id = $1
  AND status = 'PROCESSING';

-- name: ClaimMessageForProcessing :execresult
UPDATE queue_message
SET status = 'PROCESSING'::queue_status_enum,
    processing_started_at = CURRENT_TIMESTAMP,
    updated_at = CURRENT_TIMESTAMP
WHERE id = $1
  AND status = 'PENDING';

-- name: GetMessagesToProcess :many
SELECT m.id, m.command_batch_log_uuid, m.device_id, m.command_type, m.status,
       m.retry_count, m.error_info, m.payload, m.created_at, m.updated_at,
       d.org_id, m.write_epoch
FROM queue_message m
JOIN device d ON m.device_id = d.id
WHERE m.status = 'PENDING'
  AND m.retry_count < $1
  AND NOT EXISTS (
    SELECT 1
    FROM queue_message earlier
    WHERE earlier.device_id = m.device_id
      AND (earlier.status = 'PENDING' OR earlier.status = 'PROCESSING')
      AND (earlier.created_at,earlier.id) < (m.created_at,m.id)
)
ORDER BY m.created_at,m.id
LIMIT $2;

-- name: ReapMessages :many
-- Startup reaping fails every PROCESSING row left by the previous process.
-- Periodic reaping only fails rows that exceeded their command-specific cutoff.
WITH candidates AS (
    SELECT message.id
    FROM queue_message AS message
    WHERE message.status = 'PROCESSING'
      AND (
        sqlc.arg('include_fresh')::BOOLEAN
        OR message.updated_at < CASE
            WHEN message.command_type = 'FirmwareUpdate'
                THEN sqlc.arg('firmware_cutoff')::TIMESTAMPTZ
            ELSE sqlc.arg('cutoff')::TIMESTAMPTZ
        END
      )
    ORDER BY message.updated_at, message.id
    LIMIT sqlc.arg('reap_limit')
    FOR UPDATE
)
UPDATE queue_message AS message
SET
    status = 'FAILED'::queue_status_enum,
    error_info = CASE
        WHEN message.command_type = 'FirmwareUpdate'
            THEN sqlc.arg('firmware_error_info')::TEXT
        ELSE sqlc.arg('error_info')::TEXT
    END,
    updated_at = CURRENT_TIMESTAMP
FROM candidates, device
WHERE message.id = candidates.id
  AND message.status = 'PROCESSING'
  AND message.device_id = device.id
RETURNING
    message.id,
    message.retry_count,
    message.device_id,
    message.command_batch_log_uuid,
    message.error_info,
    message.command_type,
    device.org_id,
    device.site_id;

-- name: ListRetryableReapedRigConfigMessages :many
-- Run after ReapMessages establishes FAILED status. A separate statement sees
-- admissions committed before the reaper obtained its queue locks. FAILED
-- entries cannot admit new attempts; a later retry claim arbitrates recovery.
SELECT message.id FROM queue_message AS message
WHERE message.id = ANY(sqlc.arg('message_ids')::BIGINT[])
  AND message.status = 'FAILED'
  AND message.command_type = 'ApplyCurtailmentConfig'
  AND NOT EXISTS (
      SELECT 1 FROM device_write_attempt AS attempt
      WHERE attempt.queue_message_id = message.id
        AND attempt.status IN ('running', 'unknown')
  )
ORDER BY message.id;

-- name: ClaimReapedRigConfigRetry :execrows
-- The reaper and a late worker share the dequeued retry count. Count the
-- reaped failure once so only one transaction requests reconciliation.
UPDATE queue_message
SET retry_count = retry_count + 1
WHERE id = sqlc.arg('message_id') AND retry_count = sqlc.arg('retry_count')
  AND status = 'FAILED' AND command_type = 'ApplyCurtailmentConfig';

-- name: ResetReapedFirmwareStatuses :exec
UPDATE device_status
SET
    status = 'ACTIVE'::device_status_enum,
    status_timestamp = CURRENT_TIMESTAMP,
    telemetry_status_at = NULL,
    status_details = NULL,
    reboot_required_after = NULL
WHERE device_id = ANY(sqlc.arg('device_ids')::BIGINT[])
  AND status IN ('UPDATING', 'REBOOT_REQUIRED');

-- name: FinishTerminalCommandBatches :execrows
WITH candidates AS MATERIALIZED (
    SELECT batch.id
    FROM command_batch_log AS batch
    WHERE batch.status IN ('PENDING', 'PROCESSING')
      AND EXISTS (
          SELECT 1
          FROM queue_message AS message
          WHERE message.command_batch_log_uuid = batch.uuid
      )
      AND NOT EXISTS (
          SELECT 1
          FROM queue_message AS message
          WHERE message.command_batch_log_uuid = batch.uuid
            AND message.status IN ('PENDING', 'PROCESSING')
      )
    ORDER BY batch.id
    LIMIT sqlc.arg('finish_limit')
    FOR UPDATE
)
UPDATE command_batch_log AS batch
SET
    status = 'FINISHED'::batch_status_enum,
    finished_at = CURRENT_TIMESTAMP
FROM candidates
WHERE batch.id = candidates.id
  AND batch.status IN ('PENDING', 'PROCESSING');

-- name: IsBatchFinished :one
SELECT
    CASE
        WHEN COUNT(*) = 0 THEN false
        WHEN COUNT(*) = SUM(CASE WHEN status IN ('SUCCESS', 'FAILED') THEN 1 ELSE 0 END) THEN true
        ELSE false
    END AS is_finished
FROM queue_message
WHERE command_batch_log_uuid = $1;

-- name: LockFirmwareStatusCommand :one
-- Serialize firmware bookkeeping with recovery and queue completion.
SELECT status FROM queue_message WHERE id=$1 FOR UPDATE;
