-- Only an unchanged client copy can accept more equipment from the same
-- host revision. The revision identifies the source, including its password.
ALTER TABLE pool_configuration
    ADD COLUMN allocation_source_revision_id VARCHAR(36)
        REFERENCES pool_configuration_revision(revision_id),
    ADD CONSTRAINT ck_pool_configuration_client_copy
        CHECK (allocation_source_revision_id IS NULL OR account_id IS NOT NULL);

CREATE UNIQUE INDEX idx_pool_configuration_allocation_copy
    ON pool_configuration(organization_id, account_id, allocation_source_revision_id)
    WHERE allocation_source_revision_id IS NOT NULL AND NOT archived;
