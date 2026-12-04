DROP VIEW sv2_translator_active_route;
DROP TABLE sv2_translator_route;
DROP TRIGGER pool_target_preserve_applied_at ON pool_configuration_operation_target;
DROP FUNCTION preserve_pool_target_applied_at();
DROP FUNCTION pool_reviewed_binding_uses_sv2_bridge(text);
ALTER TABLE pool_configuration_operation_target
    DROP COLUMN confirmed_at,
    DROP COLUMN applied_at;
