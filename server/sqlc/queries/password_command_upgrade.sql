-- name: LockLegacyPasswordCommands :many
SELECT id, device_id, payload
FROM queue_message
WHERE command_type = 'UpdateMinerPassword'
  AND status = 'PENDING'
  AND jsonb_typeof(payload) = 'object'
  AND (payload ? 'current_password' OR payload ? 'new_password')
ORDER BY id
LIMIT sqlc.arg(batch_size)
FOR UPDATE;

-- name: ReplaceLegacyPasswordCommandPayload :execrows
UPDATE queue_message
SET payload = sqlc.narg(payload)
WHERE id = sqlc.arg(id)
  AND command_type = 'UpdateMinerPassword'
  AND status = 'PENDING';
