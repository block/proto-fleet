-- name: CreateApiKey :exec
INSERT INTO api_key (key_id, name, prefix, key_hash, user_id, organization_id, subject_kind, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $9, $7, $8);

-- name: CreateFleetNodeApiKey :exec
INSERT INTO api_key (key_id, name, prefix, key_hash, fleet_node_id, organization_id, subject_kind, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, 'fleet_node', $7, $8);

-- name: GetApiKeyByHash :one
SELECT ak.*, COALESCE(u.username, '')::text AS created_by_username
FROM api_key ak
LEFT JOIN "user" u ON ak.user_id = u.id
WHERE ak.key_hash = $1
  AND ak.revoked_at IS NULL
  AND (ak.user_id IS NULL OR u.deleted_at IS NULL);

-- name: ListApiKeysByOrganization :many
SELECT ak.id, ak.key_id, ak.name, ak.prefix, ak.user_id, ak.organization_id,
       ak.created_at, ak.expires_at, ak.revoked_at, ak.last_used_at,
       u.username AS created_by_username
FROM api_key ak
JOIN "user" u ON ak.user_id = u.id
WHERE ak.organization_id = $1
  AND ak.subject_kind = 'user'
  AND ak.revoked_at IS NULL
  AND u.deleted_at IS NULL
ORDER BY ak.created_at DESC;

-- name: RevokeApiKey :one
WITH revoked AS (
    UPDATE api_key k
    SET revoked_at = sqlc.arg(revoked_at)
    WHERE k.key_id = sqlc.arg(key_id) AND k.organization_id = sqlc.arg(organization_id)
      AND k.revoked_at IS NULL AND k.subject_kind <> 'account'
    RETURNING k.id, k.fleet_node_id
)
SELECT id, fleet_node_id, false AS already_revoked FROM revoked
UNION ALL
SELECT k.id, k.fleet_node_id, true AS already_revoked
FROM api_key k
WHERE k.key_id = sqlc.arg(key_id) AND k.organization_id = sqlc.arg(organization_id)
  AND k.revoked_at IS NOT NULL AND k.subject_kind <> 'account';

-- name: RevokeApiKeysByFleetNodeID :many
UPDATE api_key
SET revoked_at = $1
WHERE fleet_node_id = $2 AND organization_id = $3 AND revoked_at IS NULL
RETURNING key_id;

-- name: UpdateApiKeyLastUsed :exec
UPDATE api_key
SET last_used_at = $1
WHERE id = $2;
