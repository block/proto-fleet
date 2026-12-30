-- name: ListHostedAccountModuleBoards :many
-- One row per board position. Board columns are set only for a current board
-- that the account holds (any board for the host root). Each reading, state and
-- issue must fit wholly within that board's allocation window and site.
WITH module AS (
 SELECT m.id, m.position AS module_position, t.position AS tank_position, d.site_id, d.device_identifier, m.issues
 FROM container_module m JOIN container_tank t ON t.id=m.tank_id
 JOIN device d ON d.id=t.device_id JOIN discovered_device dd ON dd.id=d.discovered_device_id
 WHERE m.id=sqlc.arg(module_id) AND d.org_id=sqlc.arg(organization_id)
 AND m.retired_at IS NULL AND t.present AND d.deleted_at IS NULL AND dd.deleted_at IS NULL
), boards AS (
 SELECT m.id AS module_id, m.tank_position, m.module_position, m.site_id, m.device_identifier, m.issues, p.position,
 CASE WHEN s.observed_at > now()-INTERVAL '2 minutes' THEN COALESCE(s.occupancy,'unknown') ELSE 'unknown' END AS occupancy,
 s.state, s.state_observed_at, s.health_observed_at, i.id AS installation_id, i.hashboard_id, i.installed_at, i.metadata, a.client_id, a.subclient_id,
 -- A board's first installation also covers readings from before installed_at.
 (i.id IS NULL OR NOT EXISTS (SELECT 1 FROM hashboard_installation prior WHERE prior.hashboard_id=i.hashboard_id AND (prior.installed_at,prior.id)<(i.installed_at,i.id))) AS first_install
 FROM module m CROSS JOIN generate_series(1,3) p(position)
 LEFT JOIN hashboard_slot s ON s.module_id=m.id AND s.position=p.position
 LEFT JOIN hashboard_installation i ON i.module_id=m.id AND i.position=p.position AND i.removed_at IS NULL
  AND i.site_id IS NOT DISTINCT FROM m.site_id AND s.occupancy='occupied' AND s.observed_at > now()-INTERVAL '2 minutes'
  AND (sqlc.arg(is_root)::boolean OR EXISTS (SELECT 1 FROM hosted_account_asset owned WHERE owned.organization_id=sqlc.arg(organization_id)
   AND owned.kind=7 AND owned.asset_id=i.hashboard_id AND (owned.client_id=sqlc.arg(account_internal_id)::bigint OR owned.subclient_id=sqlc.arg(account_internal_id)::bigint)))
 LEFT JOIN hosted_account_asset a ON a.organization_id=sqlc.arg(organization_id) AND a.kind=7 AND a.asset_id=i.hashboard_id
)
SELECT b.tank_position::int AS tank_position, b.module_position::int AS module_position, b.position::int AS position, b.occupancy::text AS occupancy,
 COALESCE(b.hashboard_id,0)::bigint AS hashboard_id, COALESCE(b.installation_id,0)::bigint AS installation_id, COALESCE(b.client_id,0)::bigint AS client_id, b.subclient_id,
 COALESCE(b.metadata->>'macAddress','')::text AS mac_address,
 COALESCE(b.metadata->>'serial','')::text AS serial,
 COALESCE(b.metadata->>'firmwareVersion','')::text AS firmware_version,
 COALESCE(b.metadata->'psuIdentity','null'::jsonb)::jsonb AS psu_identity,
 CASE WHEN b.hashboard_id IS NOT NULL AND b.state_observed_at > now()-INTERVAL '2 minutes' AND b.state_observed_at <= now()+INTERVAL '5 seconds'
  AND (b.state_observed_at >= b.installed_at OR b.first_install) AND g.state_allowed THEN COALESCE(b.state,'unknown') ELSE 'unknown' END::text AS state,
 COALESCE(CASE WHEN g.sample_allowed THEN mm.time END,'0001-01-01T00:00:00Z'::timestamptz)::timestamptz AS observed_at,
 COALESCE(CASE WHEN g.sample_allowed THEN mm.hashrate_hs END,0)::float8 AS hashrate_hs, (g.sample_allowed AND mm.hashrate_hs IS NOT NULL)::boolean AS has_hashrate,
 COALESCE(CASE WHEN g.sample_allowed THEN mm.temperature_c END,0)::float8 AS temperature_c, (g.sample_allowed AND mm.temperature_c IS NOT NULL)::boolean AS has_temperature,
 COALESCE(CASE WHEN g.sample_allowed THEN mm.power_w END,0)::float8 AS power_w, (g.sample_allowed AND mm.power_w IS NOT NULL)::boolean AS has_power,
 COALESCE(CASE WHEN g.sample_allowed AND (mm.state_observed_at >= b.installed_at OR b.first_install) THEN mm.health END,'null'::jsonb)::jsonb AS health,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('component',issue->>'component','cause',issue->>'cause','severity',issue->>'severity','observed_at',issue->>'observed_at'))
  FROM jsonb_array_elements(NULLIF(b.issues->'items','null'::jsonb)) issue
  WHERE b.hashboard_id IS NOT NULL AND issue->>'component'='hashboard' AND issue->>'component_id'=b.metadata->>'macAddress'
  AND (issue->>'observed_at')::timestamptz > now()-INTERVAL '2 minutes' AND (issue->>'observed_at')::timestamptz <= now()+INTERVAL '5 seconds'
  AND ((issue->>'observed_at')::timestamptz>=b.installed_at OR b.first_install)
  AND NOT EXISTS(SELECT 1 FROM hashboard_observation o WHERE o.hashboard_id=b.hashboard_id AND o.attribution_since>(issue->>'observed_at')::timestamptz)
  AND (sqlc.arg(is_root)::boolean OR hosted_account_source_authorized(sqlc.arg(organization_id),7,b.hashboard_id,b.client_id,b.subclient_id,b.site_id,b.device_identifier,(issue->>'observed_at')::timestamptz,(issue->>'observed_at')::timestamptz))
 ),'[]'::jsonb)::jsonb AS issues
FROM boards b
LEFT JOIN hashboard_latest_metrics mm ON mm.hashboard_id=b.hashboard_id AND mm.installation_id=b.installation_id
 AND mm.time > now()-INTERVAL '2 minutes' AND mm.time <= now()+INTERVAL '5 seconds'
 AND mm.time=b.health_observed_at
CROSS JOIN LATERAL (
 SELECT b.hashboard_id IS NOT NULL AND mm.hashboard_id IS NOT NULL AND (sqlc.arg(is_root)::boolean OR hosted_account_source_authorized(sqlc.arg(organization_id),7,b.hashboard_id,b.client_id,b.subclient_id,b.site_id,b.device_identifier,mm.time,mm.time)) AS sample_allowed,
 b.hashboard_id IS NOT NULL AND (sqlc.arg(is_root)::boolean OR hosted_account_source_authorized(sqlc.arg(organization_id),7,b.hashboard_id,b.client_id,b.subclient_id,b.site_id,b.device_identifier,b.state_observed_at,b.state_observed_at)) AS state_allowed
) g
ORDER BY b.position;

-- name: ListHostedAccountModuleIssues :many
-- Current PSU and module issues. The module branch of the source check needs
-- every current board of the module in this owner's allocation window.
SELECT COALESCE(issue->>'component','')::text AS component, COALESCE(issue->>'cause','')::text AS cause,
 COALESCE(issue->>'severity','')::text AS severity, (issue->>'observed_at')::timestamptz AS observed_at
FROM container_module m JOIN container_tank t ON t.id=m.tank_id JOIN device d ON d.id=t.device_id
CROSS JOIN LATERAL jsonb_array_elements(NULLIF(m.issues->'items','null'::jsonb)) issue
WHERE m.id=sqlc.arg(module_id) AND d.org_id=sqlc.arg(organization_id) AND m.retired_at IS NULL AND d.deleted_at IS NULL
 AND issue->>'component' IN ('psu','module')
 AND (issue->>'observed_at')::timestamptz > now()-INTERVAL '2 minutes' AND (issue->>'observed_at')::timestamptz <= now()+INTERVAL '5 seconds'
 AND (sqlc.arg(is_root)::boolean OR hosted_account_source_authorized(d.org_id,6,m.id,sqlc.arg(client_id)::bigint,sqlc.narg(subclient_id)::bigint,d.site_id,d.device_identifier,(issue->>'observed_at')::timestamptz,(issue->>'observed_at')::timestamptz))
ORDER BY issue->>'component', issue->>'cause';

-- name: IsHostedAccountModuleSampleAuthorized :one
-- PSU samples belong to the module, at their own time rather than the board frame time.
SELECT hosted_account_source_authorized(d.org_id,6,m.id,sqlc.arg(client_id)::bigint,
 sqlc.arg(subclient_id)::bigint,d.site_id,d.device_identifier,
 sqlc.arg(sample_at)::timestamptz,sqlc.arg(sample_at)::timestamptz)::boolean AS authorized
FROM container_module m JOIN container_tank t ON t.id=m.tank_id JOIN device d ON d.id=t.device_id
WHERE m.id=sqlc.arg(module_id) AND d.org_id=sqlc.arg(organization_id);
