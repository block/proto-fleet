-- Preserve immutable evidence of when a pool target successfully wrote to
-- hardware so later supersession or retry transitions cannot erase prior bridge
-- state.
ALTER TABLE pool_configuration_operation_target
    ADD COLUMN applied_at timestamptz;

UPDATE pool_configuration_operation_target
SET applied_at = updated_at
WHERE applied_at IS NULL
  AND (
      state IN ('verified', 'applied_unverified')
      OR (state = 'different' AND NULLIF(reviewed_binding, '') IS NOT NULL AND (reviewed_binding::jsonb ->> 'sv2_bridge') = 'true')
  );

CREATE FUNCTION preserve_pool_target_applied_at() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.applied_at IS NOT NULL THEN
        NEW.applied_at := OLD.applied_at;
    ELSIF NEW.applied_at IS NULL AND (
        NEW.state IN ('verified', 'applied_unverified')
        OR (NEW.state = 'different' AND NULLIF(NEW.reviewed_binding, '') IS NOT NULL AND (NEW.reviewed_binding::jsonb ->> 'sv2_bridge') = 'true')
    ) THEN
        NEW.applied_at := clock_timestamp();
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER pool_target_preserve_applied_at
    BEFORE INSERT OR UPDATE ON pool_configuration_operation_target
    FOR EACH ROW EXECUTE FUNCTION preserve_pool_target_applied_at();

-- Stable local Stratum V1 listener ports for Stratum V2 translation routes.
-- Idle routes are tombstoned with released_at and quarantined before their port
-- can be allocated to another route, preventing stale miners from connecting to
-- another pool or organization.
CREATE TABLE sv2_translator_route (
    organization_id bigint NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
    upstream_url text NOT NULL,
    username text NOT NULL,
    listen_port integer NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    released_at timestamptz,
    CONSTRAINT pk_sv2_translator_route PRIMARY KEY (organization_id, upstream_url, username),
    CONSTRAINT uq_sv2_translator_route_listen_port UNIQUE (listen_port),
    CONSTRAINT ck_sv2_translator_route_listen_port CHECK (listen_port BETWEEN 34000 AND 38999)
);

-- Single source of truth for routes that must remain running and must not be
-- tombstoned or pruned:
--   1. Non-retired bridged device assignments on live devices.
--   2. Pending or applying bridged device operation targets.
--   3. Live devices whose current non-retired assignment has not yet replaced
--      hardware (pending, applying, uncertain, failed, or different) and whose
--      most recent hardware apply/clear was a bridged apply (including targets
--      later marked superseded after an applied_unverified write).
--   4. Live containers with adopted hashboard intents created during
--      mining-group activation whose inherited device pools were bridged, until
--      those board pools are physically replaced or cleared.
CREATE VIEW sv2_translator_active_route AS
SELECT r.organization_id, r.upstream_url, r.username, r.listen_port, r.created_at, r.released_at
FROM sv2_translator_route r
WHERE EXISTS (
    SELECT 1
    FROM pool_configuration_assignment a
    JOIN device d ON d.id = a.device_id AND d.org_id = a.organization_id AND d.deleted_at IS NULL
    JOIN pool_configuration_revision rev ON rev.organization_id = a.organization_id
     AND rev.configuration_id = a.configuration_id AND rev.revision_id = a.revision_id
    JOIN pool_configuration_operation_target t ON t.organization_id = a.organization_id
     AND t.operation_id = a.operation_id AND t.target_kind = a.target_kind
     AND t.target_id = a.target_id AND t.assignment_version = a.version
    WHERE a.organization_id = r.organization_id
      AND a.target_kind = 'device'
      AND a.retired_at IS NULL
      AND (t.reviewed_binding::jsonb ->> 'sv2_bridge') = 'true'
      AND rev.slots @> jsonb_build_array(jsonb_build_object('url', r.upstream_url, 'username', r.username))
)
OR EXISTS (
    SELECT 1
    FROM pool_configuration_operation_target t
    JOIN pool_configuration_operation op ON op.organization_id = t.organization_id
     AND op.operation_id = t.operation_id
    JOIN pool_configuration_revision rev ON rev.organization_id = op.organization_id
     AND rev.configuration_id = op.configuration_id AND rev.revision_id = op.revision_id
    WHERE t.organization_id = r.organization_id
      AND t.target_kind = 'device'
      AND t.state IN ('pending', 'applying')
      AND (t.reviewed_binding::jsonb ->> 'sv2_bridge') = 'true'
      AND rev.slots @> jsonb_build_array(jsonb_build_object('url', r.upstream_url, 'username', r.username))
)
OR EXISTS (
    SELECT 1
    FROM pool_configuration_assignment a
    JOIN device d ON d.id = a.device_id AND d.org_id = a.organization_id AND d.deleted_at IS NULL
    JOIN pool_configuration_operation_target cur ON cur.organization_id = a.organization_id
     AND cur.operation_id = a.operation_id AND cur.target_kind = a.target_kind
     AND cur.target_id = a.target_id AND cur.assignment_version = a.version
    JOIN LATERAL (
        SELECT prev.operation_id, prev.reviewed_binding, prev_op.kind AS op_kind
        FROM pool_configuration_operation_target prev
        JOIN pool_configuration_operation prev_op ON prev_op.organization_id = prev.organization_id
         AND prev_op.operation_id = prev.operation_id
        WHERE prev.organization_id = a.organization_id
          AND prev.target_kind = 'device'
          AND prev.target_id = a.target_id
          AND (
              (prev_op.kind = 'apply' AND prev.applied_at IS NOT NULL)
              OR (prev_op.kind = 'clear' AND prev.state = 'completed')
          )
        ORDER BY prev.assignment_version DESC, COALESCE(prev.applied_at, prev.updated_at) DESC
        LIMIT 1
    ) last_hw ON TRUE
    JOIN pool_configuration_operation prev_op ON prev_op.organization_id = a.organization_id
     AND prev_op.operation_id = last_hw.operation_id
    JOIN pool_configuration_revision prev_rev ON prev_rev.organization_id = prev_op.organization_id
     AND prev_rev.configuration_id = prev_op.configuration_id
     AND prev_rev.revision_id = prev_op.revision_id
    WHERE a.organization_id = r.organization_id
      AND a.target_kind = 'device'
      AND a.retired_at IS NULL
      AND cur.state IN ('pending', 'applying', 'uncertain', 'failed', 'different')
      AND last_hw.op_kind = 'apply'
      AND (last_hw.reviewed_binding::jsonb ->> 'sv2_bridge') = 'true'
      AND prev_rev.slots @> jsonb_build_array(jsonb_build_object('url', r.upstream_url, 'username', r.username))
)
OR EXISTS (
    SELECT 1
    FROM pool_configuration_board_intent p
    JOIN device d ON d.id = p.device_id AND d.org_id = p.organization_id AND d.deleted_at IS NULL
    JOIN LATERAL (
        SELECT prev.operation_id, prev.reviewed_binding, prev_op.kind AS op_kind
        FROM pool_configuration_operation_target prev
        JOIN pool_configuration_operation prev_op ON prev_op.organization_id = prev.organization_id
         AND prev_op.operation_id = prev.operation_id
        WHERE prev.organization_id = p.organization_id
          AND prev.target_kind = 'device'
          AND prev.target_id = p.device_id
          AND (
              (prev_op.kind = 'apply' AND prev.applied_at IS NOT NULL)
              OR (prev_op.kind = 'clear' AND prev.state = 'completed')
          )
        ORDER BY prev.assignment_version DESC, COALESCE(prev.applied_at, prev.updated_at) DESC
        LIMIT 1
    ) last_hw ON TRUE
    JOIN pool_configuration_operation prev_op ON prev_op.organization_id = p.organization_id
     AND prev_op.operation_id = last_hw.operation_id
    JOIN pool_configuration_revision prev_rev ON prev_rev.organization_id = prev_op.organization_id
     AND prev_rev.configuration_id = prev_op.configuration_id
     AND prev_rev.revision_id = prev_op.revision_id
    WHERE p.organization_id = r.organization_id
      AND p.adopted_at IS NOT NULL
      AND last_hw.op_kind = 'apply'
      AND (last_hw.reviewed_binding::jsonb ->> 'sv2_bridge') = 'true'
      AND prev_rev.slots @> jsonb_build_array(jsonb_build_object('url', r.upstream_url, 'username', r.username))
);
