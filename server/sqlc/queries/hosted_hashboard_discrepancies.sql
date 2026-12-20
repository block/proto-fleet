-- name: ListActiveHashboardDiscrepancyBoards :many
-- The subset of the given allocated boards still classified as an open allocation
-- discrepancy. Confirming a reviewed discrepancy re-checks membership under the
-- inventory locks: a board absent here has been resolved by newer inventory (it
-- reappeared in its slot), so its suggested replacement must no longer transfer.
SELECT d.board_id
FROM hosted_hashboard_allocation_discrepancy d
WHERE d.organization_id=sqlc.arg(organization_id)::bigint
 AND d.board_id=ANY(sqlc.arg(board_ids)::bigint[]);

-- name: ListHostedAccountAllocationDiscrepancies :many
-- Host-only review rows, classified identically to the per-client counts. Labels
-- and candidate container information are operator-facing and resolved here.
SELECT d.board_id, d.client_id, d.subclient_id, d.allocation_revision, d.condition,
 d.last_module_id, d.last_position, d.last_device_id, d.last_installation_id,
 d.controller_observed_at, d.candidate_board_id, d.candidate_device_id,
 COALESCE(sc.account_id, c.account_id, '')::text AS owner_account_id,
 COALESCE(sc.name, c.name, '')::text AS owner_account_name,
 ('Hashboard '||COALESCE((SELECT value FROM hashboard_identity i WHERE i.hashboard_id=d.board_id ORDER BY (i.kind='serial') DESC,i.value LIMIT 1),d.board_id::text))::text AS old_board_label,
 CASE WHEN ld.id IS NOT NULL THEN COALESCE(NULLIF(ld.custom_name,''),'Container '||ld.device_identifier) ELSE '' END::text AS last_container_name,
 CASE WHEN d.candidate_board_id<>0
  THEN ('Hashboard '||COALESCE((SELECT value FROM hashboard_identity i WHERE i.hashboard_id=d.candidate_board_id ORDER BY (i.kind='serial') DESC,i.value LIMIT 1),d.candidate_board_id::text))
  ELSE '' END::text AS candidate_board_label,
 COALESCE(cd.id,0)::bigint AS candidate_container_id,
 CASE WHEN cd.id IS NOT NULL THEN COALESCE(NULLIF(cd.custom_name,''),'Container '||cd.device_identifier) ELSE '' END::text AS candidate_container_name,
 COALESCE(cr.revision,0)::bigint AS candidate_revision
FROM hosted_hashboard_allocation_discrepancy d
LEFT JOIN hosted_account c ON c.id=d.client_id
LEFT JOIN hosted_account sc ON sc.id=d.subclient_id
LEFT JOIN device ld ON ld.id=NULLIF(d.last_device_id,0) AND ld.org_id=d.organization_id
LEFT JOIN device cd ON cd.id=NULLIF(d.candidate_device_id,0) AND cd.org_id=d.organization_id
LEFT JOIN hosted_account_asset cr ON cr.organization_id=d.organization_id AND cr.kind=7 AND cr.asset_id=NULLIF(d.candidate_board_id,0)
WHERE d.organization_id=sqlc.arg(organization_id)
 AND (NOT sqlc.arg(filter_client)::boolean
  OR d.client_id=sqlc.arg(client_internal_id)::bigint
  OR d.subclient_id=sqlc.arg(client_internal_id)::bigint)
 -- Drop boards whose last container the host operator cannot physically read,
 -- matching the authority clamp ListAssets applies. Authorize against the last
 -- container's CURRENT site (ld.site_id), not the historical installation site, so
 -- a container that moved sites after the board vanished cannot leak its current
 -- name or location. The view keeps any suggested replacement on this same
 -- controller, so the candidate shares this site and is covered by the same test.
 AND NOT EXISTS (
  SELECT 1 FROM jsonb_to_recordset(sqlc.arg(host_authority)::jsonb) AS a(org_wide boolean,sites bigint[])
  WHERE NOT (CASE WHEN a.org_wide THEN COALESCE(ld.site_id,d.last_site_id)=0 OR NOT(COALESCE(ld.site_id,d.last_site_id)=ANY(a.sites)) ELSE COALESCE(ld.site_id,d.last_site_id)=ANY(a.sites) END)
 )
ORDER BY d.client_id, d.board_id;
