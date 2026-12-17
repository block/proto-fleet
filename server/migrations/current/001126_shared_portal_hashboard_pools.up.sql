ALTER TABLE pool_configuration ADD COLUMN portal_managed BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE pool_configuration ADD CONSTRAINT ck_pool_configuration_portal_default CHECK (NOT (portal_managed AND is_default));
ALTER TABLE pool_configuration_operation ADD COLUMN api_key_id BIGINT REFERENCES api_key(id);

CREATE TABLE pool_portal_request (
 organization_id BIGINT NOT NULL REFERENCES organization(id),
 account_id BIGINT NOT NULL REFERENCES hosted_account(id),
 request_id UUID NOT NULL,
 request_mac BYTEA NOT NULL,
 operation_id VARCHAR(36) NOT NULL REFERENCES pool_configuration_operation(operation_id),
 PRIMARY KEY (organization_id, account_id, request_id)
);

-- Private, password-free readback evidence. The installation and assignment
-- generation prevent evidence from following replacement hardware or new intent.
CREATE TABLE pool_hashboard_readback (
 organization_id BIGINT NOT NULL REFERENCES organization(id),
 installation_id BIGINT PRIMARY KEY REFERENCES hashboard_installation(id),
 account_id BIGINT NOT NULL,
 assignment_version BIGINT NOT NULL,
 configuration_id TEXT NOT NULL,
 state TEXT NOT NULL,
 result_code TEXT NOT NULL,
 binding JSONB NOT NULL,
 expected JSONB NOT NULL DEFAULT '[]',
 reported JSONB NOT NULL DEFAULT '[]',
 checked_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
 observed_at TIMESTAMPTZ
);
CREATE TABLE pool_readback_schedule (
 device_id BIGINT PRIMARY KEY REFERENCES device(id),
 failures INTEGER NOT NULL DEFAULT 0,
 next_check_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX idx_pool_readback_schedule_next_check ON pool_readback_schedule(next_check_at,device_id);

-- Compare stable identity, ownership and naming inputs on every cached read.
-- Timestamps are excluded so ordinary inventory refreshes retain valid evidence.
CREATE FUNCTION pool_hashboard_readback_binding(installation BIGINT) RETURNS JSONB
LANGUAGE SQL STABLE AS $$
 SELECT jsonb_build_array(
  i.hashboard_id,i.module_id,i.position,i.device_id,i.site_id,i.metadata->>'macAddress',
  h.worker_name,h.worker_name_mode,a.inherited_worker_name,
  slot.unavailable_reason,slot.observed_at>now()-INTERVAL '2 minutes',i.site_id IS NOT DISTINCT FROM d.site_id,
  d.device_identifier,d.site_id,d.worker_name,d.mac_address,
  dd.id,dd.driver_name,dd.manufacturer,dd.model,f.epoch,f.state,
  device_write_identity_keys(d.id),
  g.observed->'enabled',g.observed->'pending',g.observed->'suspended',g.status,
  (SELECT jsonb_agg(jsonb_build_array(b.id,o.client_id,o.subclient_id,o.revision) ORDER BY b.id)
   FROM hashboard_installation b
   LEFT JOIN hosted_account_asset o ON o.organization_id=d.org_id AND o.kind=7 AND o.asset_id=b.hashboard_id
   WHERE b.device_id=d.id AND b.removed_at IS NULL))
 FROM hashboard_installation i
 JOIN hashboard h ON h.id=i.hashboard_id
 JOIN device d ON d.id=i.device_id AND d.deleted_at IS NULL
 JOIN discovered_device dd ON dd.id=d.discovered_device_id AND dd.deleted_at IS NULL
 JOIN device_write_fence f ON f.device_id=d.id
 JOIN container_module m ON m.id=i.module_id AND m.retired_at IS NULL
 JOIN container_tank t ON t.id=m.tank_id AND t.present AND t.device_id=d.id
 JOIN hashboard_slot slot ON slot.module_id=i.module_id AND slot.position=i.position
  AND slot.hashboard_id=i.hashboard_id AND slot.occupancy='occupied'
 LEFT JOIN pool_configuration_assignment a ON a.organization_id=h.org_id
  AND a.target_kind='hashboard_installation' AND a.target_id=i.id AND a.retired_at IS NULL
 LEFT JOIN container_mining_group_state g ON g.device_id=d.id
 WHERE i.id=installation AND i.removed_at IS NULL;
$$;
