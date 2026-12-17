-- Never discard key identity from accepted work or its audit history.
DO $$
BEGIN
 LOCK TABLE pool_configuration_operation IN ACCESS EXCLUSIVE MODE;
 IF EXISTS(SELECT 1 FROM pool_configuration_operation WHERE api_key_id IS NOT NULL) THEN
  RAISE EXCEPTION 'cannot downgrade with portal pool history; restore a coordinated backup';
 END IF;
END $$;
DROP FUNCTION pool_hashboard_readback_binding(BIGINT);
DROP TABLE pool_readback_schedule;
DROP TABLE pool_hashboard_readback;
DROP TABLE pool_portal_request;
ALTER TABLE pool_configuration_operation DROP COLUMN api_key_id;
ALTER TABLE pool_configuration DROP CONSTRAINT ck_pool_configuration_portal_default;
ALTER TABLE pool_configuration DROP COLUMN portal_managed;
