DO $$ BEGIN
 LOCK TABLE container_mining_group_state IN ACCESS EXCLUSIVE MODE;
 IF EXISTS (SELECT 1 FROM container_mining_group_state WHERE operation_kind='mining' AND status IN ('pending','applying','blocked')) THEN
  RAISE EXCEPTION 'Resolve mining control requests before rollback';
 END IF;
END $$;
UPDATE container_mining_group_state SET operation_kind='' WHERE operation_kind='mining';
ALTER TABLE container_mining_group_state DROP CONSTRAINT chk_container_mining_group_state_operation_kind;
ALTER TABLE container_mining_group_state ADD CONSTRAINT chk_container_mining_group_state_operation_kind
 CHECK (operation_kind IN ('','activate','deactivate','pools','return_default'));
