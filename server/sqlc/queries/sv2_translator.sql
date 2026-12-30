-- name: IsDeviceFleetNodePaired :one
SELECT EXISTS (
    SELECT 1 FROM fleet_node_device fnd
    WHERE fnd.org_id = sqlc.arg(org_id)
      AND fnd.device_id = sqlc.arg(device_id)
)::boolean;

-- name: IsDeviceLastAppliedPoolSV2Bridged :one
-- Reports whether the device still has an unreplaced Fleet-managed SV2
-- translation bridge applied (no strictly newer verified apply, completed
-- manual clear, or completed physical whole-device lifecycle clear).
SELECT EXISTS (
    SELECT 1
    FROM pool_configuration_operation_target prev
    JOIN pool_configuration_operation prev_op ON prev_op.organization_id = prev.organization_id
     AND prev_op.operation_id = prev.operation_id
    WHERE prev.organization_id = sqlc.arg(organization_id)
      AND prev.target_kind = 'device'
      AND prev.target_id = sqlc.arg(device_id)
      AND prev_op.kind = 'apply'
      AND prev.applied_at IS NOT NULL
      AND pool_reviewed_binding_uses_sv2_bridge(prev.reviewed_binding)
      AND NOT EXISTS (
          SELECT 1
          FROM pool_configuration_operation_target newer
          JOIN pool_configuration_operation newer_op ON newer_op.organization_id = newer.organization_id
           AND newer_op.operation_id = newer.operation_id
          WHERE newer.organization_id = prev.organization_id
            AND newer.target_kind = 'device'
            AND newer.target_id = prev.target_id
            AND (
                (
                    newer_op.kind = 'apply'
                    AND newer.confirmed_at IS NOT NULL
                    AND newer.assignment_version > prev.assignment_version
                    AND newer.confirmed_at >= prev.applied_at
                )
                OR (
                    newer_op.kind = 'clear'
                    AND newer.state = 'completed'
                    AND (newer.assignment_version, newer.updated_at)
                      > (prev.assignment_version, prev.applied_at)
                )
            )
      )
      AND NOT EXISTS (
          SELECT 1
          FROM pool_lifecycle_transition l
          WHERE l.organization_id = prev.organization_id
            AND l.device_id = prev.target_id
            AND l.target_kind = 'device'
            AND l.configuration_id IS NULL
            AND l.state = 'completed'
            AND l.physical_attempt_id IS NOT NULL
            AND l.updated_at > prev.applied_at
      )
)::boolean;

-- name: AnyDeviceUsesSV2TranslatorBridge :one
-- Reports whether any of the target devices has a pending/applying bridged
-- pool write or an unreplaced applied bridged write (no strictly newer
-- verified apply, completed manual clear, or completed physical whole-device
-- lifecycle clear). Used during device deletion/unpairing to prevent shutting
-- down a bridge that a miner still depends on.
SELECT (
    EXISTS (
        SELECT 1
        FROM pool_configuration_operation_target t
        WHERE t.organization_id = sqlc.arg(organization_id)
          AND t.target_kind = 'device'
          AND t.target_id = ANY(sqlc.arg(device_ids)::bigint[])
          AND t.state IN ('pending', 'applying')
          AND pool_reviewed_binding_uses_sv2_bridge(t.reviewed_binding)
    )
    OR EXISTS (
        SELECT 1
        FROM pool_configuration_operation_target prev
        JOIN pool_configuration_operation prev_op ON prev_op.organization_id = prev.organization_id
         AND prev_op.operation_id = prev.operation_id
        WHERE prev.organization_id = sqlc.arg(organization_id)
          AND prev.target_kind = 'device'
          AND prev.target_id = ANY(sqlc.arg(device_ids)::bigint[])
          AND prev_op.kind = 'apply'
          AND prev.applied_at IS NOT NULL
          AND pool_reviewed_binding_uses_sv2_bridge(prev.reviewed_binding)
          AND NOT EXISTS (
              SELECT 1
              FROM pool_configuration_operation_target newer
              JOIN pool_configuration_operation newer_op ON newer_op.organization_id = newer.organization_id
               AND newer_op.operation_id = newer.operation_id
              WHERE newer.organization_id = prev.organization_id
                AND newer.target_kind = 'device'
                AND newer.target_id = prev.target_id
                AND (
                    (
                        newer_op.kind = 'apply'
                        AND newer.confirmed_at IS NOT NULL
                        AND newer.assignment_version > prev.assignment_version
                        AND newer.confirmed_at >= prev.applied_at
                    )
                    OR (
                        newer_op.kind = 'clear'
                        AND newer.state = 'completed'
                        AND (newer.assignment_version, newer.updated_at)
                          > (prev.assignment_version, prev.applied_at)
                    )
                )
          )
          AND NOT EXISTS (
              SELECT 1
              FROM pool_lifecycle_transition l
              WHERE l.organization_id = prev.organization_id
                AND l.device_id = prev.target_id
                AND l.target_kind = 'device'
                AND l.configuration_id IS NULL
                AND l.state = 'completed'
                AND l.physical_attempt_id IS NOT NULL
                AND l.updated_at > prev.applied_at
          )
    )
)::boolean;

-- name: LockSV2TranslatorRouteAllocation :exec
SELECT pg_advisory_xact_lock(782019441);

-- name: GetOrCreateSV2TranslatorRoute :one
-- Caller must hold LockSV2TranslatorRouteAllocation in the same transaction so
-- this statement starts with a fresh snapshot after any concurrent insert commits.
-- Reclaims an existing (possibly tombstoned) route for the same key by clearing
-- released_at, or allocates forward past the highest port currently in the table
-- while skipping ports excluded by host-socket probing.
WITH revived AS (
    UPDATE sv2_translator_route r
    SET released_at = NULL
    WHERE r.organization_id = sqlc.arg(organization_id)
      AND r.upstream_url = sqlc.arg(upstream_url)
      AND r.username = sqlc.arg(username)
      AND r.listen_port BETWEEN sqlc.arg(min_port)::integer AND sqlc.arg(max_port)::integer
    RETURNING r.organization_id, r.upstream_url, r.username, r.listen_port, r.created_at, r.released_at
),
allocated AS (
    INSERT INTO sv2_translator_route (organization_id, upstream_url, username, listen_port)
    SELECT
        sqlc.arg(organization_id),
        sqlc.arg(upstream_url),
        sqlc.arg(username),
        candidate.port
    FROM generate_series(sqlc.arg(min_port)::integer, sqlc.arg(max_port)::integer) AS candidate(port)
    WHERE NOT EXISTS (SELECT 1 FROM revived)
      AND NOT (candidate.port = ANY(sqlc.arg(excluded_ports)::integer[]))
      AND NOT EXISTS (
          SELECT 1 FROM sv2_translator_route r
          WHERE r.listen_port = candidate.port
      )
    ORDER BY CASE
        WHEN candidate.port > COALESCE((
            SELECT MAX(listen_port) FROM sv2_translator_route
            WHERE listen_port BETWEEN sqlc.arg(min_port)::integer AND sqlc.arg(max_port)::integer
        ), sqlc.arg(min_port)::integer - 1) THEN 0
        ELSE 1
    END,
    candidate.port
    LIMIT 1
    RETURNING organization_id, upstream_url, username, listen_port, created_at, released_at
)
SELECT organization_id, upstream_url, username, listen_port, created_at, released_at, false::boolean AS newly_allocated FROM revived
UNION ALL
SELECT organization_id, upstream_url, username, listen_port, created_at, released_at, true::boolean AS newly_allocated FROM allocated;

-- name: DeleteSV2TranslatorRoutePort :exec
-- Caller must hold LockSV2TranslatorRouteAllocation in the same transaction.
-- Releases a newly allocated route mapping whose candidate TCP port was already
-- occupied on the local host before any miner received the endpoint.
DELETE FROM sv2_translator_route
WHERE organization_id = sqlc.arg(organization_id)
  AND upstream_url = sqlc.arg(upstream_url)
  AND username = sqlc.arg(username)
  AND listen_port = sqlc.arg(listen_port);

-- name: GetSV2TranslatorRoute :one
SELECT organization_id, upstream_url, username, listen_port, created_at, released_at
FROM sv2_translator_route
WHERE organization_id = sqlc.arg(organization_id)
  AND upstream_url = sqlc.arg(upstream_url)
  AND username = sqlc.arg(username);

-- name: ListActiveSV2TranslatorRoutes :many
SELECT organization_id, upstream_url, username, listen_port, created_at, released_at
FROM sv2_translator_active_route
ORDER BY listen_port;

-- name: ClearReleasedOnActiveSV2TranslatorRoutes :exec
-- Caller must hold LockSV2TranslatorRouteAllocation in the same transaction.
UPDATE sv2_translator_route r
SET released_at = NULL
WHERE r.released_at IS NOT NULL
  AND EXISTS (
      SELECT 1 FROM sv2_translator_active_route a
      WHERE a.organization_id = r.organization_id
        AND a.upstream_url = r.upstream_url
        AND a.username = r.username
  );

-- name: MarkIdleSV2TranslatorRoutes :exec
-- Caller must hold LockSV2TranslatorRouteAllocation in the same transaction.
UPDATE sv2_translator_route r
SET released_at = clock_timestamp()
WHERE r.released_at IS NULL
  AND r.created_at < sqlc.arg(idle_before)
  AND NOT EXISTS (
      SELECT 1 FROM sv2_translator_active_route a
      WHERE a.organization_id = r.organization_id
        AND a.upstream_url = r.upstream_url
        AND a.username = r.username
  );

-- name: DeleteQuarantinedSV2TranslatorRoutes :exec
-- Caller must hold LockSV2TranslatorRouteAllocation in the same transaction.
DELETE FROM sv2_translator_route r
WHERE r.released_at IS NOT NULL
  AND r.released_at < sqlc.arg(quarantine_before)
  AND NOT EXISTS (
      SELECT 1 FROM sv2_translator_active_route a
      WHERE a.organization_id = r.organization_id
        AND a.upstream_url = r.upstream_url
        AND a.username = r.username
  );
