-- name: ListAllocatedPoolNames :many
-- The host can see the saved name for the current allocation. Do not read
-- revisions, credentials, retired assignments or a previous owner's library.
WITH installed AS (
 SELECT i.id, i.device_id, i.hashboard_id, i.site_id
 FROM hashboard_installation i
 JOIN hashboard_slot s ON s.module_id=i.module_id AND s.position=i.position
  AND s.hashboard_id=i.hashboard_id AND s.occupancy='occupied'
 JOIN container_module m ON m.id=i.module_id AND m.retired_at IS NULL
 JOIN container_tank t ON t.id=m.tank_id AND t.device_id=i.device_id AND t.present
 WHERE i.removed_at IS NULL AND i.hashboard_id=ANY(sqlc.arg(hashboard_ids)::bigint[])
), allocated AS (
 SELECT h.kind, h.asset_id, h.device_id, COALESCE(h.subclient_id,h.client_id) AS owner_id,
        i.id AS installation_id
 FROM hosted_account_asset h
 JOIN device d ON d.org_id=h.organization_id AND d.id=h.device_id AND d.deleted_at IS NULL
 LEFT JOIN installed i ON h.kind=7 AND i.hashboard_id=h.asset_id
  AND i.device_id=h.device_id AND i.site_id IS NOT DISTINCT FROM d.site_id
 WHERE h.organization_id=sqlc.arg(organization_id) AND h.client_id IS NOT NULL
  AND ((h.kind=5 AND h.asset_id=ANY(sqlc.arg(miner_ids)::bigint[]))
    OR (h.kind=7 AND h.asset_id=ANY(sqlc.arg(hashboard_ids)::bigint[]) AND i.id IS NOT NULL))
), containers AS (
 -- As in ListPoolEquipmentAssignments, the container must have complete
 -- membership and one owner. Only use it when mining groups are disabled.
 SELECT a.device_id, a.owner_id
 FROM (SELECT DISTINCT device_id, owner_id FROM allocated WHERE kind=7) a
 JOIN container_mining_group_state g ON g.device_id=a.device_id AND g.organization_id=sqlc.arg(organization_id)
 WHERE g.observed_at IS NOT NULL AND g.status NOT IN ('pending','applying','blocked')
  AND g.observed->>'supported'='true' AND g.observed->>'enabled'='false'
  AND COALESCE(g.observed->>'pending','false')='false' AND COALESCE(g.observed->>'suspended','false')='false'
  AND NOT EXISTS (
   SELECT 1 FROM container_module m JOIN container_tank t ON t.id=m.tank_id
   LEFT JOIN hosted_module_membership mm ON mm.module_id=m.id AND mm.org_id=g.organization_id
   LEFT JOIN LATERAL unnest(mm.board_ids) b(id) ON true
   LEFT JOIN hosted_account_asset h ON h.organization_id=g.organization_id AND h.kind=7 AND h.asset_id=b.id
   WHERE t.device_id=a.device_id AND t.present AND m.retired_at IS NULL
    AND (mm.module_id IS NULL OR COALESCE(h.subclient_id,h.client_id,0)<>a.owner_id))
)
SELECT a.kind, a.asset_id, c.configuration_id, c.name
FROM allocated a
LEFT JOIN containers ct ON ct.device_id=a.device_id AND ct.owner_id=a.owner_id
JOIN pool_configuration_assignment p ON p.organization_id=sqlc.arg(organization_id)
 AND p.device_id=a.device_id AND p.retired_at IS NULL
 AND ((p.target_kind='device' AND p.target_id=a.device_id AND (a.kind=5 OR ct.device_id IS NOT NULL))
   OR (p.target_kind='hashboard_installation' AND p.target_id=a.installation_id AND ct.device_id IS NULL))
JOIN pool_configuration c ON c.organization_id=p.organization_id AND c.configuration_id=p.configuration_id
 AND c.account_id=a.owner_id AND NOT c.archived;
