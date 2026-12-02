-- The owners are not restored, so the columns return nullable. Saved
-- schedules keep no owner, and requeued notifications stay requeued.
ALTER TABLE hosted_report_queue DROP CONSTRAINT ck_hosted_report_queue_notification;
ALTER TABLE hosted_report_queue ADD CONSTRAINT ck_hosted_report_queue_notification CHECK(notification_status IN ('pending','sent','failed','acknowledged','quiet','unrouted','exhausted','blocked'));

ALTER TABLE hosted_report_queue ADD COLUMN owner_id bigint REFERENCES "user"(id);
ALTER TABLE hosted_report_request ADD COLUMN owner_id bigint REFERENCES "user"(id);
ALTER TABLE hosted_report ADD COLUMN owner_id bigint REFERENCES "user"(id);
