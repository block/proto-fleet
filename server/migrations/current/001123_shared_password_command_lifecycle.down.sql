-- Rollback does not restore removed payloads.
LOCK TABLE queue_message IN SHARE ROW EXCLUSIVE MODE;
DO $$ BEGIN
    IF EXISTS (
        SELECT 1 FROM queue_message
        WHERE command_type = 'UpdateMinerPassword'
          AND status IN ('PENDING', 'PROCESSING')
          AND payload ? 'local_password_ciphertext'
    ) THEN
        RAISE EXCEPTION 'Finish pending direct password commands before rolling back.';
    END IF;
END $$;

DROP TRIGGER clear_terminal_password_command_payload ON queue_message;
DROP FUNCTION clear_terminal_password_command_payload();

CREATE OR REPLACE TRIGGER update_queue_message_updated_at
BEFORE UPDATE ON queue_message
FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

DROP FUNCTION update_queue_message_timestamp();
