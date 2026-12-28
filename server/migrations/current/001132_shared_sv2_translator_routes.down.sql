-- Refuse schema rollback while any Stratum V2 translation route remains active
-- or within its seven-day port quarantine window. Dropping the table early
-- would strand miners on local URLs and allow a later upgrade to reassign the
-- same ports to different pools or organizations.
LOCK TABLE pool_configuration_operation_target, pool_lifecycle_transition, sv2_translator_route IN ACCESS EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM sv2_translator_active_route)
       OR EXISTS (
           SELECT 1
           FROM sv2_translator_route
           WHERE released_at IS NULL
              OR released_at >= clock_timestamp() - INTERVAL '7 days'
       ) THEN
        RAISE EXCEPTION 'active or quarantined Stratum V2 translation routes prevent rollback; move miners to direct pools or clear them, verify readback, and wait for the 7-day port quarantine to expire';
    END IF;
END;
$$;

DROP VIEW sv2_translator_active_route;
DROP TABLE sv2_translator_route;
DROP TRIGGER pool_observation_record_verified_target ON pool_configuration_observation;
DROP FUNCTION record_verified_pool_observation();
DROP TRIGGER pool_target_preserve_applied_at ON pool_configuration_operation_target;
DROP FUNCTION preserve_pool_target_applied_at();
DROP FUNCTION pool_reviewed_binding_uses_sv2_bridge(text);
ALTER TABLE pool_configuration_operation_target
    DROP COLUMN confirmed_at,
    DROP COLUMN applied_at;
