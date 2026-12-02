-- Hosted reporting has no accountable owner. Each action is admitted by the
-- actor's own reporting grant, and queue alerts go to the organization's
-- configured destinations, so the owner only labelled rows.
--
-- Dropping each column also drops its foreign key to "user".
ALTER TABLE hosted_report DROP COLUMN owner_id;
ALTER TABLE hosted_report_request DROP COLUMN owner_id;
ALTER TABLE hosted_report_queue DROP COLUMN owner_id;

-- Queue work changes only when its projection or site scope changes. The
-- database computes the fingerprint from the canonical jsonb text, so this
-- migration and the queue upsert produce the same value.
CREATE FUNCTION hosted_report_queue_fingerprint(projection jsonb, site_ids bigint[]) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
AS $$ SELECT encode(sha256(convert_to(projection::text || site_ids::text, 'UTF8')), 'hex') $$;

-- Remove the owner from stored queue work and fingerprint it again. Work that
-- is otherwise unchanged then keeps its generation, notification status,
-- attempts and delivered destinations. A superseded fingerprint keeps its
-- marker, because no current work can match it.
UPDATE hosted_report_queue SET projection=(projection #- '{request,ownerUserId}') - 'ownerUserId'::text
WHERE projection ? 'ownerUserId' OR projection->'request' ? 'ownerUserId';
UPDATE hosted_report_queue SET fingerprint=hosted_report_queue_fingerprint(projection,site_ids)
WHERE fingerprint NOT LIKE 'superseded:%';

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
