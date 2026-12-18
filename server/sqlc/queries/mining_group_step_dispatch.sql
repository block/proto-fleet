-- name: RegisterMiningGroupStep :exec
-- Commit with the encrypted journal before any controller dispatch.
INSERT INTO mining_group_step_dispatch(step_key,attempt_id) VALUES($1,$2);

-- name: MarkMiningGroupStepDispatch :one
-- Commit independently before I/O. A rollback of the binding transaction must
-- never make an attempted request look unsent. Missing history stays unknown.
WITH previous AS MATERIALIZED (
 SELECT tracking.dispatch_started FROM mining_group_step_dispatch tracking
 WHERE tracking.step_key=$1 AND tracking.attempt_id=$2 FOR UPDATE
), marked AS (
 UPDATE mining_group_step_dispatch tracking SET dispatch_started=TRUE,dispatch_token=$3
 FROM previous WHERE tracking.step_key=$1 AND tracking.attempt_id=$2
 AND (NOT sqlc.arg(enforce_activation_deadline)::boolean OR previous.dispatch_started
      OR EXISTS(SELECT 1 FROM mining_group_step_dispatch d WHERE d.attempt_id=$2 AND d.dispatch_started)
      OR EXISTS(SELECT 1 FROM device_write_attempt a WHERE a.attempt_id=$2 AND a.created_at > clock_timestamp()-INTERVAL '5 minutes'))
 RETURNING NOT previous.dispatch_started AS was_unsent
), missing AS (
 INSERT INTO mining_group_step_dispatch(step_key,attempt_id,dispatch_started,dispatch_token)
 SELECT $1,$2,TRUE,$3 WHERE NOT EXISTS(SELECT 1 FROM previous)
 ON CONFLICT(step_key) DO NOTHING
 RETURNING FALSE AS was_unsent
)
SELECT COALESCE(result.was_unsent,FALSE)::boolean AS was_unsent
FROM (SELECT was_unsent FROM marked UNION ALL SELECT was_unsent FROM missing) result;

-- name: RestoreMiningGroupStepUnsent :execrows
-- Restore only when the marker was unsent before this invocation and its call
-- proved no outbound request began. A newer dispatch token must never be cleared.
-- Repeating the same restore is safe, including after a lost acknowledgement.
UPDATE mining_group_step_dispatch SET dispatch_started=FALSE
WHERE step_key=$1 AND attempt_id=$2 AND dispatch_token=$3;

-- name: MiningGroupStepIsUnsent :one
-- The caller holds the workflow's journal and binding locks through retirement.
SELECT EXISTS(SELECT 1 FROM mining_group_step_dispatch WHERE step_key=$1 AND attempt_id=$2 AND NOT dispatch_started)::boolean;

-- name: GetMiningGroupActivationDeadline :one
-- Check all saved steps because a revision conflict can clear the current step.
SELECT (a.created_at <= clock_timestamp()-INTERVAL '5 minutes')::boolean AS expired,
 EXISTS(SELECT 1 FROM mining_group_step_dispatch d
        WHERE d.attempt_id=a.attempt_id AND d.dispatch_started)::boolean AS dispatched
FROM device_write_attempt a WHERE a.attempt_id=$1;
