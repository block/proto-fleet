-- name: CreatePortalPoolConfiguration :one
INSERT INTO pool_configuration(configuration_id,organization_id,account_id,name,portal_managed)
VALUES($1,$2,$3,$4,TRUE) RETURNING *;

-- name: GetPortalPoolRequest :one
SELECT * FROM pool_portal_request WHERE organization_id=$1 AND account_id=$2 AND request_id=$3;

-- name: SavePortalPoolRequest :exec
INSERT INTO pool_portal_request(organization_id,account_id,request_id,request_mac,operation_id) VALUES($1,$2,$3,$4,$5);

-- name: GetPoolOperationKey :one
SELECT api_key_id FROM pool_configuration_operation WHERE organization_id=$1 AND operation_id=$2;

-- name: GetHashboardReadback :one
SELECT * FROM pool_hashboard_readback WHERE organization_id=$1 AND installation_id=$2
 AND account_id=$3 AND assignment_version=$4 AND configuration_id=$5
 AND binding=pool_hashboard_readback_binding(installation_id);

-- name: SaveHashboardReadback :exec
INSERT INTO pool_hashboard_readback(organization_id,installation_id,account_id,assignment_version,configuration_id,state,result_code,expected,reported,observed_at,binding)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,sqlc.narg(observed_at),pool_hashboard_readback_binding($2))
ON CONFLICT(installation_id) DO UPDATE SET
 account_id=EXCLUDED.account_id,assignment_version=EXCLUDED.assignment_version,configuration_id=EXCLUDED.configuration_id,
 binding=EXCLUDED.binding,state=EXCLUDED.state,result_code=EXCLUDED.result_code,expected=EXCLUDED.expected,checked_at=EXCLUDED.checked_at,
 reported=CASE WHEN EXCLUDED.observed_at IS NOT NULL THEN EXCLUDED.reported
  WHEN pool_hashboard_readback.binding=EXCLUDED.binding AND pool_hashboard_readback.account_id=EXCLUDED.account_id AND pool_hashboard_readback.assignment_version=EXCLUDED.assignment_version
   AND pool_hashboard_readback.configuration_id=EXCLUDED.configuration_id THEN pool_hashboard_readback.reported ELSE '[]'::jsonb END,
 observed_at=CASE WHEN EXCLUDED.observed_at IS NOT NULL THEN EXCLUDED.observed_at
  WHEN pool_hashboard_readback.binding=EXCLUDED.binding AND pool_hashboard_readback.account_id=EXCLUDED.account_id AND pool_hashboard_readback.assignment_version=EXCLUDED.assignment_version
   AND pool_hashboard_readback.configuration_id=EXCLUDED.configuration_id THEN pool_hashboard_readback.observed_at END;

-- name: RegisterPoolReadbackControllers :exec
INSERT INTO pool_readback_schedule(device_id)
SELECT DISTINCT i.device_id FROM hashboard_installation i JOIN device d ON d.id=i.device_id
WHERE i.removed_at IS NULL AND d.deleted_at IS NULL
ON CONFLICT DO NOTHING;

-- name: ClaimPoolReadbackControllers :many
UPDATE pool_readback_schedule s SET next_check_at=clock_timestamp()+INTERVAL '2 minutes'
WHERE s.device_id IN (SELECT p.device_id FROM pool_readback_schedule p JOIN device d ON d.id=p.device_id
 WHERE p.next_check_at<=clock_timestamp() AND d.deleted_at IS NULL
 ORDER BY p.next_check_at,p.device_id LIMIT 4 FOR UPDATE OF p SKIP LOCKED)
RETURNING s.device_id;

-- name: FinishPoolReadbackController :exec
UPDATE pool_readback_schedule SET
 failures=CASE WHEN sqlc.arg(failed)::boolean THEN LEAST(failures+1,4) ELSE 0 END,
 next_check_at=clock_timestamp()+INTERVAL '1 minute' *
 CASE WHEN sqlc.arg(failed)::boolean THEN power(2,LEAST(failures+1,4)) ELSE 1 END
WHERE device_id=$1;

-- name: GetPoolReadbackController :one
SELECT org_id FROM device WHERE id=$1 AND deleted_at IS NULL;

-- name: ListPoolReadbackInstallations :many
SELECT id FROM hashboard_installation WHERE device_id=$1 AND removed_at IS NULL ORDER BY id;

-- name: HasInvalidHashboardReadback :one
SELECT EXISTS(SELECT 1 FROM pool_hashboard_readback
 WHERE organization_id=$1 AND installation_id=$2 AND account_id=$3
 AND assignment_version=$4 AND configuration_id=$5
 AND binding IS DISTINCT FROM pool_hashboard_readback_binding(installation_id))::boolean;

-- name: GetPoolReadbackSnapshot :one
-- Include assignment/work changes and newer evidence publications even when
-- the physical binding is unchanged. A delayed read cannot replace a newer check.
SELECT jsonb_build_array(
 (SELECT jsonb_agg(jsonb_build_array(i.id,pool_hashboard_readback_binding(i.id)) ORDER BY i.id)
  FROM hashboard_installation i WHERE i.device_id=$1 AND i.removed_at IS NULL),
 (SELECT jsonb_agg(to_jsonb(a) ORDER BY a.target_kind,a.target_id)
  FROM pool_configuration_assignment a WHERE a.device_id=$1 AND a.retired_at IS NULL),
 (SELECT jsonb_agg(to_jsonb(w) ORDER BY w.operation_id,w.target_kind,w.target_id)
  FROM pool_configuration_operation_target w JOIN pool_configuration_assignment a
   ON a.organization_id=w.organization_id AND a.target_kind=w.target_kind AND a.target_id=w.target_id
  WHERE a.device_id=$1 AND a.retired_at IS NULL AND w.operation_id=a.operation_id AND w.assignment_version=a.version),
 (SELECT jsonb_agg(to_jsonb(l) ORDER BY l.transition_id)
  FROM pool_lifecycle_transition l WHERE l.device_id=$1 AND l.state<>'superseded'),
 (SELECT jsonb_agg(jsonb_build_array(r.installation_id,r.checked_at) ORDER BY r.installation_id)
  FROM pool_hashboard_readback r JOIN hashboard_installation i ON i.id=r.installation_id WHERE i.device_id=$1),
 (SELECT jsonb_agg(jsonb_build_array(o.target_kind,o.target_id,o.observed_at) ORDER BY o.target_kind,o.target_id)
  FROM pool_configuration_observation o JOIN pool_configuration_assignment a
   ON a.organization_id=o.organization_id AND a.target_kind=o.target_kind AND a.target_id=o.target_id
  WHERE a.device_id=$1 AND a.retired_at IS NULL)
)::jsonb AS snapshot;

-- name: ListPoolReadbackBoundaries :many
SELECT i.id AS installation_id,
 NOT EXISTS(SELECT 1 FROM pool_lifecycle_transition l WHERE l.device_id=i.device_id
  AND (l.asset_kind<>7 OR l.asset_id=i.hashboard_id)
  AND l.state IN ('pending','ready','applying','failed','uncertain'))::boolean AS settled
FROM hashboard_installation i WHERE i.device_id=$1 AND i.removed_at IS NULL;

-- name: DeleteHashboardReadback :exec
DELETE FROM pool_hashboard_readback WHERE installation_id=$1;

-- name: ListPoolReadbackAssignments :many
SELECT a.*,c.account_id FROM pool_configuration_assignment a
JOIN pool_configuration c ON c.organization_id=a.organization_id AND c.configuration_id=a.configuration_id
WHERE a.organization_id=$1 AND
 ((a.target_kind='hashboard_installation' AND a.target_id=ANY(sqlc.arg(installation_ids)::bigint[]))
 OR (a.target_kind='device' AND a.target_id=ANY(sqlc.arg(device_ids)::bigint[])));

-- name: ListHashboardReadbacks :many
SELECT sqlc.embed(r), COALESCE(r.binding=pool_hashboard_readback_binding(r.installation_id),false)::boolean AS binding_valid
FROM pool_hashboard_readback r JOIN hashboard_installation i ON i.id=r.installation_id
WHERE r.organization_id=$1 AND r.account_id=$2 AND r.installation_id=ANY(sqlc.arg(installation_ids)::bigint[])
 AND NOT EXISTS(SELECT 1 FROM pool_lifecycle_transition l WHERE l.device_id=i.device_id
  AND (l.asset_kind<>7 OR l.asset_id=i.hashboard_id)
  AND l.state IN ('pending','ready','applying','failed','uncertain'));

-- name: ListPoolReadbackRevisions :many
SELECT r.* FROM pool_configuration_revision r JOIN pool_configuration c
 ON c.organization_id=r.organization_id AND c.configuration_id=r.configuration_id
WHERE r.organization_id=$1 AND c.account_id IS NOT DISTINCT FROM sqlc.narg(account_id)::bigint
 AND r.revision_id=ANY(sqlc.arg(revision_ids)::text[]);

-- name: ListPoolReadbackAdoptedSlots :many
SELECT a.target_id,s.slots FROM pool_configuration_assignment a
JOIN pool_configuration_board_intent b ON b.organization_id=a.organization_id AND b.installation_id=a.target_id AND b.device_id=a.device_id
JOIN pool_configuration_group_snapshot s ON s.organization_id=b.organization_id AND s.device_id=b.device_id AND s.snapshot_id=b.group_snapshot_id
WHERE a.organization_id=$1 AND a.target_kind='hashboard_installation' AND a.target_id=ANY(sqlc.arg(installation_ids)::bigint[])
 AND a.retired_at IS NULL AND a.operation_id IS NULL
 AND s.configuration_id=a.configuration_id AND s.revision_id=a.revision_id;

-- name: ListPoolReadbackRuntimes :many
SELECT d.id,d.device_identifier,COALESCE(d.worker_name,'')::text AS worker_name,
 (d.worker_name IS NOT NULL)::boolean AS worker_name_set,COALESCE(d.mac_address,'')::text AS mac_address,
 dd.id AS discovery_id,dd.driver_name,COALESCE(dd.manufacturer,'')::text AS manufacturer,COALESCE(dd.model,'')::text AS model,
 dd.device_class,f.epoch,f.state,device_write_identity_keys(d.id)::text[] AS identity_keys
FROM device d JOIN discovered_device dd ON dd.id=d.discovered_device_id AND dd.org_id=d.org_id
JOIN device_write_fence f ON f.device_id=d.id AND f.organization_id=d.org_id
WHERE d.org_id=$1 AND d.id=ANY(sqlc.arg(device_ids)::bigint[]) AND d.deleted_at IS NULL AND dd.deleted_at IS NULL;
