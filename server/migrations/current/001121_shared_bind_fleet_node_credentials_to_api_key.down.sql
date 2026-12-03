-- Keep the previous server from accepting a credential that this version denied.
DELETE FROM fleet_node_auth_challenge;
DELETE FROM fleet_node_session s
WHERE NOT EXISTS (
    SELECT 1
    FROM api_key k
    WHERE k.fleet_node_id = s.fleet_node_id AND k.revoked_at IS NULL
      AND k.id = COALESCE(s.api_key_id, (
          SELECT min(legacy.id)
          FROM api_key legacy
          WHERE legacy.fleet_node_id = s.fleet_node_id
          HAVING count(*) = 1
      ))
);

ALTER TABLE fleet_node_session DROP COLUMN api_key_id;
ALTER TABLE fleet_node_auth_challenge DROP COLUMN api_key_id;
