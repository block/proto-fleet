ALTER TABLE fleet_node_auth_challenge
    ADD COLUMN api_key_id bigint
    CONSTRAINT fk_fleet_node_auth_challenge_api_key REFERENCES api_key(id) ON DELETE CASCADE;

ALTER TABLE fleet_node_session
    ADD COLUMN api_key_id bigint
    CONSTRAINT fk_fleet_node_session_api_key REFERENCES api_key(id) ON DELETE CASCADE;
