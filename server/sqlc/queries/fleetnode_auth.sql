-- name: UpsertFleetNodeAuthChallenge :execrows
-- An active key implies a confirmed Node. The key row lock orders this write
-- with key revocation: a write that waits sees the revoked key and inserts
-- nothing, and revocation deletes a write that commits first.
INSERT INTO fleet_node_auth_challenge (challenge, fleet_node_id, expires_at)
SELECT sqlc.arg(challenge)::bytea, sqlc.arg(fleet_node_id)::bigint, sqlc.arg(expires_at)::timestamptz
WHERE EXISTS (
    SELECT 1 FROM api_key k
    WHERE k.fleet_node_id = sqlc.arg(fleet_node_id)::bigint AND k.revoked_at IS NULL
    FOR SHARE
)
ON CONFLICT (fleet_node_id) DO UPDATE
SET challenge = EXCLUDED.challenge,
    expires_at = EXCLUDED.expires_at,
    created_at = CURRENT_TIMESTAMP;

-- name: ConsumeFleetNodeAuthChallenge :one
DELETE FROM fleet_node_auth_challenge
WHERE challenge = $1 AND expires_at >= $2
RETURNING challenge, fleet_node_id, expires_at, created_at;

-- name: SweepExpiredFleetNodeAuthChallenges :execrows
DELETE FROM fleet_node_auth_challenge
WHERE expires_at < $1;

-- name: UpsertFleetNodeSession :execrows
-- Locks the key as UpsertFleetNodeAuthChallenge does.
INSERT INTO fleet_node_session (token_hash, fleet_node_id, expires_at)
SELECT sqlc.arg(token_hash)::text, sqlc.arg(fleet_node_id)::bigint, sqlc.arg(expires_at)::timestamptz
WHERE EXISTS (
    SELECT 1 FROM api_key k
    WHERE k.fleet_node_id = sqlc.arg(fleet_node_id)::bigint AND k.revoked_at IS NULL
    FOR SHARE
)
ON CONFLICT (fleet_node_id) DO UPDATE
SET token_hash = EXCLUDED.token_hash,
    expires_at = EXCLUDED.expires_at,
    created_at = CURRENT_TIMESTAMP;

-- name: GetFleetNodeSessionByTokenHash :one
SELECT s.token_hash, s.fleet_node_id, s.expires_at, s.created_at,
       a.org_id, a.name, a.identity_pubkey
FROM fleet_node_session s
JOIN fleet_node a ON s.fleet_node_id = a.id
WHERE s.token_hash = $1
  AND s.expires_at >= $2
  AND a.deleted_at IS NULL
  AND a.enrollment_status = 'CONFIRMED'
  AND EXISTS (
      SELECT 1 FROM api_key k
      WHERE k.fleet_node_id = a.id AND k.organization_id = a.org_id
        AND k.revoked_at IS NULL
  );

-- name: SweepExpiredFleetNodeSessions :execrows
DELETE FROM fleet_node_session
WHERE expires_at < $1;

-- name: DeleteFleetNodeCredentials :exec
WITH cleared_sessions AS (
    DELETE FROM fleet_node_session s WHERE s.fleet_node_id = sqlc.arg(fleet_node_id)
)
DELETE FROM fleet_node_auth_challenge c WHERE c.fleet_node_id = sqlc.arg(fleet_node_id);
