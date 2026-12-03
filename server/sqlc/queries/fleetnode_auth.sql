-- name: UpsertFleetNodeAuthChallenge :execrows
-- Take the Node lock before the key lock, as full Node revocation does.
WITH confirmed_node AS MATERIALIZED (
    SELECT id, org_id
    FROM fleet_node
    WHERE id = sqlc.arg(fleet_node_id)::bigint
      AND deleted_at IS NULL
      AND enrollment_status = 'CONFIRMED'
    FOR KEY SHARE
)
INSERT INTO fleet_node_auth_challenge (challenge, fleet_node_id, api_key_id, expires_at)
SELECT sqlc.arg(challenge), n.id, k.id, sqlc.arg(expires_at)
FROM confirmed_node n
JOIN api_key k ON k.fleet_node_id = n.id AND k.organization_id = n.org_id
WHERE k.id = sqlc.arg(api_key_id)::bigint AND k.revoked_at IS NULL
FOR SHARE OF k
ON CONFLICT (fleet_node_id) DO UPDATE
SET challenge = EXCLUDED.challenge,
    api_key_id = EXCLUDED.api_key_id,
    expires_at = EXCLUDED.expires_at,
    created_at = CURRENT_TIMESTAMP;

-- name: ConsumeFleetNodeAuthChallenge :one
DELETE FROM fleet_node_auth_challenge
WHERE challenge = $1 AND expires_at >= $2
RETURNING fleet_node_id, api_key_id;

-- name: SweepExpiredFleetNodeAuthChallenges :execrows
DELETE FROM fleet_node_auth_challenge
WHERE expires_at < $1;

-- name: UpsertFleetNodeSession :execrows
-- Take the Node lock before the key lock, as full Node revocation does.
WITH confirmed_node AS MATERIALIZED (
    SELECT id, org_id
    FROM fleet_node
    WHERE id = sqlc.arg(fleet_node_id)::bigint
      AND deleted_at IS NULL
      AND enrollment_status = 'CONFIRMED'
    FOR KEY SHARE
)
INSERT INTO fleet_node_session (token_hash, fleet_node_id, api_key_id, expires_at)
SELECT sqlc.arg(token_hash), n.id, k.id, sqlc.arg(expires_at)
FROM confirmed_node n
JOIN api_key k ON k.fleet_node_id = n.id AND k.organization_id = n.org_id
WHERE k.id = sqlc.arg(api_key_id)::bigint AND k.revoked_at IS NULL
FOR SHARE OF k
ON CONFLICT (fleet_node_id) DO UPDATE
SET token_hash = EXCLUDED.token_hash,
    api_key_id = EXCLUDED.api_key_id,
    expires_at = EXCLUDED.expires_at,
    created_at = CURRENT_TIMESTAMP;

-- name: GetFleetNodeSessionByTokenHash :one
SELECT s.token_hash, s.fleet_node_id, s.expires_at, s.created_at,
       a.org_id, a.name, a.identity_pubkey, k.id AS api_key_id
FROM fleet_node_session s
JOIN fleet_node a ON s.fleet_node_id = a.id
-- A session from an older server has no key ID. Accept it only if the
-- node has exactly one possible issuing key.
JOIN api_key k ON k.id = COALESCE(s.api_key_id, (
    SELECT min(legacy.id)
    FROM api_key legacy
    WHERE legacy.fleet_node_id = s.fleet_node_id AND legacy.organization_id = a.org_id
    HAVING count(*) = 1
)) AND k.fleet_node_id = a.id AND k.organization_id = a.org_id
  AND k.revoked_at IS NULL
WHERE s.token_hash = $1
  AND s.expires_at >= $2
  AND a.deleted_at IS NULL
  AND a.enrollment_status = 'CONFIRMED';

-- name: SweepExpiredFleetNodeSessions :execrows
DELETE FROM fleet_node_session
WHERE expires_at < $1;


-- name: DeleteFleetNodeCredentialsByAPIKey :exec
WITH cleared_sessions AS (
    DELETE FROM fleet_node_session s
    WHERE s.fleet_node_id = sqlc.arg(fleet_node_id)
      AND (s.api_key_id = sqlc.arg(api_key_id)::bigint OR s.api_key_id IS NULL)
)
DELETE FROM fleet_node_auth_challenge c
WHERE c.fleet_node_id = sqlc.arg(fleet_node_id)
  AND (c.api_key_id = sqlc.arg(api_key_id)::bigint OR c.api_key_id IS NULL);
