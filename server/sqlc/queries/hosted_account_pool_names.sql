-- name: ListAllocatedPoolNames :many
-- Bind the second read to the site, device and allocation that ListAssets
-- authorized. A missing row means unavailable, not an empty assignment.
WITH selected AS (
 SELECT DISTINCT (value->>'kind')::int AS kind, (value->>'asset_id')::bigint AS asset_id,
  (value->>'device_id')::bigint AS device_id, (value->>'site_id')::bigint AS site_id,
  (value->>'revision')::bigint AS revision
 FROM jsonb_array_elements(sqlc.arg(selected_assets)::jsonb)
), installed AS (
 SELECT i.id, i.device_id, i.hashboard_id, i.site_id
 FROM hashboard_installation i
 JOIN hashboard_slot s ON s.module_id=i.module_id AND s.position=i.position
  AND s.hashboard_id=i.hashboard_id AND s.occupancy='occupied'
 JOIN container_module m ON m.id=i.module_id AND m.retired_at IS NULL
 JOIN container_tank t ON t.id=m.tank_id AND t.device_id=i.device_id AND t.present
 WHERE i.removed_at IS NULL AND i.hashboard_id IN (SELECT asset_id FROM selected WHERE kind=7)
), allocated AS (
 SELECT r.kind, r.asset_id, r.device_id, COALESCE(h.subclient_id,h.client_id) AS owner_id,
        i.id AS installation_id
 FROM selected r
 JOIN device d ON d.org_id=sqlc.arg(organization_id) AND d.id=r.device_id AND d.deleted_at IS NULL
  AND COALESCE(d.site_id,0)=r.site_id
 -- Mixed modules can include host boards with no allocation. Their NULL owner
 -- cannot match a client configuration or the host's own pool library.
 LEFT JOIN hosted_account_asset h ON h.organization_id=d.org_id AND h.kind=r.kind AND h.asset_id=r.asset_id
 LEFT JOIN installed i ON r.kind=7 AND i.hashboard_id=r.asset_id
  AND i.device_id=r.device_id AND i.site_id IS NOT DISTINCT FROM d.site_id
 WHERE COALESCE(h.revision,0)=r.revision AND (h.device_id IS NULL OR h.device_id=r.device_id)
  AND ((r.kind=5 AND r.asset_id=r.device_id) OR (r.kind=7 AND i.id IS NOT NULL))
), containers AS (
 -- Use the last recorded mode for saved assignments, even during a refresh.
 -- A whole-container assignment needs complete membership and one owner.
 SELECT a.device_id, a.owner_id
 FROM (SELECT DISTINCT device_id, owner_id FROM allocated WHERE kind=7) a
 JOIN container_mining_group_state g ON g.device_id=a.device_id AND g.organization_id=sqlc.arg(organization_id)
 WHERE g.status NOT IN ('pending','applying','blocked')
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
SELECT a.kind::int AS kind, a.asset_id::bigint AS asset_id,
 COALESCE(saved.configuration_id,'')::text AS configuration_id, COALESCE(saved.name,'')::text AS name
FROM allocated a
LEFT JOIN containers ct ON ct.device_id=a.device_id AND ct.owner_id=a.owner_id
LEFT JOIN LATERAL (
 SELECT c.configuration_id, c.name, p.target_kind
 FROM pool_configuration_assignment p
 JOIN pool_configuration c ON c.organization_id=p.organization_id AND c.configuration_id=p.configuration_id
  AND c.account_id=a.owner_id AND NOT c.archived
 WHERE p.organization_id=sqlc.arg(organization_id) AND p.device_id=a.device_id AND p.retired_at IS NULL
  AND ((p.target_kind='device' AND p.target_id=a.device_id)
    OR (p.target_kind='hashboard_installation' AND p.target_id=a.installation_id))
 ORDER BY (p.target_kind='hashboard_installation') DESC
 LIMIT 1
) saved ON true
WHERE a.kind=5 OR saved.target_kind IS DISTINCT FROM 'device' OR ct.device_id IS NOT NULL;
