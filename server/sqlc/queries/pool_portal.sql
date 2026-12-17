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
