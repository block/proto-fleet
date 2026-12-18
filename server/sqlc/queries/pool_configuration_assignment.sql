-- name: GetPoolAssignmentDevice :one
SELECT id FROM device WHERE org_id = $1 AND id = $2 AND deleted_at IS NULL FOR SHARE;

-- name: GetPoolAssignmentHashboard :one
-- The board may be in any module or slot of the controller.
SELECT i.id FROM hashboard_installation i
JOIN hashboard h ON h.id = i.hashboard_id
WHERE h.org_id = sqlc.arg(org_id) AND i.hashboard_id = sqlc.arg(hashboard_id) AND i.device_id = sqlc.arg(device_id)
 AND i.removed_at IS NULL
FOR SHARE OF i, h;

-- name: GetPoolConfigurationAssignment :one
SELECT a.*, c.account_id FROM pool_configuration_assignment a
JOIN pool_configuration c ON c.organization_id = a.organization_id AND c.configuration_id = a.configuration_id
WHERE a.organization_id = $1 AND a.target_kind = $2 AND a.target_id = $3;

-- name: ListPoolConfigurationAssignmentsForDevices :many
SELECT d.id AS target_id, COALESCE(d.worker_name, '')::text AS worker_name, (d.worker_name IS NOT NULL)::boolean AS worker_name_set, ''::text AS worker_name_mode,
 COALESCE(a.configuration_id, '')::text AS configuration_id, a.retired_at, c.account_id
FROM device d
LEFT JOIN pool_configuration_assignment a ON a.organization_id = d.org_id AND a.target_kind = 'device' AND a.target_id = d.id
LEFT JOIN pool_configuration c ON c.organization_id = a.organization_id AND c.configuration_id = a.configuration_id
WHERE d.org_id = sqlc.arg(organization_id) AND d.deleted_at IS NULL
 AND d.id = ANY(sqlc.arg(device_ids)::bigint[]);

-- name: ListPoolConfigurationEditAssignments :many
-- Equipment that a settings edit writes. A board that is not installed on its
-- controller keeps its assignment on the earlier revision and is applied
-- again after it returns.
SELECT a.* FROM pool_configuration_assignment a
JOIN pool_configuration c ON c.organization_id = a.organization_id AND c.configuration_id = a.configuration_id
WHERE a.organization_id = sqlc.arg(organization_id) AND a.configuration_id = sqlc.arg(configuration_id)
 AND c.account_id IS NOT DISTINCT FROM sqlc.narg(account_id)::bigint AND a.retired_at IS NULL
 AND (a.target_kind <> 'hashboard' OR EXISTS (SELECT 1 FROM hashboard_installation i
  WHERE i.hashboard_id = a.target_id AND i.device_id = a.device_id AND i.removed_at IS NULL))
ORDER BY a.target_kind, a.target_id;

-- name: CreatePoolConfigurationOperation :one
INSERT INTO pool_configuration_operation(operation_id, organization_id, configuration_id, revision_id, actor_id)
VALUES($1, $2, $3, $4, $5) RETURNING *;

-- name: SetPoolConfigurationAssignment :one
-- Policy ordering uses save time after serialization locks, not transaction start.
-- Explicitly returning retired equipment must not resurrect its former intent
-- while the new reviewed operation is pending or if admission later fails.
-- A retired board row takes the board's current controller.
WITH discarded AS (
 DELETE FROM pool_configuration_board_intent p USING pool_configuration_assignment a
 WHERE a.organization_id=$1 AND a.target_kind=$2 AND a.target_id=$3 AND a.retired_at IS NOT NULL
  AND p.organization_id=a.organization_id AND p.hashboard_id=a.target_id AND a.target_kind='hashboard'
)
INSERT INTO pool_configuration_assignment(organization_id, target_kind, target_id, device_id, configuration_id, revision_id, version, operation_id, updated_at)
VALUES($1, $2, $3, $4, $5, $6, 1, $7, clock_timestamp())
ON CONFLICT (organization_id, target_kind, target_id) DO UPDATE SET
 device_id = EXCLUDED.device_id, configuration_id = EXCLUDED.configuration_id, revision_id = EXCLUDED.revision_id,
 version = pool_configuration_assignment.version + 1, operation_id = EXCLUDED.operation_id,
 inherited_worker_name = CASE WHEN pool_configuration_assignment.retired_at IS NULL THEN pool_configuration_assignment.inherited_worker_name ELSE NULL END,
 retired_at = NULL, updated_at = EXCLUDED.updated_at
RETURNING *;

-- name: AdoptPoolConfigurationAssignment :execrows
-- Never overwrite even a retired assignment: returning hardware must not
-- inherit the previous occupant's desired configuration on a repeated import.
INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at,inherited_worker_name)
VALUES($1,$2,$3,$4,$5,$6,1,CURRENT_TIMESTAMP,sqlc.narg(inherited_worker_name)::text)
ON CONFLICT (organization_id,target_kind,target_id) DO NOTHING;

-- name: AdoptActivationPoolBoardAssignment :one
-- A board target belongs to one durable board. Activation can replace that
-- board's own generation only when it was retired before the source container
-- assignment was saved. A later board change wins.
WITH discarded AS (
 DELETE FROM pool_configuration_board_intent p USING pool_configuration_assignment a
 WHERE a.organization_id=sqlc.arg(organization_id) AND a.target_kind='hashboard' AND a.target_id=sqlc.arg(hashboard_id)
  AND a.retired_at <= sqlc.arg(source_updated_at)::timestamptz AND p.organization_id=a.organization_id AND p.hashboard_id=a.target_id
)
INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at,inherited_worker_name)
VALUES(sqlc.arg(organization_id),'hashboard',sqlc.arg(hashboard_id),sqlc.arg(device_id),sqlc.arg(configuration_id),sqlc.arg(revision_id),1,CURRENT_TIMESTAMP,sqlc.narg(inherited_worker_name)::text)
ON CONFLICT (organization_id,target_kind,target_id) DO UPDATE SET
 device_id=EXCLUDED.device_id, configuration_id=EXCLUDED.configuration_id, revision_id=EXCLUDED.revision_id,
 version=pool_configuration_assignment.version+1, operation_id=NULL, adopted_at=EXCLUDED.adopted_at,
 inherited_worker_name=EXCLUDED.inherited_worker_name, retired_at=NULL, updated_at=clock_timestamp()
WHERE pool_configuration_assignment.retired_at <= sqlc.arg(source_updated_at)::timestamptz
RETURNING version;

-- name: ClearInheritedPoolWorkerName :execrows
-- Only explicit worker-name confirmation replaces inherited input. The caller
-- carries this version advance into its atomic reviewed assignment update.
UPDATE pool_configuration_assignment SET inherited_worker_name=NULL,version=version+1,updated_at=CURRENT_TIMESTAMP
WHERE organization_id=$1 AND target_kind=$2 AND target_id=$3 AND version=$4
 AND retired_at IS NULL AND inherited_worker_name IS NOT NULL;

-- name: HasPoolAssignmentKindConflict :one
-- A whole-container assignment replaces the assignments of boards that are no
-- longer installed on the controller, so those boards do not conflict.
SELECT EXISTS (
 SELECT 1 FROM pool_configuration_assignment a WHERE a.organization_id=$1 AND a.device_id=$2
 AND a.target_kind<>$3 AND a.retired_at IS NULL
 AND (a.target_kind<>'hashboard' OR EXISTS (SELECT 1 FROM hashboard_installation i
  WHERE i.hashboard_id=a.target_id AND i.device_id=a.device_id AND i.removed_at IS NULL))
);

-- name: RetireAbsentPoolBoardAssignments :exec
-- A whole-container assignment retires the assignments of boards that are no
-- longer installed on the controller. Installed boards still conflict.
WITH retired AS (
 UPDATE pool_configuration_assignment a
 SET retired_at=clock_timestamp(),version=a.version+1,updated_at=clock_timestamp()
 WHERE a.organization_id=sqlc.arg(organization_id) AND a.device_id=sqlc.arg(device_id)
  AND a.target_kind='hashboard' AND a.retired_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM hashboard_installation i
   WHERE i.hashboard_id=a.target_id AND i.device_id=a.device_id AND i.removed_at IS NULL)
 RETURNING a.organization_id,a.target_kind,a.target_id
)
UPDATE pool_configuration_operation_target t SET state='superseded',updated_at=clock_timestamp()
FROM retired a WHERE t.organization_id=a.organization_id AND t.target_kind=a.target_kind AND t.target_id=a.target_id
 AND t.state IN ('pending','applying','failed','different','applied_unverified');

-- name: RetirePoolConfigurationAssignment :execrows
UPDATE pool_configuration_assignment a SET retired_at = clock_timestamp(), version = a.version + 1, updated_at = clock_timestamp()
FROM pool_configuration c
WHERE a.organization_id = sqlc.arg(organization_id) AND a.target_kind = sqlc.arg(target_kind) AND a.target_id = sqlc.arg(target_id)
 AND a.device_id = sqlc.arg(device_id)
 AND a.version = sqlc.arg(expected_version) AND a.retired_at IS NULL
 AND c.organization_id = a.organization_id AND c.configuration_id = a.configuration_id
 AND c.account_id IS NOT DISTINCT FROM sqlc.narg(account_id)::bigint;

-- name: SupersedePoolConfigurationTarget :exec
UPDATE pool_configuration_operation_target SET state = 'superseded', updated_at = CURRENT_TIMESTAMP
WHERE organization_id = $1 AND target_kind = $2 AND target_id = $3 AND state IN ('pending','applying','failed','different','applied_unverified');

-- name: CreatePoolConfigurationOperationTarget :one
INSERT INTO pool_configuration_operation_target(organization_id, operation_id, target_kind, target_id, assignment_version, reviewed_binding)
VALUES($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: GetPoolConfigurationOperation :one
SELECT o.* FROM pool_configuration_operation o
JOIN pool_configuration c ON c.organization_id = o.organization_id AND c.configuration_id = o.configuration_id
WHERE o.organization_id = sqlc.arg(organization_id) AND o.operation_id = sqlc.arg(operation_id)
 AND c.account_id IS NOT DISTINCT FROM sqlc.narg(account_id)::bigint;

-- name: ListPoolConfigurationOperationTargets :many
SELECT sqlc.embed(t), COALESCE(w.status,'')::text AS physical_attempt_status
FROM pool_configuration_operation_target t
LEFT JOIN device_write_attempt w ON w.attempt_id=t.physical_attempt_id AND w.organization_id=t.organization_id
WHERE t.organization_id = $1 AND t.operation_id = $2 ORDER BY t.target_kind, t.target_id;

-- name: ListPoolConfigurationOperationSites :many
-- Assignment identity is retained across retirement and reassignment. Use its
-- device's current committed site for read authorization, not the old reviewed
-- snapshot. This read must not take device locks held across hardware I/O;
-- actor and permission locks are retained by the enclosing read transaction.
SELECT d.site_id FROM pool_configuration_operation_target t
JOIN pool_configuration_assignment a ON a.organization_id=t.organization_id AND a.target_kind=t.target_kind AND a.target_id=t.target_id
JOIN device d ON d.org_id=a.organization_id AND d.id=a.device_id
WHERE t.organization_id=sqlc.arg(organization_id)::bigint AND t.operation_id=sqlc.arg(operation_id)::text
UNION ALL
SELECT d.site_id FROM pool_lifecycle_transition l JOIN device d ON d.org_id=l.organization_id AND d.id=l.device_id
WHERE l.organization_id=sqlc.arg(organization_id)::bigint AND l.transition_id::text=sqlc.arg(operation_id)::text;

-- name: ClaimPoolConfigurationTarget :one
UPDATE pool_configuration_operation_target t SET state = 'applying', attempts = attempts + 1, result_code = '', updated_at = CURRENT_TIMESTAMP
FROM pool_configuration_assignment a, pool_configuration c
WHERE t.organization_id = sqlc.arg(organization_id) AND t.operation_id = sqlc.arg(operation_id)
 AND t.target_kind = sqlc.arg(target_kind) AND t.target_id = sqlc.arg(target_id) AND t.state = 'pending'
 AND a.organization_id = t.organization_id AND a.target_kind = t.target_kind AND a.target_id = t.target_id
 AND a.device_id = sqlc.arg(device_id)
 AND a.operation_id = t.operation_id AND a.version = t.assignment_version AND a.retired_at IS NULL
 AND c.organization_id = a.organization_id AND c.configuration_id = a.configuration_id
 AND c.account_id IS NOT DISTINCT FROM sqlc.narg(account_id)::bigint
RETURNING t.attempts;

-- name: FinishPoolConfigurationTarget :execrows
UPDATE pool_configuration_operation_target t SET state = sqlc.arg(state), result_code = sqlc.arg(result_code), updated_at = CURRENT_TIMESTAMP
FROM pool_configuration_assignment a, pool_configuration c
WHERE t.organization_id = sqlc.arg(organization_id) AND t.operation_id = sqlc.arg(operation_id)
 AND t.target_kind = sqlc.arg(target_kind) AND t.target_id = sqlc.arg(target_id)
 AND t.state = 'applying' AND t.attempts = sqlc.arg(attempt)
 AND a.organization_id = t.organization_id AND a.target_kind = t.target_kind AND a.target_id = t.target_id
 AND a.device_id = sqlc.arg(device_id)
 AND a.operation_id = t.operation_id AND a.version = t.assignment_version AND a.retired_at IS NULL
 AND c.organization_id = a.organization_id AND c.configuration_id = a.configuration_id
 AND c.account_id IS NOT DISTINCT FROM sqlc.narg(account_id)::bigint;

-- name: RetryPoolConfigurationTarget :execrows
UPDATE pool_configuration_operation_target t SET state = 'pending', result_code = '', updated_at = CURRENT_TIMESTAMP
FROM pool_configuration_assignment a, pool_configuration c
WHERE t.organization_id = sqlc.arg(organization_id) AND t.operation_id = sqlc.arg(operation_id)
 AND t.target_kind = sqlc.arg(target_kind) AND t.target_id = sqlc.arg(target_id) AND t.state IN ('failed','different','applied_unverified')
 AND t.result_code <> 'write_uncertain'
 AND a.organization_id = t.organization_id AND a.target_kind = t.target_kind AND a.target_id = t.target_id
 AND a.device_id = sqlc.arg(device_id)
 AND a.operation_id = t.operation_id AND a.version = t.assignment_version AND a.retired_at IS NULL
 AND c.organization_id = a.organization_id AND c.configuration_id = a.configuration_id
 AND c.account_id IS NOT DISTINCT FROM sqlc.narg(account_id)::bigint;

-- name: ListActivePoolAssignmentsForTargets :many
SELECT a.*, c.account_id, COALESCE(t.state,'')::text AS work_state
FROM pool_configuration_assignment a
JOIN pool_configuration c ON c.organization_id=a.organization_id AND c.configuration_id=a.configuration_id
LEFT JOIN pool_configuration_operation_target t ON t.organization_id=a.organization_id AND t.operation_id=a.operation_id
 AND t.target_kind=a.target_kind AND t.target_id=a.target_id AND t.assignment_version=a.version
WHERE a.organization_id = sqlc.arg(organization_id) AND a.retired_at IS NULL
 AND ((a.target_kind = 'device' AND a.target_id = ANY(sqlc.arg(device_ids)::bigint[]))
  OR (a.target_kind = 'hashboard' AND a.target_id = ANY(sqlc.arg(hashboard_ids)::bigint[])));

-- name: LockCurrentPoolConfigurationOperationTarget :one
-- Acquire only after the equipment reviewer holds physical admission locks.
-- Keep outcome changes from racing a matching-name retry confirmation.
SELECT t.operation_id FROM pool_configuration_operation_target t
JOIN pool_configuration_assignment a ON a.organization_id=t.organization_id AND a.target_kind=t.target_kind AND a.target_id=t.target_id
 AND a.operation_id=t.operation_id AND a.version=t.assignment_version
WHERE t.organization_id=$1 AND t.target_kind=$2 AND t.target_id=$3 AND a.retired_at IS NULL
FOR UPDATE OF t;

-- name: ListPoolReadbackSlots :many
-- Load expected settings once per authorized controller, including frozen adoption.
SELECT a.target_kind,a.target_id,COALESCE(s.slots,r.slots)::jsonb AS slots
FROM pool_configuration_assignment a
JOIN pool_configuration c ON c.organization_id=a.organization_id AND c.configuration_id=a.configuration_id
JOIN pool_configuration_revision r ON r.organization_id=a.organization_id AND r.configuration_id=a.configuration_id AND r.revision_id=a.revision_id
LEFT JOIN pool_configuration_board_intent b ON a.target_kind='hashboard' AND a.operation_id IS NULL
 AND b.organization_id=a.organization_id AND b.hashboard_id=a.target_id AND b.device_id=a.device_id
LEFT JOIN pool_configuration_group_snapshot s ON s.organization_id=b.organization_id AND s.device_id=b.device_id AND s.snapshot_id=b.group_snapshot_id
WHERE a.organization_id=sqlc.arg(organization_id) AND c.account_id IS NOT DISTINCT FROM sqlc.narg(account_id)::bigint
 AND a.device_id=sqlc.arg(device_id) AND a.retired_at IS NULL
 AND ((a.target_kind='device' AND a.target_id=ANY(sqlc.arg(device_ids)::bigint[]))
 OR (a.target_kind='hashboard' AND a.target_id=ANY(sqlc.arg(hashboard_ids)::bigint[])));
