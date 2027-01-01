-- name: GetCurtailmentDispatchRejection :one
SELECT dispatch_rejection_reason
FROM curtailment_event
WHERE id = sqlc.arg('event_id') AND org_id = sqlc.arg('org_id');

-- name: RejectCurtailmentDispatch :execrows
-- Latch before attempting restoration, so failover cannot resume dispatch.
UPDATE curtailment_event
SET dispatch_rejection_reason = COALESCE(dispatch_rejection_reason, sqlc.arg('reason')::TEXT)
WHERE id = sqlc.arg('event_id') AND org_id = sqlc.arg('org_id')
  AND state IN ('pending', 'active');

-- name: BulkObserveCurtailmentTargets :many
-- One parent lock preserves Stop/confirmation ordering for the whole page.
WITH locked_event AS MATERIALIZED (
    SELECT id FROM curtailment_event
    WHERE id = sqlc.arg('event_id') AND org_id = sqlc.arg('org_id')
      AND state = sqlc.arg('expected_event_state')::TEXT
      AND state IN ('pending', 'active')
    FOR UPDATE
)
UPDATE curtailment_target t
SET state = o.state, curtail_state = o.state,
    observed_power_w = COALESCE(o.observed_power_w, t.observed_power_w),
    observed_at = o.observed_at,
    confirmed_at = COALESCE(o.confirmed_at, t.confirmed_at)
FROM locked_event e
JOIN jsonb_to_recordset(sqlc.arg('observations')::JSONB) AS o(
    device_identifier TEXT, state TEXT, observed_power_w NUMERIC, expected_batch_uuid TEXT,
    observed_at TIMESTAMPTZ, confirmed_at TIMESTAMPTZ
) ON TRUE
WHERE t.curtailment_event_id = e.id
  AND t.device_identifier = o.device_identifier
  AND t.desired_state = 'curtailed' AND t.state = 'confirmed'
  AND (o.expected_batch_uuid IS NULL OR t.curtail_batch_uuid = o.expected_batch_uuid)
RETURNING t.device_identifier;

-- name: FailCurtailmentPendingDeadlineTargets :execrows
-- Keep ambiguous in-flight intents nonterminal until BeginRestore resets them:
-- enqueueing may have succeeded before its dispatched timestamp was persisted.
-- When confirmed miners keep the event curtailed, in-flight intents are left
-- untouched so the active phase can still confirm them.
WITH locked_event AS MATERIALIZED (
 SELECT id FROM curtailment_event
 WHERE id = sqlc.arg('event_id') AND org_id = sqlc.arg('org_id') AND state = 'pending'
 FOR UPDATE
)
UPDATE curtailment_target t
SET curtail_state = 'restore_failed',
    curtail_completed_at = CURRENT_TIMESTAMP,
    curtail_last_error = sqlc.arg('reason'),
    last_error = sqlc.arg('reason'),
    state = CASE WHEN t.state IN ('dispatching','dispatched') THEN t.state ELSE 'restore_failed' END
FROM locked_event e
WHERE t.curtailment_event_id = e.id AND t.desired_state = 'curtailed'
 AND (t.state IN ('pending','unavailable','drifted')
      OR (sqlc.arg('include_in_flight')::BOOLEAN AND t.state IN ('dispatching','dispatched')));

-- name: ClearRefusedContainerCurtails :exec
-- A container can refuse a Curtail command after Fleet enqueues it, for example
-- because an operator already stopped it. If it refused each Curtail command of this
-- event before a write began, the event did not stop it. Clear the dispatch
-- evidence, so that no restore starts it. Without a final answer, assume a stop: the
-- queue sends a command again if only a read failed. A dispatching target can be
-- sending a new command now, so it keeps its restore. If another event gave up on
-- its own stop and ended first, it left that restore to this event. The caller
-- resets the live targets in the same transaction.
UPDATE curtailment_target target
SET last_dispatched_at = NULL,
    curtail_dispatched_at = NULL,
    state = CASE WHEN target.state = 'restore_failed' THEN target.state ELSE 'pending' END
FROM curtailment_event event, device, discovered_device discovered
WHERE event.id = sqlc.arg('curtailment_event_id')
  AND target.curtailment_event_id = event.id
  AND (sqlc.narg('device_identifiers')::TEXT[] IS NULL OR target.device_identifier = ANY(sqlc.narg('device_identifiers')::TEXT[]))
  AND device.org_id = event.org_id AND device.device_identifier = target.device_identifier AND device.deleted_at IS NULL
  AND discovered.id = device.discovered_device_id AND discovered.device_class = 2
  AND target.desired_state = 'curtailed'
  AND target.state NOT IN ('resolved', 'released', 'dispatching')
  AND target.curtail_dispatched_at IS NOT NULL
  AND NOT target.curtail_possibly_sent
  AND target.restore_started_at IS NULL
  AND (
      SELECT COALESCE(bool_and(message.status = 'FAILED' AND COALESCE(attempt.write_outcome->>'outcome' = sqlc.arg('not_dispatched')::TEXT, FALSE)), FALSE)
      FROM queue_message message
      LEFT JOIN device_write_attempt attempt ON attempt.queue_message_id = message.id
      WHERE message.device_id = device.id AND message.command_type = 'Curtail' AND message.created_at >= target.added_at
  )
  AND NOT EXISTS (
      SELECT 1
      FROM curtailment_target other
      JOIN curtailment_event other_event ON other_event.id = other.curtailment_event_id
      WHERE other_event.org_id = event.org_id AND other_event.id <> event.id
        AND other_event.state NOT IN ('pending', 'active')
        AND COALESCE(other_event.ended_at, CURRENT_TIMESTAMP) >= target.added_at
        AND other.device_identifier = target.device_identifier
        AND other.state = 'restore_failed' AND other.desired_state = 'curtailed'
        AND (other.curtail_dispatched_at IS NOT NULL
             OR other.curtail_possibly_sent
             OR other.restore_started_at IS NOT NULL)
  );

-- name: ListFailedCurtailmentCommands :many
-- The final answers of the devices that refused, or could not run, the command
-- that their target waits for. Telemetry cannot show these answers.
SELECT target.device_identifier, COALESCE(result.error_info, '')::text AS error_info
FROM curtailment_target target
JOIN curtailment_event event ON event.id = target.curtailment_event_id
JOIN device ON device.org_id = event.org_id
    AND device.device_identifier = target.device_identifier
    AND device.deleted_at IS NULL
JOIN command_batch_log batch ON batch.uuid = target.last_batch_uuid
JOIN command_on_device_log result ON result.command_batch_log_id = batch.id
    AND result.device_id = device.id
WHERE target.curtailment_event_id = sqlc.arg('curtailment_event_id')
  AND target.state = 'dispatched'
  AND result.status = 'FAILED';
