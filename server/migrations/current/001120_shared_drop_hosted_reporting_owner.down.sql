-- The previous schema requires an owner on every report, request, queue item
-- and saved schedule, and the dropped owners cannot be recovered. Reject
-- rollback while any of these remain.
LOCK TABLE hosted_report, hosted_report_request, hosted_report_queue, hosted_reporting_inputs IN ACCESS EXCLUSIVE MODE;
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM hosted_report) OR EXISTS(SELECT 1 FROM hosted_report_request) OR EXISTS(SELECT 1 FROM hosted_report_queue)
  OR EXISTS(SELECT 1 FROM hosted_reporting_inputs WHERE configuration ? 'schedule') THEN
  RAISE EXCEPTION 'retained reporting work without owners prevents rollback';
 END IF;
END $$;
DROP FUNCTION hosted_report_queue_fingerprint(jsonb, bigint[]);
ALTER TABLE hosted_report_queue DROP CONSTRAINT ck_hosted_report_queue_notification;
ALTER TABLE hosted_report_queue ADD CONSTRAINT ck_hosted_report_queue_notification CHECK(notification_status IN ('pending','sent','failed','acknowledged','quiet','unrouted','exhausted','blocked'));

ALTER TABLE hosted_report_queue ADD COLUMN owner_id bigint NOT NULL REFERENCES "user"(id);
ALTER TABLE hosted_report_request ADD COLUMN owner_id bigint NOT NULL REFERENCES "user"(id);
ALTER TABLE hosted_report ADD COLUMN owner_id bigint NOT NULL REFERENCES "user"(id);
