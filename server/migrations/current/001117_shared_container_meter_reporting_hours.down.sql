-- Meter evidence has no other copy after the plant samples expire, so this
-- rollback removes the hold only when it is empty.
-- The closer locks the control row first, then writes the gap table and the
-- hour table. This rollback locks the control table first, so it waits for a
-- closer that is in progress and the two cannot deadlock.
LOCK TABLE container_meter_reporting_hour_control IN ACCESS EXCLUSIVE MODE;
LOCK TABLE container_meter_reporting_hour,container_meter_reporting_hour_gap IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
 IF EXISTS(SELECT 1 FROM container_meter_reporting_hour) OR EXISTS(SELECT 1 FROM container_meter_reporting_hour_gap) THEN
  RAISE EXCEPTION 'container meter reporting evidence exists; export it before rollback';
 END IF;
END;
$$;
SELECT delete_job(job_id) FROM timescaledb_information.jobs WHERE proc_name='container_meter_reporting_hour_job';
DROP PROCEDURE container_meter_reporting_hour_job(integer,jsonb);
DROP FUNCTION container_meter_reporting_hour_close(timestamptz,interval,interval,integer);
DROP FUNCTION container_meter_reporting_hour_rows(timestamptz,timestamptz);
DROP TABLE container_meter_reporting_hour;
DROP TABLE container_meter_reporting_hour_gap;
DROP FUNCTION reject_container_meter_reporting_mutation();
DROP TABLE container_meter_reporting_hour_control;
