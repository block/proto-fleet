CREATE FUNCTION clear_terminal_password_command_payload() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.payload := NULL;
    RETURN NEW;
END;
$$;

CREATE TRIGGER clear_terminal_password_command_payload
BEFORE INSERT OR UPDATE OF command_type, status, payload ON queue_message
FOR EACH ROW WHEN (
    NEW.command_type = 'UpdateMinerPassword'
    AND NEW.status IN ('SUCCESS', 'FAILED')
    AND NEW.payload IS NOT NULL
)
EXECUTE FUNCTION clear_terminal_password_command_payload();

-- A payload-only upgrade is not queue activity. Keep its original timestamp.
CREATE FUNCTION update_queue_message_timestamp() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.command_type = 'UpdateMinerPassword' AND NEW.status = OLD.status
       AND NEW.status IN ('PENDING', 'SUCCESS', 'FAILED')
       AND NEW.payload IS DISTINCT FROM OLD.payload THEN
        IF (to_jsonb(NEW) - 'payload') = (to_jsonb(OLD) - 'payload') THEN
            RETURN NEW;
        END IF;
    END IF;

    NEW.updated_at := CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER update_queue_message_updated_at
BEFORE UPDATE ON queue_message
FOR EACH ROW EXECUTE FUNCTION update_queue_message_timestamp();

UPDATE queue_message
SET payload = NULL
WHERE command_type = 'UpdateMinerPassword'
  AND status IN ('SUCCESS', 'FAILED')
  AND payload IS NOT NULL;
