-- Hosted reporting has no accountable owner. Each action is admitted by the
-- actor's own reporting grant, and queue alerts go to the organization's
-- configured destinations, so the owner only labelled rows.
--
-- Dropping each column also drops its foreign key to "user".
ALTER TABLE hosted_report DROP COLUMN owner_id;
ALTER TABLE hosted_report_request DROP COLUMN owner_id;
ALTER TABLE hosted_report_queue DROP COLUMN owner_id;

-- Saved schedules no longer name an owner.
UPDATE hosted_reporting_inputs SET configuration=configuration #- '{schedule,ownerUserId}'
WHERE configuration->'schedule' ? 'ownerUserId';

-- A notification was blocked only when its owner lost reporting authority.
-- Queue the blocked ones again, so they are sent like any other live item.
-- Their earlier blocked events remain as history.
WITH requeued AS (
 UPDATE hosted_report_queue SET notification_status='pending',attempts=0,retry_at=clock_timestamp(),
  claim_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
 WHERE notification_status='blocked'
 RETURNING id,generation
)
INSERT INTO hosted_report_queue_event(queue_internal_id,generation,kind,reason,created_at)
SELECT id,generation,'retry','notification queued again: reporting owners were removed',clock_timestamp() FROM requeued;

ALTER TABLE hosted_report_queue DROP CONSTRAINT ck_hosted_report_queue_notification;
ALTER TABLE hosted_report_queue ADD CONSTRAINT ck_hosted_report_queue_notification CHECK(notification_status IN ('pending','sent','failed','acknowledged','quiet','unrouted','exhausted'));
