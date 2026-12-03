-- Preserve immutable evidence of when a pool target successfully wrote to
-- hardware so later supersession or retry transitions cannot erase prior bridge
-- state. applied_at latches on any successful write that may have placed the
-- device on a bridge (including a bridged write whose readback ended
-- 'different'); confirmed_at latches only on 'verified' or 'applied_unverified'
-- writes that establish a full pool replacement boundary.
ALTER TABLE pool_configuration_operation_target
    ADD COLUMN applied_at timestamptz,
    ADD COLUMN confirmed_at timestamptz;

UPDATE pool_configuration_operation_target
SET applied_at = updated_at,
    confirmed_at = CASE
        WHEN state IN ('verified', 'applied_unverified') THEN updated_at
        ELSE confirmed_at
    END
WHERE applied_at IS NULL
  AND (
      state IN ('verified', 'applied_unverified')
      OR (
          NULLIF(reviewed_binding, '') IS NOT NULL
          AND (reviewed_binding::jsonb ->> 'sv2_bridge') = 'true'
          AND (
              state = 'different'
              OR (state = 'failed' AND result_code IN ('write_uncertain', 'interrupted'))
              OR (state = 'superseded' AND physical_attempt_id IS NOT NULL)
          )
      )
  );

CREATE FUNCTION preserve_pool_target_applied_at() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.applied_at IS NOT NULL THEN
        NEW.applied_at := OLD.applied_at;
    ELSIF NEW.applied_at IS NULL AND (
        NEW.state IN ('verified', 'applied_unverified')
        OR (
            NULLIF(NEW.reviewed_binding, '') IS NOT NULL
            AND (NEW.reviewed_binding::jsonb ->> 'sv2_bridge') = 'true'
            AND (
                NEW.state = 'different'
                OR (NEW.state = 'failed' AND NEW.result_code IN ('write_uncertain', 'interrupted'))
                OR (TG_OP = 'UPDATE' AND OLD.state = 'applying' AND NEW.state = 'superseded' AND NEW.physical_attempt_id IS NOT NULL)
            )
        )
    ) THEN
        NEW.applied_at := clock_timestamp();
    END IF;
    IF TG_OP = 'UPDATE' AND OLD.confirmed_at IS NOT NULL THEN
        NEW.confirmed_at := OLD.confirmed_at;
    ELSIF NEW.confirmed_at IS NULL AND NEW.state IN ('verified', 'applied_unverified') THEN
        NEW.confirmed_at := COALESCE(NEW.applied_at, clock_timestamp());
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
--   3. Live devices with a non-retired assignment whose current target has not
--      confirmed replacement (pending, applying, uncertain, failed, or
--      different) and that still have an unreplaced prior bridged apply
--      (no strictly newer confirmed apply or completed clear).
--   4. Live containers with active adopted hashboard assignments whose
--      inherited device pools still have an unreplaced bridged apply, until
--      those board assignments are confirmed replaced or retired.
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
    JOIN pool_configuration_operation_target prev ON prev.organization_id = a.organization_id
     AND prev.target_kind = 'device'
     AND prev.target_id = a.target_id
    JOIN pool_configuration_operation prev_op ON prev_op.organization_id = prev.organization_id
     AND prev_op.operation_id = prev.operation_id
    JOIN pool_configuration_revision prev_rev ON prev_rev.organization_id = prev_op.organization_id
     AND prev_rev.configuration_id = prev_op.configuration_id
     AND prev_rev.revision_id = prev_op.revision_id
    WHERE a.organization_id = r.organization_id
      AND a.target_kind = 'device'
      AND a.retired_at IS NULL
      AND cur.state IN ('pending', 'applying', 'uncertain', 'failed', 'different')
      AND prev_op.kind = 'apply'
      AND prev.applied_at IS NOT NULL
      AND (prev.reviewed_binding::jsonb ->> 'sv2_bridge') = 'true'
      AND prev_rev.slots @> jsonb_build_array(jsonb_build_object('url', r.upstream_url, 'username', r.username))
      AND NOT EXISTS (
          SELECT 1
          FROM pool_configuration_operation_target newer
          JOIN pool_configuration_operation newer_op ON newer_op.organization_id = newer.organization_id
           AND newer_op.operation_id = newer.operation_id
          WHERE newer.organization_id = prev.organization_id
            AND newer.target_kind = 'device'
            AND newer.target_id = prev.target_id
            AND (
                (newer_op.kind = 'apply' AND newer.confirmed_at IS NOT NULL)
                OR (newer_op.kind = 'clear' AND newer.state = 'completed')
            )
            AND (newer.assignment_version, COALESCE(newer.confirmed_at, newer.updated_at))
              > (prev.assignment_version, COALESCE(prev.applied_at, prev.updated_at))
      )
)
OR EXISTS (
    SELECT 1
    FROM pool_configuration_assignment a
    JOIN device d ON d.id = a.device_id AND d.org_id = a.organization_id AND d.deleted_at IS NULL
    JOIN pool_configuration_operation_target prev ON prev.organization_id = a.organization_id
     AND prev.target_kind = 'device'
     AND prev.target_id = a.device_id
    JOIN pool_configuration_operation prev_op ON prev_op.organization_id = prev.organization_id
     AND prev_op.operation_id = prev.operation_id
    JOIN pool_configuration_revision prev_rev ON prev_rev.organization_id = prev_op.organization_id
     AND prev_rev.configuration_id = prev_op.configuration_id
     AND prev_rev.revision_id = prev_op.revision_id
    WHERE a.organization_id = r.organization_id
      AND a.target_kind = 'hashboard_installation'
      AND a.retired_at IS NULL
      AND a.adopted_at IS NOT NULL
      AND (
          a.operation_id IS NULL
          OR EXISTS (
              SELECT 1
              FROM pool_configuration_operation_target cur
              WHERE cur.organization_id = a.organization_id
                AND cur.operation_id = a.operation_id
                AND cur.target_kind = a.target_kind
                AND cur.target_id = a.target_id
                AND cur.assignment_version = a.version
                AND cur.confirmed_at IS NULL
          )
      )
      AND prev_op.kind = 'apply'
      AND prev.applied_at IS NOT NULL
      AND (prev.reviewed_binding::jsonb ->> 'sv2_bridge') = 'true'
      AND prev_rev.slots @> jsonb_build_array(jsonb_build_object('url', r.upstream_url, 'username', r.username))
      AND NOT EXISTS (
          SELECT 1
          FROM pool_configuration_operation_target newer
          JOIN pool_configuration_operation newer_op ON newer_op.organization_id = newer.organization_id
           AND newer_op.operation_id = newer.operation_id
          WHERE newer.organization_id = prev.organization_id
            AND newer.target_kind = 'device'
            AND newer.target_id = prev.target_id
            AND (
                (newer_op.kind = 'apply' AND newer.confirmed_at IS NOT NULL)
                OR (newer_op.kind = 'clear' AND newer.state = 'completed')
            )
            AND (newer.assignment_version, COALESCE(newer.confirmed_at, newer.updated_at))
              > (prev.assignment_version, COALESCE(prev.applied_at, prev.updated_at))
      )
);
