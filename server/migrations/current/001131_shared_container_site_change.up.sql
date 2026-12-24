-- Fleet finds a container's site from its polls. A container can change sites and
-- return before a poll finds it at the other site. Its board installations then
-- stay open, and do not show that it was away. Record each change, and the time
-- around it for which no poll shows the site. Changes from before this migration
-- have no record.
CREATE TABLE container_site_change (
    id BIGSERIAL PRIMARY KEY,
    device_id BIGINT NOT NULL REFERENCES device(id),
    changed_at TIMESTAMPTZ NOT NULL,
    -- The last accepted poll, or an earlier change that no poll followed.
    site_known_until TIMESTAMPTZ NOT NULL,
    -- The first accepted poll after the change. NULL until then.
    site_known_from TIMESTAMPTZ
);
CREATE INDEX idx_container_site_change_device ON container_site_change(device_id);

-- Many statements change a device's site, so a trigger records all of them in
-- their own transaction. Only a container that Fleet polled has an inventory row.
CREATE FUNCTION record_container_site_change() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO container_site_change(device_id, changed_at, site_known_until)
    SELECT device_id, CURRENT_TIMESTAMP, observed_at FROM container_inventory WHERE device_id = NEW.id;
    RETURN NEW;
END;
$$;

-- BEFORE, because the AFTER trigger container_module_site_readings advances
-- observed_at to the time of the change.
CREATE TRIGGER container_site_change BEFORE UPDATE OF site_id ON device
FOR EACH ROW WHEN (OLD.site_id IS DISTINCT FROM NEW.site_id)
EXECUTE FUNCTION record_container_site_change();
