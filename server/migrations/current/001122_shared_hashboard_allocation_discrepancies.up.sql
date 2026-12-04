-- Read-only reconciliation of hashboard allocations against current evidence.
-- One row per allocated board whose expected presence or placement cannot be
-- established from current inventory. Allocations are never changed here; this
-- view only classifies discrepancies so operators can review and confirm.
--
-- Classification uses current allocation, the board's current observation and
-- installation, and its last confirmed placement. A board that is currently
-- observed and located anywhere -- even in a different slot, module, or
-- controller -- has moved, not disappeared, and is not a discrepancy.
--
-- A replacement is only suggested when the board is absent under fresh, complete
-- controller inventory and a single eligible, unallocated board now occupies its
-- last confirmed slot in the same confirmed module. Suggestions and the review
-- picker stay within that one container. The same classification backs both the
-- per-client counts and the detail rows.
CREATE VIEW hosted_hashboard_allocation_discrepancy AS
WITH allocated AS (
 SELECT a.organization_id, a.asset_id AS board_id, a.client_id, a.subclient_id,
  a.revision AS allocation_revision, a.device_id AS allocated_device_id
 FROM hosted_account_asset a
 WHERE a.kind=7 AND a.client_id IS NOT NULL
), last_place AS (
 -- Last confirmed placement, even if the board has since been removed. This is
 -- evidence for a suggestion; it does not reserve the slot for the client.
 SELECT DISTINCT ON (i.hashboard_id) i.hashboard_id, i.module_id, i.position,
  i.device_id, i.site_id, i.id AS installation_id, i.installed_at, i.last_seen_at
 FROM hashboard_installation i
 JOIN allocated al ON al.board_id=i.hashboard_id
 ORDER BY i.hashboard_id, i.installed_at DESC, i.id DESC
), evidence AS (
 SELECT al.organization_id, al.board_id, al.client_id, al.subclient_id, al.allocation_revision,
  lp.module_id AS last_module_id, lp.position AS last_position, lp.device_id AS last_device_id,
  lp.site_id AS last_site_id, lp.installation_id AS last_installation_id, lp.last_seen_at,
  COALESCE(lp.device_id, al.allocated_device_id) AS controller_id,
  EXISTS (SELECT 1 FROM hashboard_observation o WHERE o.hashboard_id=al.board_id AND o.released_at IS NULL) AS observed,
  EXISTS (SELECT 1 FROM hashboard_installation ci WHERE ci.hashboard_id=al.board_id AND ci.removed_at IS NULL) AS located
 FROM allocated al
 LEFT JOIN last_place lp ON lp.hashboard_id=al.board_id
), freshness AS (
 -- An old observation is not proof of current absence. Only fresh, complete
 -- inventory on the board's last known controller can confirm it is gone.
 SELECT e.*, inv.observed_at AS controller_observed_at,
  COALESCE(inv.hashboard_inventory_complete AND inv.observed_at > now() - INTERVAL '15 minutes', false) AS controller_fresh_complete
 FROM evidence e
 LEFT JOIN container_inventory inv ON inv.device_id=e.controller_id
), occupant AS (
 -- The current clean occupant of the board's last confirmed slot, within the
 -- same still-confirmed module. Only evaluated once absence is established.
 SELECT f.organization_id, f.board_id, f.client_id, f.subclient_id, f.last_module_id, f.last_position,
  slot.hashboard_id AS candidate_board_id, t.device_id AS candidate_device_id, d.site_id AS candidate_site_id
 FROM freshness f
 JOIN container_module m ON m.id=f.last_module_id AND m.retired_at IS NULL AND m.identity_confirmed
 -- The module must still sit on the board's last confirmed controller. A module
 -- that moved controllers has no same-container replacement to suggest, and its
 -- new container (a different device/site) is outside the authority clamp that
 -- ListHostedAccountAllocationDiscrepancies applies against the last container.
 JOIN container_tank t ON t.id=m.tank_id AND t.present AND t.device_id=f.last_device_id
 JOIN device d ON d.id=t.device_id AND d.deleted_at IS NULL
 JOIN hashboard_slot slot ON slot.module_id=f.last_module_id AND slot.position=f.last_position
  AND slot.occupancy='occupied' AND slot.unavailable_reason='' AND slot.hashboard_id IS NOT NULL
  AND slot.hashboard_id<>f.board_id
 JOIN hashboard_installation ci ON ci.hashboard_id=slot.hashboard_id AND ci.module_id=f.last_module_id
  AND ci.position=f.last_position AND ci.removed_at IS NULL
 WHERE NOT f.observed AND NOT f.located AND f.controller_fresh_complete
), qualified AS (
 SELECT o.*,
  EXISTS (SELECT 1 FROM hashboard_observation ob WHERE ob.hashboard_id=o.candidate_board_id AND ob.released_at IS NULL)
  AND NOT EXISTS (SELECT 1 FROM hosted_account_asset a2 WHERE a2.organization_id=o.organization_id
   AND a2.kind=7 AND a2.asset_id=o.candidate_board_id AND a2.client_id IS NOT NULL)
  AND NOT EXISTS (
   SELECT 1 FROM hosted_account policy
   WHERE policy.organization_id=o.organization_id
    AND policy.id IN (
     (SELECT id FROM hosted_account WHERE organization_id=o.organization_id AND depth=0), o.client_id, o.subclient_id)
    AND (policy.suspended
     OR (policy.sites_restricted AND NOT EXISTS (SELECT 1 FROM hosted_account_site al
      WHERE al.account_id=policy.id AND NOT al.parent_controlled AND al.site_id=o.candidate_site_id))
     OR (policy.site_ceiling_restricted AND NOT EXISTS (SELECT 1 FROM hosted_account_site al
      WHERE al.account_id=policy.id AND al.parent_controlled AND al.site_id=o.candidate_site_id)))
  ) AS candidate_eligible,
  -- A candidate that several absent allocated boards could claim is ambiguous.
  count(*) OVER (PARTITION BY o.last_module_id, o.last_position) AS competitors
 FROM occupant o
)
SELECT f.organization_id, f.board_id, f.client_id, f.subclient_id, f.allocation_revision,
 COALESCE(f.last_module_id,0)::bigint AS last_module_id, COALESCE(f.last_position,0)::int AS last_position,
 COALESCE(f.last_device_id,0)::bigint AS last_device_id, COALESCE(f.last_site_id,0)::bigint AS last_site_id,
 COALESCE(f.last_installation_id,0)::bigint AS last_installation_id, f.last_seen_at,
 f.controller_id, f.controller_observed_at,
 COALESCE(q.candidate_board_id,0)::bigint AS candidate_board_id,
 COALESCE(q.candidate_device_id,0)::bigint AS candidate_device_id,
 CASE
  WHEN f.observed AND NOT f.located THEN 'location_unknown'
  WHEN NOT f.controller_fresh_complete THEN 'inventory_unavailable'
  WHEN q.candidate_board_id IS NOT NULL AND q.candidate_eligible AND q.competitors=1 THEN 'replacement_suggested'
  WHEN q.candidate_board_id IS NOT NULL THEN 'needs_review'
  ELSE 'missing'
 END::text AS condition
FROM freshness f
LEFT JOIN qualified q ON q.board_id=f.board_id
WHERE NOT f.located;
