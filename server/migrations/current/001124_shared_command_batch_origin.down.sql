ALTER TABLE command_batch_log
    DROP CONSTRAINT command_batch_log_origin_check,
    DROP COLUMN origin_identifier,
    DROP COLUMN origin_kind;
