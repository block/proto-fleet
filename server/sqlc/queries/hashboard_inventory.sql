-- name: GetModuleHashboards :one
WITH modules AS (
 SELECT m.id, m.issues, d.site_id FROM container_module m JOIN container_tank t ON t.id=m.tank_id
 JOIN container_scope d ON d.id=t.device_id JOIN discovered_device dd ON dd.id=d.discovered_device_id
 WHERE m.id=ANY(sqlc.arg('module_ids')::bigint[]) AND d.org_id=sqlc.arg('org_id')
 AND m.retired_at IS NULL AND t.present AND d.deleted_at IS NULL AND dd.deleted_at IS NULL
 AND NOT EXISTS (
  SELECT 1 FROM jsonb_to_recordset(sqlc.arg('authority')::jsonb) AS a(org_wide boolean, sites bigint[])
  WHERE NOT (CASE WHEN a.org_wide THEN d.site_id IS NULL OR NOT (d.site_id=ANY(a.sites)) ELSE COALESCE(d.site_id=ANY(a.sites),FALSE) END)
 )
), slots AS (
 SELECT m.id AS module_id, p.position,
 CASE WHEN s.observed_at > now()-INTERVAL '2 minutes' THEN COALESCE(s.occupancy,'unknown') ELSE 'unknown' END AS occupancy,
 s.observed_at, CASE WHEN s.observed_at > now()-INTERVAL '2 minutes' THEN COALESCE(s.unavailable_reason,'') ELSE '' END AS unavailable_reason,
 CASE WHEN i.id IS NOT NULL AND s.occupancy='occupied' AND s.observed_at > now()-INTERVAL '2 minutes' THEN
 jsonb_build_object('hashboard_id',i.hashboard_id,'installation_id',i.id,'module_id',m.id,'position',p.position,
 'mac_address', COALESCE(i.metadata->>'macAddress',''), 'serial', COALESCE(i.metadata->>'serial',''),
 'worker_name',COALESCE(h.worker_name,''),
 'worker_name_mode',h.worker_name_mode,
 'metadata',i.metadata,
 'state',CASE WHEN s.state_observed_at > now()-INTERVAL '2 minutes' AND s.state_observed_at <= now()+INTERVAL '5 seconds'
 AND (s.state_observed_at >= i.installed_at OR NOT EXISTS (SELECT 1 FROM hashboard_installation prior WHERE prior.hashboard_id=i.hashboard_id AND (prior.installed_at,prior.id)<(i.installed_at,i.id))) THEN s.state ELSE 'unknown' END,
 'issues',COALESCE((SELECT jsonb_agg(issue) FROM jsonb_array_elements(NULLIF(m.issues->'items','null'::jsonb)) issue WHERE issue->>'component'='hashboard' AND issue->>'component_id'=i.metadata->>'macAddress'
 AND (issue->>'observed_at')::timestamptz > now()-INTERVAL '2 minutes' AND (issue->>'observed_at')::timestamptz <= now()+INTERVAL '5 seconds'
 AND ((issue->>'observed_at')::timestamptz>=i.installed_at OR NOT EXISTS(SELECT 1 FROM hashboard_installation prior WHERE prior.hashboard_id=i.hashboard_id AND (prior.installed_at,prior.id)<(i.installed_at,i.id)))
 AND NOT EXISTS(SELECT 1 FROM hashboard_observation o WHERE o.hashboard_id=i.hashboard_id AND o.attribution_since>(issue->>'observed_at')::timestamptz)),'[]'::jsonb),
 'state_observed_at',s.state_observed_at,'mining_state',s.mining_state,'isolated',s.isolated,
 'observed_at',mm.time,'collected_at',mm.collected_at,'hashrate_hs',mm.hashrate_hs,'temperature_c',mm.temperature_c,'power_w',mm.power_w,'efficiency_jh',mm.efficiency_jh,
 'hashrail_ok',mm.hashrail_ok,'refclks_ok',mm.refclks_ok,'health',CASE WHEN mm.state_observed_at >= i.installed_at OR NOT EXISTS (SELECT 1 FROM hashboard_installation prior WHERE prior.hashboard_id=i.hashboard_id AND (prior.installed_at,prior.id)<(i.installed_at,i.id)) THEN mm.health ELSE NULL END) END AS board
 FROM modules m CROSS JOIN generate_series(1,3) p(position)
 LEFT JOIN hashboard_slot s ON s.module_id=m.id AND s.position=p.position
 LEFT JOIN hashboard_installation i ON i.module_id=m.id AND i.position=p.position AND i.removed_at IS NULL AND i.site_id IS NOT DISTINCT FROM m.site_id
 LEFT JOIN hashboard h ON h.id=i.hashboard_id
 LEFT JOIN hashboard_latest_metrics mm ON mm.hashboard_id=i.hashboard_id AND mm.installation_id=i.id
 AND mm.time=s.health_observed_at AND mm.time > now()-INTERVAL '2 minutes' AND mm.time <= now()+INTERVAL '5 seconds'
), result AS (
 SELECT module_id, jsonb_agg(jsonb_build_object('position',position,'occupancy',occupancy,'observed_at',observed_at,'unavailable_reason',unavailable_reason,'board',board) ORDER BY position) AS slots
 FROM slots GROUP BY module_id
)
SELECT COALESCE(jsonb_agg(to_jsonb(result) ORDER BY module_id),'[]'::jsonb)::jsonb AS modules FROM result;

-- Source-time history retains collection bounds separately. Keep installation
-- and topology groups separate even when they share a bucket.

-- name: ListHashboardHistory :many
WITH settings AS (
 SELECT seconds,
  CASE WHEN seconds=0 THEN sqlc.arg('start_time')::timestamptz
   ELSE to_timestamp(floor(extract(epoch FROM sqlc.arg('start_time')::timestamptz)/seconds)*seconds)
  END AS start_time,
  sqlc.arg('end_time')::timestamptz AS end_time
 FROM (SELECT sqlc.arg('resolution_seconds')::int AS seconds) resolution
), readings AS (
 SELECT mm.hashboard_id,mm.installation_id,mm.time,mm.collected_at,
 mm.state,mm.state_observed_at,mm.mining_state,mm.isolated,mm.hashrate_hs,mm.temperature_c,mm.power_w,mm.efficiency_jh,mm.hashrail_ok,mm.refclks_ok,mm.health,
 0::int AS resolution_seconds,mm.topology_version_id,1::bigint AS sample_count,mm.collected_at AS last_collected_at
 FROM hashboard_metrics mm CROSS JOIN settings
 WHERE settings.seconds=0 AND mm.hashboard_id=sqlc.arg('hashboard_id')
 AND mm.time>=settings.start_time AND mm.time<settings.end_time
 UNION ALL
 SELECT mm.hashboard_id,mm.installation_id,mm.bucket,mm.first_collected_at,
 'unknown'::text,NULL::timestamptz,''::text,NULL::boolean,
 (mm.hashrate_sum/NULLIF(mm.hashrate_count,0))::float8,(mm.temperature_sum/NULLIF(mm.temperature_count,0))::float8,
 (mm.power_sum/NULLIF(mm.power_count,0))::float8,(mm.efficiency_sum/NULLIF(mm.efficiency_count,0))::float8,
 NULL::boolean,NULL::boolean,NULL::jsonb,mm.resolution_seconds,mm.topology_version_id,mm.observations,mm.last_collected_at
 FROM hashboard_metric_summaries mm CROSS JOIN settings
 WHERE settings.seconds>0 AND mm.resolution_seconds=settings.seconds AND mm.hashboard_id=sqlc.arg('hashboard_id')
 AND mm.bucket>=settings.start_time AND mm.bucket<settings.end_time
)
SELECT mm.hashboard_id, mm.installation_id, mm.time::timestamptz AS time, mm.collected_at::timestamptz AS collected_at,
 (CASE WHEN evidence.current_state THEN mm.state ELSE 'unknown' END)::text AS state,
 mm.state_observed_at, COALESCE(evidence.current_state,FALSE)::boolean AS state_in_installation,
 mm.mining_state, mm.isolated, mm.hashrate_hs, mm.temperature_c, mm.power_w, mm.efficiency_jh,
 mm.hashrail_ok, mm.refclks_ok, mm.health,
 i.module_id, i.position,mm.resolution_seconds,mm.topology_version_id,mm.sample_count,mm.last_collected_at
FROM readings mm JOIN hashboard h ON h.id=mm.hashboard_id
JOIN hashboard_installation i ON i.id=mm.installation_id
CROSS JOIN LATERAL (SELECT mm.resolution_seconds=0 AND (mm.state_observed_at >= i.installed_at OR NOT EXISTS (SELECT 1 FROM hashboard_installation prior WHERE prior.hashboard_id=i.hashboard_id AND (prior.installed_at,prior.id)<(i.installed_at,i.id))) AS current_state) evidence
WHERE h.org_id=sqlc.arg('org_id')
 AND NOT EXISTS (
  SELECT 1 FROM jsonb_to_recordset(sqlc.arg('authority')::jsonb) AS a(org_wide boolean, sites bigint[])
  WHERE NOT (CASE WHEN a.org_wide THEN i.site_id IS NULL OR NOT (i.site_id=ANY(a.sites)) ELSE COALESCE(i.site_id=ANY(a.sites),FALSE) END)
 )
 AND (NOT sqlc.arg('has_cursor')::boolean OR (mm.time,mm.collected_at) > (sqlc.arg('after_time')::timestamptz,sqlc.arg('after_collected_at')::timestamptz))
ORDER BY mm.time, mm.collected_at LIMIT sqlc.arg('page_limit')::int;

-- Access is based on any readable installation, including closed placements.
-- It is independent of the requested sample range and current hardware location.

-- name: CanReadHashboardHistory :one
SELECT EXISTS (
 SELECT 1 FROM hashboard h JOIN hashboard_installation i ON i.hashboard_id=h.id
 WHERE h.id=sqlc.arg('hashboard_id') AND h.org_id=sqlc.arg('org_id')
 AND NOT EXISTS (
  SELECT 1 FROM jsonb_to_recordset(sqlc.arg('authority')::jsonb) AS a(org_wide boolean, sites bigint[])
  WHERE NOT (CASE WHEN a.org_wide THEN i.site_id IS NULL OR NOT (i.site_id=ANY(a.sites)) ELSE COALESCE(i.site_id=ANY(a.sites),FALSE) END)
 )
)::boolean AS allowed;

-- Every installation of one board in one container, including ended ones, with
-- the site recorded for each.

-- name: ListContainerHashboardInstallations :many
SELECT i.id, i.site_id, i.installed_at, i.removed_at,
 COALESCE((SELECT array_agg(hi.value ORDER BY hi.value) FROM hashboard_identity hi
  WHERE hi.org_id=h.org_id AND hi.hashboard_id=h.id AND hi.kind='mac'),'{}')::text[] AS mac_addresses
FROM hashboard_installation i JOIN hashboard h ON h.id=i.hashboard_id
WHERE h.org_id=sqlc.arg('org_id') AND i.hashboard_id=sqlc.arg('hashboard_id') AND i.device_id=sqlc.arg('device_id')
ORDER BY i.installed_at, i.id;

-- When polls saw one container at each site, from the installations of all its
-- boards, also of those in modules that later moved or retired. A poll at another
-- site ends an installation, so the container was at site_id from seen_from until
-- seen_until. at_current_site extends that to now. A retired module can keep an
-- open installation from an earlier site, so it does not extend the time.
-- No index covers device_id. The scan is acceptable for an operator's request,
-- but not in a poll.

-- name: ListContainerSitePeriods :many
SELECT seen.site_id, seen.installed_at AS seen_from, max(seen.last_seen_at)::timestamptz AS seen_until,
 bool_or(seen.removed_at IS NULL AND m.retired_at IS NULL AND seen.site_id IS NOT DISTINCT FROM d.site_id)::boolean AS at_current_site
FROM hashboard_installation seen JOIN container_module m ON m.id=seen.module_id JOIN device d ON d.id=seen.device_id
WHERE seen.device_id=sqlc.arg('device_id')
GROUP BY seen.site_id, seen.installed_at
ORDER BY seen.installed_at;

-- When Fleet did not know the site of one container, because it changed. The
-- periods above do not show a change that the container undid before a poll.

-- name: ListContainerSiteChanges :many
SELECT site_known_until, site_known_from FROM container_site_change
WHERE device_id=sqlc.arg('device_id');
