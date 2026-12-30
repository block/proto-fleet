-- name: ListLiveRecoveryCandidates :many
SELECT w.*,d.device_identifier,COALESCE(NULLIF(d.custom_name,''),d.device_identifier)::text AS device_name FROM device_write_attempt w JOIN device d ON d.id=w.device_id AND d.org_id=w.organization_id
WHERE w.organization_id=sqlc.arg(organization_id) AND w.attempt_id>sqlc.arg(after_attempt_id)::uuid AND (w.status IN ('running','unknown') OR
 (w.status='complete' AND w.operation_kind='mutation' AND w.command_type='UpdateMiningPools' AND (EXISTS(
 SELECT 1 FROM pool_configuration_operation_target t JOIN pool_configuration_operation o ON o.operation_id=t.operation_id
 WHERE t.organization_id=w.organization_id AND t.physical_attempt_id=w.attempt_id
 AND t.target_kind='device' AND o.kind='clear' AND t.state IN ('applying','uncertain')) OR EXISTS(SELECT 1 FROM pool_lifecycle_transition l WHERE l.physical_attempt_id=w.attempt_id AND l.configuration_id IS NULL AND l.target_kind='device' AND l.state IN ('applying','uncertain')))))
ORDER BY w.attempt_id LIMIT sqlc.arg(page_size);

-- name: GetLiveRecoveryDevice :one
SELECT device_identifier,COALESCE(NULLIF(custom_name,''),device_identifier)::text AS device_name
FROM device WHERE id=$1 AND org_id=$2;

-- name: GetLiveRecoveryAttemptDevice :one
SELECT device_id FROM device_write_attempt WHERE attempt_id=$1 AND organization_id=$2;

-- name: LockLiveRecoveryEffects :many
-- The caller holds the organization pool lock, device fence and exact attempt.
-- Lock dependent records so preview comparison and apply see the same state.
WITH workflow AS MATERIALIZED (
 SELECT w.* FROM container_mining_group_state w
 WHERE w.organization_id=sqlc.arg(organization_id) AND w.device_id=sqlc.arg(device_id)
 AND w.attempt_id=sqlc.arg(attempt_id)::uuid AND w.write_epoch=sqlc.arg(attempt_epoch)
 ORDER BY w.device_id FOR UPDATE
), dispatch AS MATERIALIZED (
 SELECT d.* FROM mining_group_step_dispatch d JOIN workflow w ON w.step_key=d.step_key AND w.attempt_id=d.attempt_id
 ORDER BY d.step_key FOR UPDATE OF d
), targets AS MATERIALIZED (
 SELECT t.* FROM pool_configuration_operation_target t
 WHERE t.organization_id=sqlc.arg(organization_id) AND t.physical_attempt_id=sqlc.arg(attempt_id)::uuid
 ORDER BY t.operation_id,t.target_kind,t.target_id FOR UPDATE
), lifecycle AS MATERIALIZED (
 SELECT l.* FROM pool_lifecycle_transition l
 WHERE l.organization_id=sqlc.arg(organization_id) AND l.device_id=sqlc.arg(device_id)
 AND l.physical_attempt_id=sqlc.arg(attempt_id)::uuid AND l.configuration_id IS NULL
 ORDER BY l.transition_id FOR UPDATE
), active_attempts AS MATERIALIZED (
 SELECT a.* FROM device_write_attempt a
 WHERE a.organization_id=sqlc.arg(organization_id) AND a.device_id=sqlc.arg(device_id)
 AND a.attempt_id<>sqlc.arg(attempt_id)::uuid AND a.status IN ('running','unknown')
 ORDER BY a.attempt_id FOR UPDATE
), queued AS MATERIALIZED (
 -- One locking scan retains rows that move between these statuses while it waits.
 SELECT m.* FROM queue_message m WHERE m.device_id=sqlc.arg(device_id)
 AND m.status IN ('PENDING','PROCESSING')
 ORDER BY m.id FOR UPDATE
), processing AS MATERIALIZED (
 SELECT * FROM queued WHERE status='PROCESSING'
), pending AS MATERIALIZED (
 SELECT * FROM queued WHERE status='PENDING'
 AND command_type NOT IN ('Curtail','Uncurtail','ApplyCurtailmentConfig')
), firmware AS MATERIALIZED (
 SELECT ds.* FROM device_status ds
 WHERE ds.device_id=sqlc.arg(device_id)
 AND EXISTS(SELECT 1 FROM processing m JOIN device_write_attempt a ON a.queue_message_id=m.id
 WHERE a.attempt_id=sqlc.arg(attempt_id)::uuid AND m.command_type='FirmwareUpdate')
 FOR UPDATE
), intents AS MATERIALIZED (
 SELECT i.* FROM hashboard_pool_intent i JOIN workflow w
 ON w.organization_id=i.organization_id AND w.device_id=i.device_id AND w.operation_id=i.operation_id
 WHERE w.status IN ('pending','applying','blocked')
 ORDER BY i.hashboard_id FOR UPDATE OF i
)
SELECT 'workflow'::text AS kind,operation_id::text AS record_id,status::text AS prior_state,
 CASE WHEN status IN ('pending','applying','blocked') THEN 'failed' ELSE status END::text AS resulting_state,
 md5(to_jsonb(workflow)::text)::text AS revision FROM workflow
UNION ALL
SELECT 'pool target',t.operation_id||'/'||t.target_kind||'/'||t.target_id::text,t.state||CASE WHEN t.result_code<>'' THEN ' / '||t.result_code ELSE '' END,
 CASE WHEN (t.target_kind='hashboard_installation' AND (t.state='applying' OR (t.state='failed' AND t.result_code='write_uncertain'))
 AND EXISTS(SELECT 1 FROM workflow WHERE status IN ('pending','applying','blocked')))
 OR (t.state IN ('pending','applying','uncertain') AND EXISTS(
 SELECT 1 FROM pool_configuration_operation o JOIN pool_configuration_assignment a
 ON a.organization_id=t.organization_id AND a.target_kind=t.target_kind AND a.target_id=t.target_id
 WHERE o.organization_id=t.organization_id AND o.operation_id=t.operation_id AND o.kind IN ('clear','unassign') AND a.device_id=sqlc.arg(device_id)))
 OR ((t.state='applying' OR (t.state='failed' AND t.result_code='write_uncertain'))
 AND EXISTS(SELECT 1 FROM pool_configuration_operation o WHERE o.operation_id=t.operation_id AND o.kind='apply'))
 THEN 'failed / interrupted' ELSE t.state||CASE WHEN t.result_code<>'' THEN ' / '||t.result_code ELSE '' END END,
 md5(to_jsonb(t)::text) FROM targets t
UNION ALL
SELECT 'pool removal',transition_id::text,state||CASE WHEN result_code<>'' THEN ' / '||result_code ELSE '' END,
 CASE WHEN state IN ('ready','applying','uncertain') THEN 'failed / interrupted' ELSE state END,
 md5(to_jsonb(lifecycle)::text) FROM lifecycle
UNION ALL
SELECT 'step dispatch',step_key::text,CASE WHEN dispatch_started THEN 'dispatch started' ELSE 'not dispatched' END,
 'retained as evidence',md5(to_jsonb(dispatch)::text) FROM dispatch
UNION ALL
SELECT 'firmware status',device_id::text,status::text,CASE WHEN status='UPDATING' THEN 'ACTIVE' ELSE status::text END,
 md5(to_jsonb(firmware)::text) FROM firmware
UNION ALL
SELECT 'queued command',id::text,status::text,'FAILED',md5(to_jsonb(pending)::text) FROM pending
UNION ALL
SELECT 'other active attempt',attempt_id::text,status,
 status||' / fence advances; ordinary work cannot dispatch with the old epoch; sent commands may finish',
 md5(to_jsonb(active_attempts)::text) FROM active_attempts
UNION ALL
SELECT 'processing command',id::text,status::text,
 CASE WHEN id=(SELECT queue_message_id FROM device_write_attempt WHERE attempt_id=sqlc.arg(attempt_id)::uuid)
 THEN 'FAILED / interrupted'
 ELSE 'PROCESSING / fence advances; ordinary work may fail its next check; sent commands may finish' END,
 md5(to_jsonb(processing)::text) FROM processing
UNION ALL
SELECT 'legacy pool intent',hashboard_id::text,'pending','discarded',md5(to_jsonb(intents)::text) FROM intents
ORDER BY kind,record_id;

-- name: SetLiveRecoveryLockTimeout :exec
SELECT set_config('lock_timeout','1s',TRUE);

-- name: InterruptRecoveredProcessingCommand :exec
-- Only retire the selected attempt's queue entry. The worker's PROCESSING guard
-- prevents late completion from replacing this interrupted result.
WITH interrupted AS (
 UPDATE queue_message m SET status='FAILED',
 error_info='Interrupted by operator recovery; the device command may still finish',
 updated_at=statement_timestamp()
 FROM device_write_attempt a
 WHERE a.attempt_id=sqlc.arg(attempt_id)::uuid AND a.queue_message_id=m.id
 AND m.status='PROCESSING'
 RETURNING m.command_batch_log_uuid,m.device_id,m.command_type,m.error_info,m.updated_at
), firmware AS (
 UPDATE device_status ds SET status='ACTIVE',status_timestamp=statement_timestamp(),
 telemetry_status_at=NULL,status_details=NULL,reboot_required_after=NULL
 FROM interrupted i WHERE ds.device_id=i.device_id AND i.command_type='FirmwareUpdate' AND ds.status='UPDATING'
)
INSERT INTO command_on_device_log (
 command_batch_log_id,device_id,status,updated_at,error_info,org_id,site_id,
 custom_name,manufacturer,model,ip_address,mac_address
)
SELECT b.id,r.device_id,'FAILED'::device_command_status_enum,r.updated_at,r.error_info,d.org_id,d.site_id,
 d.custom_name,dd.manufacturer,dd.model,dd.ip_address,d.mac_address
FROM interrupted r
JOIN command_batch_log b ON b.uuid=r.command_batch_log_uuid
JOIN device d ON d.id=r.device_id
JOIN discovered_device dd ON dd.id=d.discovered_device_id
ON CONFLICT (command_batch_log_id,device_id) DO UPDATE SET
 status=EXCLUDED.status,updated_at=EXCLUDED.updated_at,error_info=EXCLUDED.error_info;

-- name: InterruptRecoveredPoolApply :exec
-- Retire only unfinished apply targets linked to the selected resolved attempt.
UPDATE pool_configuration_operation_target t
SET state='failed',result_code='interrupted',updated_at=clock_timestamp()
WHERE t.physical_attempt_id=sqlc.arg(attempt_id)::uuid
 AND (t.state='applying' OR (t.state='failed' AND t.result_code='write_uncertain'))
 AND EXISTS(SELECT 1 FROM pool_configuration_operation o WHERE o.operation_id=t.operation_id AND o.kind='apply');
