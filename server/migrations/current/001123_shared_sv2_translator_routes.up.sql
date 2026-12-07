-- Safely inspect reviewed_binding for the SV2 bridge marker. The column is
-- opaque TEXT (default ''), so imported/internal targets and non-JSON bindings
-- must evaluate to false instead of failing with a jsonb cast error.
CREATE FUNCTION pool_reviewed_binding_uses_sv2_bridge(binding text) RETURNS boolean AS $$
BEGIN
    IF binding IS NULL OR NOT pg_input_is_valid(binding, 'jsonb') THEN
        RETURN false;
    END IF;
    RETURN COALESCE((binding::jsonb ->> 'sv2_bridge') = 'true', false);
END;
$$ LANGUAGE plpgsql IMMUTABLE;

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
          pool_reviewed_binding_uses_sv2_bridge(reviewed_binding)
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
            pool_reviewed_binding_uses_sv2_bridge(NEW.reviewed_binding)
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
    CONSTRAINT ck_sv2_translator_route_listen_port CHECK (listen_port BETWEEN 24000 AND 28999)
);

-- Single source of truth for routes that must remain running and must not be
-- tombstoned or pruned:
--   1. Pending or applying bridged device operation targets.
--   2. Live devices with any unreplaced applied bridged write (no strictly
--      newer confirmed apply or completed clear), regardless of whether the
--      assignment is active, replacing, superseded, or ownership-retired.
CREATE VIEW sv2_translator_active_route AS
SELECT r.organization_id, r.upstream_url, r.username, r.listen_port, r.created_at, r.released_at
FROM sv2_translator_route r
WHERE EXISTS (
    SELECT 1
    FROM pool_configuration_operation_target t
    JOIN device d ON d.id = t.target_id AND d.org_id = t.organization_id AND d.deleted_at IS NULL
    JOIN pool_configuration_operation op ON op.organization_id = t.organization_id
     AND op.operation_id = t.operation_id
    JOIN pool_configuration_revision rev ON rev.organization_id = op.organization_id
     AND rev.configuration_id = op.configuration_id AND rev.revision_id = op.revision_id
    WHERE t.organization_id = r.organization_id
      AND t.target_kind = 'device'
      AND t.state IN ('pending', 'applying')
      AND pool_reviewed_binding_uses_sv2_bridge(t.reviewed_binding)
      AND rev.slots @> jsonb_build_array(jsonb_build_object('url', r.upstream_url, 'username', r.username))
)
OR EXISTS (
    SELECT 1
    FROM pool_configuration_operation_target prev
    JOIN device d ON d.id = prev.target_id AND d.org_id = prev.organization_id AND d.deleted_at IS NULL
    JOIN pool_configuration_operation prev_op ON prev_op.organization_id = prev.organization_id
     AND prev_op.operation_id = prev.operation_id
    JOIN pool_configuration_revision prev_rev ON prev_rev.organization_id = prev_op.organization_id
     AND prev_rev.configuration_id = prev_op.configuration_id
     AND prev_rev.revision_id = prev_op.revision_id
    WHERE prev.organization_id = r.organization_id
      AND prev.target_kind = 'device'
      AND prev_op.kind = 'apply'
      AND prev.applied_at IS NOT NULL
      AND pool_reviewed_binding_uses_sv2_bridge(prev.reviewed_binding)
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
                (
                    (
                        (newer_op.kind = 'apply' AND newer.confirmed_at IS NOT NULL)
                        OR (newer_op.kind = 'clear' AND newer.state = 'completed')
                    )
                    AND (newer.assignment_version, COALESCE(newer.confirmed_at, newer.updated_at))
                      > (prev.assignment_version, COALESCE(prev.applied_at, prev.updated_at))
                )
                OR (
                    newer_op.kind = 'apply'
                    AND newer.assignment_version > prev.assignment_version
                    AND EXISTS (
                        SELECT 1
                        FROM pool_configuration_observation obs
                        WHERE obs.organization_id = newer.organization_id
                          AND obs.target_kind = newer.target_kind
                          AND obs.target_id = newer.target_id
                          AND obs.assignment_version = newer.assignment_version
                          AND (obs.state = 'verified' OR obs.last_verified_at IS NOT NULL)
                          AND COALESCE(obs.last_verified_at, obs.observed_at)
                            > COALESCE(prev.applied_at, prev.updated_at)
                    )
                )
            )
      )
);
