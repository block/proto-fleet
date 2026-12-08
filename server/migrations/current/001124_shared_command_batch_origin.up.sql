-- Keep the snapshot when a credential or schedule is deleted. Older batches
-- have no recorded origin; neither column has a default or a backfill.
ALTER TABLE command_batch_log
    ADD COLUMN origin_kind TEXT,
    ADD COLUMN origin_identifier TEXT,
    ADD CONSTRAINT command_batch_log_origin_check CHECK (
        (origin_kind IS NULL AND origin_identifier IS NULL)
        OR (origin_kind IS NOT NULL AND origin_kind IN ('session', 'api_key', 'internal'))
    );
