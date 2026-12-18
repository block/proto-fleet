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
ALTER TABLE pool_configuration_operation DROP COLUMN api_key_id;
