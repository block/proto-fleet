-- name: RetirePoolConfigurationEquipmentAssignments :exec
-- Explicit lifecycle action. The caller retains inventory/deletion locks and
-- commits retirement and supersession with the physical change. Never erase
-- the device-write journal: superseding intent is not proof of physical drain.
-- A listed board's assignment is retired only when the board is installed on
-- another controller. Module identity, module or slot changes on the same
-- controller keep it, and so does a board that is absent from inventory.
WITH lifecycle AS (
 UPDATE pool_lifecycle_transition l
 SET state='superseded',result_code='device_deleted',updated_at=clock_timestamp()
 FROM device d
 WHERE d.org_id=sqlc.arg(organization_id) AND d.org_id=l.organization_id AND d.id=l.device_id
  AND d.deleted_at IS NOT NULL AND d.device_identifier=ANY(sqlc.arg(device_identifiers)::text[])
  AND l.state IN ('pending','ready','applying','uncertain','failed')
), retired AS (
 UPDATE pool_configuration_assignment a
 SET retired_at=clock_timestamp(),version=a.version+1,updated_at=clock_timestamp()
 WHERE a.organization_id=sqlc.arg(organization_id) AND a.retired_at IS NULL
  AND ((a.target_kind='hashboard' AND a.target_id=ANY(sqlc.arg(hashboard_ids)::bigint[])
    AND EXISTS (SELECT 1 FROM hashboard_installation i
     WHERE i.hashboard_id=a.target_id AND i.device_id<>a.device_id AND i.removed_at IS NULL)
    AND NOT EXISTS (SELECT 1 FROM hashboard_installation i
     WHERE i.hashboard_id=a.target_id AND i.device_id=a.device_id AND i.removed_at IS NULL))
   OR EXISTS (SELECT 1 FROM device d WHERE d.org_id=a.organization_id AND d.id=a.device_id
    AND d.device_identifier=ANY(sqlc.arg(device_identifiers)::text[])))
 RETURNING a.organization_id,a.target_kind,a.target_id
)
UPDATE pool_configuration_operation_target t SET state='superseded',updated_at=clock_timestamp()
FROM retired a WHERE t.organization_id=a.organization_id AND t.target_kind=a.target_kind AND t.target_id=a.target_id
 AND t.state IN ('pending','applying','failed','different','applied_unverified');
