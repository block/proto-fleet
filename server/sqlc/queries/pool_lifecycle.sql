-- name: ListPendingPoolLifecycleTransitions :many
-- Prepare one policy per controller and let accepted work dispatch first.
SELECT * FROM (
 SELECT DISTINCT ON (l.device_id) l.* FROM pool_lifecycle_transition l
 LEFT JOIN device_write_attempt w ON w.attempt_id=l.physical_attempt_id
 WHERE (l.state IN ('pending','ready') OR (l.state IN ('applying','uncertain') AND l.configuration_id IS NULL AND l.target_kind='device' AND w.status='complete')
  OR pool_lifecycle_clear_retryable(l,w))
  AND l.next_attempt_at<=clock_timestamp()
  AND NOT EXISTS(SELECT 1 FROM pool_configuration_assignment a JOIN pool_configuration_operation_target t
   ON t.organization_id=a.organization_id AND t.operation_id=a.operation_id AND t.target_kind=a.target_kind AND t.target_id=a.target_id AND t.assignment_version=a.version
   WHERE a.organization_id=l.organization_id AND a.device_id=l.device_id AND a.retired_at IS NULL AND t.state IN ('pending','applying'))
 ORDER BY l.device_id,l.next_attempt_at,l.created_at
) pending ORDER BY next_attempt_at,created_at LIMIT 100;

-- name: GetPoolLifecycleTransition :one
SELECT t.*,COALESCE(a.account_id,'')::text AS external_account_id,COALESCE(a.name,'')::text AS account_name,
 COALESCE(w.status,'')::text AS physical_attempt_status,
 (t.reason<>'pairing' OR EXISTS(SELECT 1 FROM pool_pairing_cycle c WHERE c.device_id=t.device_id AND c.cycle_id=t.pairing_cycle_id))::boolean AS current_pairing_cycle
FROM pool_lifecycle_transition t LEFT JOIN hosted_account a ON a.organization_id=t.organization_id AND a.id=t.owner_account_id
LEFT JOIN device_write_attempt w ON w.attempt_id=t.physical_attempt_id
WHERE t.transition_id=$1;

-- name: DeferPoolLifecycleTransition :exec
UPDATE pool_lifecycle_transition SET next_attempt_at=clock_timestamp()+interval '30 seconds',result_code=$2,updated_at=clock_timestamp()
WHERE transition_id=$1 AND state IN ('pending','ready','applying','uncertain');

-- name: FinishPoolLifecycleTransition :execrows
UPDATE pool_lifecycle_transition SET state=$2,result_code=$3,updated_at=clock_timestamp() WHERE transition_id=$1 AND state<>'superseded';

-- name: PreparePoolLifecycleTransition :execrows
UPDATE pool_lifecycle_transition SET target_kind=$2,target_id=$3,reviewed_binding=$4,state='ready',updated_at=clock_timestamp()
WHERE transition_id=$1 AND state='pending';

-- name: LinkPoolLifecycleOperation :exec
UPDATE pool_lifecycle_transition SET operation_id=$2,state='applying',updated_at=clock_timestamp() WHERE transition_id=$1 AND state='ready';

-- name: ListPoolLifecycleModuleInventory :many
-- Missing membership is not proof of emptiness. Require all three slots from
-- complete current inventory and reject empty slots that retain an installation.
SELECT m.id AS module_id,
 COALESCE(inventory.hashboard_inventory_complete AND inventory.unlocated_hashboards IN ('[]'::jsonb,'null'::jsonb)
  AND inventory.observed_at>statement_timestamp()-INTERVAL '2 minutes'
  AND inventory.observed_at<=statement_timestamp()+INTERVAL '5 seconds'
  AND (sqlc.narg(inventory_since)::timestamptz IS NULL OR inventory.observed_at>=sqlc.narg(inventory_since)::timestamptz)
  AND m.last_seen_at=inventory.observed_at AND slots.current_observation,FALSE)::boolean AS inventory_current,
 slots.confirmed_empty::boolean AS confirmed_empty
FROM container_module m JOIN container_tank t ON t.id=m.tank_id
JOIN device d ON d.id=t.device_id
LEFT JOIN container_inventory inventory ON inventory.device_id=d.id AND inventory.org_id=d.org_id
CROSS JOIN LATERAL (
 SELECT count(*)=3 AND COALESCE(bool_and(s.observed_at=inventory.observed_at
  AND s.unavailable_reason='' AND s.occupancy IN ('empty','occupied')
  AND (s.occupancy<>'empty' OR (s.hashboard_id IS NULL AND NOT EXISTS (
   SELECT 1 FROM hashboard_installation i WHERE i.module_id=m.id AND i.position=s.position AND i.removed_at IS NULL
  )))),FALSE) AS current_observation,
 count(*)=3 AND COALESCE(bool_and(s.occupancy='empty' AND s.hashboard_id IS NULL),FALSE) AS confirmed_empty
 FROM hashboard_slot s WHERE s.module_id=m.id
) slots
WHERE d.org_id=$1 AND d.id=$2 AND d.deleted_at IS NULL AND t.present AND m.retired_at IS NULL
ORDER BY m.id;

-- name: CreatePoolLifecycleBoardTransition :exec
INSERT INTO pool_lifecycle_transition(organization_id,device_id,asset_kind,asset_id,owner_account_id,allocation_revision,reason,pairing_cycle_id,configuration_id,revision_id,created_at)
SELECT p.organization_id,p.device_id,7,sqlc.arg(asset_id)::bigint,sqlc.arg(owner_account_id)::bigint,sqlc.arg(allocation_revision)::bigint,'pairing',
 p.pairing_cycle_id,p.pairing_defaults->(sqlc.arg(owner_account_id)::bigint::text)->>'configuration_id',p.pairing_defaults->(sqlc.arg(owner_account_id)::bigint::text)->>'revision_id',p.created_at
FROM pool_lifecycle_transition p WHERE p.transition_id=sqlc.arg(parent_id)::uuid AND p.state='pending'
 AND EXISTS(SELECT 1 FROM pool_pairing_cycle c WHERE c.device_id=p.device_id AND c.cycle_id=p.pairing_cycle_id)
 AND NOT EXISTS(SELECT 1 FROM pool_lifecycle_transition newer WHERE newer.organization_id=p.organization_id AND newer.device_id=p.device_id
  AND newer.asset_kind=7 AND newer.asset_id=sqlc.arg(asset_id)::bigint AND newer.reason='ownership' AND newer.created_at>=p.created_at);

-- name: GetPoolLifecycleAllocation :one
SELECT COALESCE(a.subclient_id,a.client_id,0)::bigint AS owner_account_id,COALESCE(a.revision,0)::bigint AS revision
FROM (SELECT 1) seed LEFT JOIN hosted_account_asset a ON a.organization_id=$1 AND a.kind=$2 AND a.asset_id=$3 AND a.device_id=$4;

-- name: CreateAutomaticPoolConfigurationOperation :one
INSERT INTO pool_configuration_operation(operation_id,organization_id,configuration_id,revision_id,actor_id,lifecycle_id)
VALUES($1,$2,$3,$4,0,$5) RETURNING *;

-- name: GetPreferredContainerPoolPolicy :one
-- Called only after current whole-container ownership and disabled mode are
-- established. Ignore stale ownership, removed boards, ended pairing cycles,
-- and pairing-without-default (which requests no settings change).
SELECT COALESCE((SELECT n.transition_id FROM pool_lifecycle_transition n
 JOIN pool_lifecycle_transition current ON current.transition_id=$1
 LEFT JOIN hosted_account_asset a ON a.organization_id=n.organization_id AND a.kind=n.asset_kind AND a.asset_id=n.asset_id AND a.device_id=n.device_id
 WHERE n.organization_id=current.organization_id AND n.device_id=current.device_id AND n.owner_account_id=current.owner_account_id
  AND n.state='pending' AND n.operation_id IS NULL AND n.physical_attempt_id IS NULL AND n.asset_kind=7
  AND (n.created_at,n.transition_id)>(current.created_at,current.transition_id)
  AND COALESCE(a.subclient_id,a.client_id,0)=n.owner_account_id AND COALESCE(a.revision,0)=n.allocation_revision
  AND EXISTS(SELECT 1 FROM hashboard_installation i WHERE i.hashboard_id=n.asset_id AND i.device_id=n.device_id AND i.removed_at IS NULL)
  AND (n.reason<>'pairing' OR (n.configuration_id IS NOT NULL AND EXISTS(SELECT 1 FROM pool_pairing_cycle c WHERE c.device_id=n.device_id AND c.cycle_id=n.pairing_cycle_id)))
 ORDER BY n.created_at DESC,n.transition_id DESC LIMIT 1),$1)::uuid AS transition_id;

-- name: SupersedeContainerPoolLifecycleTransitions :exec
-- Newer policy replaces older unclaimed applies. A clear retains sibling clears
-- until verified success covers them; it still cancels older pending applies.
UPDATE pool_lifecycle_transition l SET state='superseded',updated_at=clock_timestamp()
FROM pool_lifecycle_transition selected
WHERE l.organization_id=$1 AND l.device_id=$2 AND l.owner_account_id=$3 AND selected.transition_id=$4
 AND (l.created_at,l.transition_id)<(selected.created_at,selected.transition_id)
 AND l.state IN ('pending','deferred') AND l.operation_id IS NULL AND l.physical_attempt_id IS NULL
 AND (selected.configuration_id IS NOT NULL OR l.configuration_id IS NOT NULL);

-- name: CompleteCoveredContainerPoolClears :exec
-- A verified whole-container clear covers only earlier pending clears for the
-- same owner. Keep every sibling request until that success is established.
UPDATE pool_lifecycle_transition sibling SET state='completed',result_code='covered_by_container_clear',updated_at=clock_timestamp()
FROM pool_lifecycle_transition completed
WHERE completed.transition_id=$1 AND completed.state='completed' AND completed.target_kind='device'
 AND completed.configuration_id IS NULL AND sibling.organization_id=completed.organization_id
 AND sibling.device_id=completed.device_id AND sibling.owner_account_id=completed.owner_account_id
 AND sibling.transition_id<>completed.transition_id AND sibling.state IN ('pending','deferred')
 AND sibling.configuration_id IS NULL AND sibling.created_at<=completed.created_at;


-- name: ReconcilePoolLifecycleOperations :exec
-- Also retire intent left by earlier deletions or confirmed board removals.
-- Board retirement is limited to unclaimed work. Retain physical attempts and
-- completed history: supersession never establishes that a write has settled.
-- Separate deleted devices from removed boards so retained failures are only
-- visited for deleted devices, not for every live-controller inventory check.
WITH retired_devices AS (
 UPDATE pool_lifecycle_transition l SET state='superseded',result_code='device_deleted',updated_at=clock_timestamp()
 FROM device d WHERE d.id=l.device_id AND d.org_id=l.organization_id AND d.deleted_at IS NOT NULL
  AND l.state IN ('pending','deferred','ready','applying','uncertain','failed')
 RETURNING l.transition_id
), retired_boards AS (
 UPDATE pool_lifecycle_transition l SET state='superseded',result_code='board_removed',updated_at=clock_timestamp()
 FROM device d WHERE d.id=l.device_id AND d.org_id=l.organization_id AND d.deleted_at IS NULL
  AND l.asset_kind=7 AND l.state IN ('pending','deferred','ready') AND l.operation_id IS NULL AND l.physical_attempt_id IS NULL
  AND NOT EXISTS(SELECT 1 FROM hashboard_installation i WHERE i.hashboard_id=l.asset_id AND i.device_id=l.device_id AND i.removed_at IS NULL)
  AND EXISTS(SELECT 1 FROM hashboard_installation i WHERE i.hashboard_id=l.asset_id AND i.device_id=l.device_id AND i.removed_at IS NOT NULL)
 RETURNING l.transition_id
), retired_deferred AS (
 UPDATE pool_lifecycle_transition l
 SET state='superseded',result_code=CASE
  WHEN l.reason='pairing' AND NOT EXISTS(SELECT 1 FROM pool_pairing_cycle c WHERE c.device_id=l.device_id AND c.cycle_id=l.pairing_cycle_id) THEN 'pairing_cycle_ended'
  ELSE 'ownership_changed' END,updated_at=clock_timestamp()
 FROM device d WHERE d.id=l.device_id AND d.org_id=l.organization_id AND d.deleted_at IS NULL
  AND l.state='deferred'
  AND NOT EXISTS(SELECT 1 FROM retired_boards r WHERE r.transition_id=l.transition_id)
  AND ((l.reason='pairing' AND NOT EXISTS(SELECT 1 FROM pool_pairing_cycle c WHERE c.device_id=l.device_id AND c.cycle_id=l.pairing_cycle_id))
   OR EXISTS(SELECT 1 FROM hosted_account_asset a
    WHERE a.organization_id=l.organization_id AND a.kind=l.asset_kind AND a.asset_id=l.asset_id
     AND (COALESCE(a.subclient_id,a.client_id,0)<>l.owner_account_id OR a.revision<>l.allocation_revision)))
 RETURNING l.transition_id
), retired AS (
 SELECT transition_id FROM retired_devices
 UNION ALL SELECT transition_id FROM retired_boards
 UNION ALL SELECT transition_id FROM retired_deferred
), released AS (
 UPDATE pool_lifecycle_transition l
 SET state='pending',result_code='',next_attempt_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE l.state='deferred'
  AND NOT EXISTS(SELECT 1 FROM retired r WHERE r.transition_id=l.transition_id)
  AND NOT EXISTS(SELECT 1 FROM container_mining_group_state s
   WHERE s.organization_id=l.organization_id AND s.device_id=l.device_id
    AND s.operation_kind='deactivate' AND s.status IN ('pending','applying','blocked'))
 RETURNING l.transition_id
)
UPDATE pool_lifecycle_transition l SET state=CASE WHEN t.state='verified' THEN 'verified' ELSE 'failed' END,
 result_code=t.result_code,updated_at=clock_timestamp()
FROM pool_configuration_operation_target t WHERE l.operation_id=t.operation_id AND l.state='applying'
 AND t.state NOT IN ('pending','applying')
 AND NOT EXISTS(SELECT 1 FROM retired r WHERE r.transition_id=l.transition_id)
 AND NOT EXISTS(SELECT 1 FROM released r WHERE r.transition_id=l.transition_id);

-- name: ListVisiblePoolLifecycleTransitions :many
-- Retirement ends current intent even when it retains the automatic operation
-- ID for history. Only retirements newer than the policy suppress its display.
SELECT l.*,COALESCE(c.name,'')::text AS configuration_name,COALESCE(w.status,'')::text AS physical_attempt_status,
 COALESCE(NULLIF(l.target_kind,''),CASE WHEN l.asset_kind=7 THEN 'hashboard_installation' ELSE 'device' END)::text AS display_kind,
 COALESCE(NULLIF(l.target_id,0),CASE WHEN l.asset_kind=7 THEN i.id ELSE l.device_id END)::bigint AS display_id
FROM pool_lifecycle_transition l
LEFT JOIN device_write_attempt w ON w.attempt_id=l.physical_attempt_id
LEFT JOIN pool_configuration c ON c.organization_id=l.organization_id AND c.configuration_id=l.configuration_id
LEFT JOIN hashboard_installation i ON l.asset_kind=7 AND i.hashboard_id=l.asset_id AND i.device_id=l.device_id AND i.removed_at IS NULL
LEFT JOIN hosted_account_asset owner ON owner.organization_id=l.organization_id AND owner.kind=l.asset_kind AND owner.asset_id=l.asset_id
WHERE l.organization_id=sqlc.arg(organization_id) AND l.owner_account_id=sqlc.arg(owner_account_id)::bigint
 AND (l.device_id=ANY(sqlc.arg(device_ids)::bigint[]) OR i.id=ANY(sqlc.arg(installation_ids)::bigint[])
  OR (l.asset_kind=0 AND l.reason='pairing' AND l.state='pending' AND l.result_code='inventory_unavailable'
   AND EXISTS(SELECT 1 FROM pool_pairing_cycle cycle WHERE cycle.device_id=l.device_id AND cycle.cycle_id=l.pairing_cycle_id)
   AND EXISTS(SELECT 1 FROM hashboard_installation selected WHERE selected.device_id=l.device_id
    AND selected.removed_at IS NULL AND selected.id=ANY(sqlc.arg(installation_ids)::bigint[]))))
 AND l.state<>'superseded' AND (l.asset_kind<>0 OR l.state IN ('pending','deferred'))
 AND (l.asset_kind<>7 OR l.target_id>0 OR i.id IS NOT NULL)
 AND COALESCE(owner.subclient_id,owner.client_id,0)=l.owner_account_id AND COALESCE(owner.revision,0)=l.allocation_revision
 AND NOT EXISTS(SELECT 1 FROM pool_configuration_assignment a WHERE a.organization_id=l.organization_id
  AND a.device_id=l.device_id AND a.target_kind=COALESCE(NULLIF(l.target_kind,''),CASE WHEN l.asset_kind=7 THEN 'hashboard_installation' ELSE 'device' END)
  AND a.target_id=COALESCE(NULLIF(l.target_id,0),CASE WHEN l.asset_kind=7 THEN i.id ELSE l.device_id END)
  AND ((a.operation_id IS DISTINCT FROM l.operation_id AND a.updated_at>l.created_at)
   OR a.retired_at>l.created_at))
ORDER BY l.created_at DESC,l.transition_id DESC;

-- name: PoolConfigurationHasPendingLifecycle :one
SELECT (EXISTS(SELECT 1 FROM pool_lifecycle_transition l WHERE l.organization_id=$1 AND l.configuration_id=$2 AND l.state IN ('pending','deferred','ready','applying'))
 OR EXISTS(SELECT 1 FROM pool_lifecycle_transition p,jsonb_each(p.pairing_defaults) entry
 WHERE p.organization_id=$1 AND p.asset_kind=0 AND p.state IN ('pending','deferred') AND entry.value->>'configuration_id'=$2))::boolean AS pending;

-- name: PoolLifecycleHasNewerAssignment :one
-- Automatic assignments retain their policy's ordering even when processed late.
-- Later manual assignments and retirements still supersede queued policy.
SELECT EXISTS(SELECT 1 FROM pool_configuration_assignment a JOIN pool_lifecycle_transition l ON l.transition_id=$1
 LEFT JOIN pool_configuration_operation o ON o.organization_id=a.organization_id AND o.operation_id=a.operation_id
 LEFT JOIN pool_lifecycle_transition origin ON origin.organization_id=o.organization_id AND origin.transition_id=o.lifecycle_id
 WHERE a.organization_id=l.organization_id AND a.device_id=l.device_id
 AND a.operation_id IS DISTINCT FROM l.operation_id
 AND (COALESCE(origin.created_at,a.updated_at)>l.created_at OR a.retired_at>l.created_at)
 AND ((a.target_kind='device') OR (a.target_kind='hashboard_installation' AND EXISTS(SELECT 1 FROM hashboard_installation i WHERE i.id=a.target_id AND i.hashboard_id=l.asset_id AND l.asset_kind=7))));

-- name: RetryUndispatchedPoolLifecycleRemoval :exec
-- Require explicit no-dispatch evidence from the direct executor plus a
-- completed attempt. Failed verification of an ordered write can also have an
-- empty physical receipt; that receipt alone must never authorize a retry.
UPDATE pool_lifecycle_transition l SET state='ready',physical_attempt_id=NULL,next_attempt_at=clock_timestamp()+interval '30 seconds',updated_at=clock_timestamp()
FROM device_write_attempt w WHERE l.transition_id=$1 AND l.physical_attempt_id=w.attempt_id
 AND pool_lifecycle_clear_retryable(l,w);

-- name: ReprepareUndispatchedPoolLifecycleRemoval :exec
-- Admission claims ready -> applying in the same transaction as its attempt.
-- Reset only unclaimed clears. Preparation then recomputes target and binding
-- from the original asset, including the current CT1 mining-group mode.
UPDATE pool_lifecycle_transition SET state='pending',updated_at=clock_timestamp()
WHERE transition_id=$1 AND state='ready' AND reason='ownership' AND configuration_id IS NULL AND physical_attempt_id IS NULL;

-- name: GetReplacedHashboardPoolConfiguration :one
-- The configuration the outgoing board is currently running, read before the
-- replacement clears its allocation. A suggested replacement exists only for a
-- vanished board, and when inventory closes that board's installation it also
-- retires its pool assignment (hashboards.go RetirePoolConfigurationEquipmentAssignments),
-- so the current configuration is usually already retired by confirmation time.
-- Match the live assignment, or a retired one that inventory retired no earlier
-- than it closed the installation: the installation's removed_at is stamped with
-- the earlier observation time and the retirement with a later clock_timestamp(),
-- so retired_at >= removed_at identifies the ingestion that closed this board and
-- excludes an assignment retired earlier by a reallocation to a different owner.
-- Empty when the board carried no configuration, so the incoming board keeps the
-- owner default the allocation trigger enqueues.
-- Scope the configuration to the incoming board's owner (owner_account_id, the
-- account the replacement enqueues the transition under). A retired assignment
-- can outlive an ownership change the recall never stamped onto it -- e.g. a
-- subclient board that vanished, then the parent recalled its allocation before
-- the host confirmed -- leaving a configuration owned by a different account.
-- Inheriting that one would enqueue a transition the pool worker cannot apply
-- (GetPoolConfigurationRevision requires the configuration belong to the current
-- owner), so match ownership the same way and fall back to the owner default.
-- Resolve the board's single latest installation first, then read only its
-- assignment. A board that vanished and returned has a newer installation; if the
-- board was explicitly unassigned since, that latest installation has no eligible
-- assignment and nothing is inherited. Scanning every historical installation
-- would otherwise resurrect an obsolete configuration from a superseded one.
WITH latest_installation AS (
 SELECT i.id, i.removed_at
 FROM hashboard_installation i
 WHERE i.hashboard_id=sqlc.arg(old_asset_id)::bigint
 ORDER BY (i.removed_at IS NULL) DESC,i.installed_at DESC,i.id DESC
 LIMIT 1
)
SELECT c.configuration_id,c.current_revision_id::text AS revision_id
FROM latest_installation i
JOIN pool_configuration_assignment a ON a.target_kind='hashboard_installation' AND a.target_id=i.id
JOIN pool_configuration c ON c.organization_id=a.organization_id AND c.configuration_id=a.configuration_id
WHERE a.organization_id=sqlc.arg(organization_id)::bigint AND a.device_id=sqlc.arg(device_id)::bigint
 AND (a.retired_at IS NULL OR (i.removed_at IS NOT NULL AND a.retired_at>=i.removed_at))
 AND c.account_id IS NOT DISTINCT FROM sqlc.narg(owner_account_id)::bigint
 AND NOT c.archived AND c.current_revision_id IS NOT NULL
LIMIT 1;

-- name: OverrideReplacementHashboardPoolConfiguration :exec
-- On replacement the ownership trigger has already enqueued the new owner's
-- default configuration for the incoming board. Replace that with the outgoing
-- board's configuration (captured before the allocation change) at its current
-- revision: supersede the default transition and enqueue one citing the given
-- configuration, copying owner/revision from the superseded row so it stays
-- consistent. A no-op when the given configuration already matches the one the
-- trigger enqueued.
WITH pending AS (
 SELECT p.* FROM pool_lifecycle_transition p
 WHERE p.organization_id=sqlc.arg(organization_id)::bigint AND p.asset_kind=7 AND p.asset_id=sqlc.arg(new_asset_id)::bigint
  AND p.reason='ownership' AND p.state='pending' AND p.operation_id IS NULL AND p.physical_attempt_id IS NULL
 ORDER BY p.created_at DESC,p.transition_id DESC LIMIT 1
), target AS (
 SELECT p.transition_id,p.organization_id,p.device_id,p.asset_id,p.owner_account_id,p.allocation_revision
 FROM pending p WHERE sqlc.arg(configuration_id)::text IS DISTINCT FROM p.configuration_id
), superseded AS (
 UPDATE pool_lifecycle_transition l SET state='superseded',updated_at=clock_timestamp()
 FROM target t WHERE l.transition_id=t.transition_id
 RETURNING t.organization_id,t.device_id,t.asset_id,t.owner_account_id,t.allocation_revision
)
INSERT INTO pool_lifecycle_transition
 (organization_id,device_id,asset_kind,asset_id,owner_account_id,allocation_revision,reason,configuration_id,revision_id)
SELECT organization_id,device_id,7,asset_id,owner_account_id,allocation_revision,'ownership',sqlc.arg(configuration_id)::text,sqlc.arg(revision_id)::text
FROM superseded;

-- name: PreserveAllocatedDevicePools :exec
-- Suppress only the newly queued clears, before the allocation transaction
-- commits. A captured client default and work for other assets stay intact.
UPDATE pool_lifecycle_transition l
SET state='superseded', result_code='kept_device_pools', updated_at=clock_timestamp()
FROM hosted_account_asset a
JOIN jsonb_to_recordset(sqlc.arg(selected_assets)::jsonb) AS selected(kind int, id bigint)
 ON selected.kind=a.kind AND selected.id=a.asset_id
WHERE l.organization_id=sqlc.arg(organization_id) AND a.organization_id=l.organization_id
 AND l.owner_account_id=sqlc.arg(owner_account_id) AND a.client_id=l.owner_account_id AND a.subclient_id IS NULL
 AND l.asset_kind=a.kind AND l.asset_id=a.asset_id AND l.device_id=a.device_id AND l.allocation_revision=a.revision
 AND l.reason='ownership' AND l.configuration_id IS NULL AND l.state IN ('pending','deferred');

-- name: ContainerHasPreservedBoardPools :one
-- A pending board clear must not expand to cover a sibling whose current
-- allocation preserved its pools. Ignore retired allocations and absent boards.
SELECT EXISTS (
 SELECT 1 FROM pool_lifecycle_transition l
 JOIN hosted_account_asset a ON a.organization_id=l.organization_id AND a.device_id=l.device_id
  AND a.kind=l.asset_kind AND a.asset_id=l.asset_id AND a.revision=l.allocation_revision
  AND a.client_id=l.owner_account_id AND a.subclient_id IS NULL
 JOIN hashboard_installation i ON i.device_id=l.device_id AND i.hashboard_id=l.asset_id AND i.removed_at IS NULL
 WHERE l.organization_id=$1 AND l.device_id=$2 AND l.asset_kind=7
  AND l.reason='ownership' AND l.state='superseded' AND l.result_code='kept_device_pools'
);

-- name: ListAllocationPoolSources :many
-- SetHostedAccountAsset and the retirement trigger both use CURRENT_TIMESTAMP.
-- Match the same transaction and the exact kept allocation, including for
-- earlier allocations. An older tombstone or a later reassignment cannot match.
SELECT a.configuration_id, a.revision_id, c.name, r.slots,
 COALESCE(existing.configuration_id,'')::text AS copy_id,
 array_agg(a.target_id) FILTER (WHERE a.target_kind='device')::bigint[] AS device_ids,
 array_agg(a.target_id) FILTER (WHERE a.target_kind='hashboard_installation')::bigint[] AS installation_ids
FROM jsonb_array_elements(sqlc.arg(selected_assets)::jsonb) WITH ORDINALITY AS s(asset, position)
JOIN hosted_account_asset h ON h.organization_id=sqlc.arg(organization_id)
 AND h.kind=(s.asset->>'kind')::int AND h.asset_id=(s.asset->>'id')::bigint
 AND h.client_id=sqlc.arg(owner_account_id)::bigint AND h.subclient_id IS NULL
JOIN pool_lifecycle_transition l ON l.organization_id=h.organization_id AND l.device_id=h.device_id
 AND l.asset_kind=h.kind AND l.asset_id=h.asset_id AND l.allocation_revision=h.revision
 AND l.owner_account_id=h.client_id AND l.reason='ownership' AND l.state='superseded' AND l.result_code='kept_device_pools'
LEFT JOIN hashboard_installation i ON h.kind=7 AND i.hashboard_id=h.asset_id AND i.device_id=h.device_id AND i.removed_at IS NULL
JOIN pool_configuration_assignment a ON a.organization_id=h.organization_id AND a.device_id=h.device_id
 AND a.retired_at=h.updated_at
 AND ((a.target_kind='device' AND h.kind=5 AND a.target_id=h.device_id)
  OR (a.target_kind='hashboard_installation' AND a.target_id=i.id))
JOIN pool_configuration c ON c.organization_id=a.organization_id AND c.configuration_id=a.configuration_id
 AND c.account_id IS NULL AND NOT c.archived
JOIN pool_configuration_revision r ON r.organization_id=a.organization_id AND r.configuration_id=a.configuration_id
 AND r.revision_id=a.revision_id
-- Each client imports a host revision once. Sync and library edits share
-- the organization lock. An edited or archived copy loses its mapping.
LEFT JOIN pool_configuration_import m ON m.organization_id=h.organization_id AND m.source_kind='hosted_revision'
 AND m.source_id='allocation:' || h.client_id::text AND m.source_version=a.revision_id
LEFT JOIN pool_configuration existing ON existing.organization_id=h.organization_id AND existing.account_id=h.client_id
 AND existing.configuration_id=m.configuration_id AND existing.current_revision_id=m.revision_id AND NOT existing.archived
-- A whole-container assignment can replace board settings without changing the retired board rows.
-- Removing that assignment with Keep device settings does not restore the old pools.
WHERE NOT EXISTS (
 SELECT 1 FROM pool_configuration_assignment other
 WHERE other.organization_id=a.organization_id AND other.device_id=a.device_id
  AND other.target_kind<>a.target_kind AND (other.retired_at IS NULL OR other.updated_at>h.updated_at)
)
GROUP BY a.configuration_id, a.revision_id, c.name, r.slots, existing.configuration_id
ORDER BY min(s.position);

-- name: AdoptAllocatedPoolCopy :one
-- Reuse only the selected rows retired by this ownership change. Drop any
-- previous board snapshot so readback compares against the client's revision.
WITH adopted AS (
 UPDATE pool_configuration_assignment a
 SET configuration_id=c.configuration_id, revision_id=c.current_revision_id,
  operation_id=NULL, adopted_at=clock_timestamp(), version=a.version+1,
  retired_at=NULL, updated_at=clock_timestamp()
 FROM pool_configuration c
 JOIN pool_configuration_import m ON m.organization_id=c.organization_id AND m.source_kind='hosted_revision'
  AND m.source_id='allocation:' || c.account_id::text AND m.configuration_id=c.configuration_id
  AND m.revision_id=c.current_revision_id
 WHERE a.organization_id=sqlc.arg(organization_id) AND a.retired_at IS NOT NULL
  AND a.configuration_id=sqlc.arg(source_id) AND a.revision_id=sqlc.arg(source_revision)
  AND ((a.target_kind='device' AND a.target_id=ANY(sqlc.arg(device_ids)::bigint[]))
    OR (a.target_kind='hashboard_installation' AND a.target_id=ANY(sqlc.arg(installation_ids)::bigint[])))
  AND c.organization_id=a.organization_id AND c.configuration_id=sqlc.arg(copy_id)
  AND m.source_version=a.revision_id
  AND c.account_id=sqlc.arg(owner_account_id)::bigint AND NOT c.archived
 RETURNING a.organization_id, a.target_kind, a.target_id
), discarded AS (
 DELETE FROM pool_configuration_board_intent p USING adopted a
 WHERE a.target_kind='hashboard_installation' AND p.organization_id=a.organization_id AND p.installation_id=a.target_id
)
SELECT count(*) FROM adopted;
