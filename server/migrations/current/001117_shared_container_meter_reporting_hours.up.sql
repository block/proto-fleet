-- Hourly evidence of the cumulative energy counters that container meters
-- report. container_plant_metrics keeps each plant sample for 30 days only.
-- This hold keeps one small row for each meter and closed hour, without a
-- retention policy. It is provisional: it records what the stored samples
-- showed, and it does not certify metered energy.

-- Closer state. closed_through is an exclusive hour end: each hour with
-- bucket < closed_through has its rows or a covering gap row. Hours before
-- hold_started_at are outside the hold.
CREATE TABLE container_meter_reporting_hour_control (
 singleton boolean CONSTRAINT pk_container_meter_reporting_hour_control PRIMARY KEY DEFAULT true
  CONSTRAINT ck_container_meter_reporting_hour_control_singleton CHECK(singleton),
 hold_started_at timestamptz NOT NULL,
 closed_through timestamptz NOT NULL,
 last_success_at timestamptz,
 CONSTRAINT ck_container_meter_reporting_hour_control_aligned CHECK(time_bucket(INTERVAL '1 hour',hold_started_at)=hold_started_at
  AND time_bucket(INTERVAL '1 hour',closed_through)=closed_through),
 CONSTRAINT ck_container_meter_reporting_hour_control_order CHECK(hold_started_at<=closed_through)
);
-- The hold starts at the first full hour after this migration; nothing is backfilled.
INSERT INTO container_meter_reporting_hour_control(singleton,hold_started_at,closed_through)
SELECT true,start,start FROM (SELECT time_bucket(INTERVAL '1 hour',clock_timestamp())+INTERVAL '1 hour' AS start) hold;

-- One row for each meter, closed hour and revision. A meter is the facility
-- meter of a container ('plant', empty component_id) or one of its PDUs.
-- There is no foreign key to device: evidence must stay when a device is
-- deleted, so the row carries the identity that applied at capture.
--
-- The readings are cumulative counters, not energy for the hour. A reader
-- gets energy from the difference between readings, and must first check
-- decrease_count and the readings of the adjacent hours for a reset.
-- A PDU identifier is device input without a length limit. The hold keeps a
-- PDU only when its identifier is at most 255 bytes, because a longer
-- identifier can be too large for the primary key index, and that error
-- would stop the closer for all meters.
-- sample_count is the number of stored samples that listed the meter.
-- reading_count is the number of those samples that had a counter value.
CREATE TABLE container_meter_reporting_hour (
 organization_id bigint NOT NULL,
 device_id bigint NOT NULL,
 device_identifier text NOT NULL,
 meter_kind text NOT NULL CONSTRAINT ck_container_meter_reporting_hour_kind CHECK(meter_kind IN ('plant','pdu')),
 component_id text NOT NULL,
 bucket timestamptz NOT NULL CONSTRAINT ck_container_meter_reporting_hour_bucket CHECK(time_bucket(INTERVAL '1 hour',bucket)=bucket),
 revision integer NOT NULL CONSTRAINT ck_container_meter_reporting_hour_revision CHECK(revision>=1),
 captured_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 capture_reason text NOT NULL CONSTRAINT ck_container_meter_reporting_hour_reason CHECK(capture_reason IN ('closed')),
 sample_count integer NOT NULL CONSTRAINT ck_container_meter_reporting_hour_samples CHECK(sample_count>=1),
 reading_count integer NOT NULL,
 first_reading_kwh double precision,
 first_reading_at timestamptz,
 last_reading_kwh double precision,
 last_reading_at timestamptz,
 min_reading_kwh double precision,
 max_reading_kwh double precision,
 decrease_count integer NOT NULL CONSTRAINT ck_container_meter_reporting_hour_decreases CHECK(decrease_count>=0),
 CONSTRAINT pk_container_meter_reporting_hour PRIMARY KEY(device_id,meter_kind,component_id,bucket,revision),
 CONSTRAINT ck_container_meter_reporting_hour_component CHECK((meter_kind='plant')=(component_id='')),
 CONSTRAINT ck_container_meter_reporting_hour_component_length CHECK(octet_length(component_id)<=255),
 CONSTRAINT ck_container_meter_reporting_hour_readings CHECK(reading_count BETWEEN 0 AND sample_count
  AND CASE WHEN reading_count=0
   THEN num_nonnulls(first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh)=0
   ELSE num_nulls(first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh)=0
    AND first_reading_at>=bucket AND first_reading_at<=last_reading_at AND last_reading_at<bucket+INTERVAL '1 hour'
    AND min_reading_kwh<=max_reading_kwh END)
);
CREATE INDEX idx_container_meter_reporting_hour_org_bucket ON container_meter_reporting_hour(organization_id,bucket);

-- Hours the closer will never write, covering bucket >= from_bucket and < to_bucket.
CREATE TABLE container_meter_reporting_hour_gap (
 gap_id bigint GENERATED ALWAYS AS IDENTITY CONSTRAINT pk_container_meter_reporting_hour_gap PRIMARY KEY,
 from_bucket timestamptz NOT NULL,
 to_bucket timestamptz NOT NULL,
 reason text NOT NULL CONSTRAINT ck_container_meter_reporting_hour_gap_reason CHECK(reason<>''),
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CONSTRAINT ck_container_meter_reporting_hour_gap_bounds CHECK(from_bucket<to_bucket
  AND time_bucket(INTERVAL '1 hour',from_bucket)=from_bucket AND time_bucket(INTERVAL '1 hour',to_bucket)=to_bucket)
);

CREATE FUNCTION reject_container_meter_reporting_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 RAISE EXCEPTION 'container meter reporting evidence is append-only';
END;
$$;
CREATE TRIGGER container_meter_reporting_hour_immutable
 BEFORE UPDATE OR DELETE OR TRUNCATE ON container_meter_reporting_hour
 FOR EACH STATEMENT EXECUTE FUNCTION reject_container_meter_reporting_mutation();
CREATE TRIGGER container_meter_reporting_hour_gap_immutable
 BEFORE UPDATE OR DELETE OR TRUNCATE ON container_meter_reporting_hour_gap
 FOR EACH STATEMENT EXECUTE FUNCTION reject_container_meter_reporting_mutation();

-- The meter-hours that the stored plant samples give for [from_bucket,
-- to_bucket). A value counts as a reading only when it is a JSON number that
-- is zero or more. Zero stays, because it shows a reset or a failed read.
-- A PDU with an identifier of more than 255 bytes is not in the result.
-- decrease_count compares each reading with the reading before it in the same
-- hour. A decrease across an hour boundary shows in the rows of the two hours.
CREATE FUNCTION container_meter_reporting_hour_rows(from_bucket timestamptz,to_bucket timestamptz)
RETURNS TABLE(organization_id bigint,device_id bigint,device_identifier text,meter_kind text,component_id text,bucket timestamptz,
 sample_count integer,reading_count integer,first_reading_kwh double precision,first_reading_at timestamptz,
 last_reading_kwh double precision,last_reading_at timestamptz,min_reading_kwh double precision,max_reading_kwh double precision,
 decrease_count integer)
LANGUAGE sql STABLE AS $$
 WITH listed AS (
  SELECT m.device_id,m.time,'plant'::text AS meter_kind,''::text AS component_id,m.metrics->'active_energy_kwh' AS value
  FROM container_plant_metrics m
  WHERE m.time>=from_bucket AND m.time<to_bucket
  UNION ALL
  SELECT m.device_id,m.time,'pdu',p.item->>'component_id',p.item->'active_energy_kwh'
  FROM container_plant_metrics m
  CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(m.metrics->'power_distributions')='array'
   THEN m.metrics->'power_distributions' ELSE '[]'::jsonb END) p(item)
  WHERE m.time>=from_bucket AND m.time<to_bucket
   AND jsonb_typeof(p.item)='object' AND octet_length(COALESCE(p.item->>'component_id','')) BETWEEN 1 AND 255
 ), entry AS (
  SELECT l.device_id,l.time,l.meter_kind,l.component_id,
   CASE WHEN jsonb_typeof(l.value)='number' AND l.value::text::double precision>=0 THEN l.value::text::double precision END AS reading
  FROM listed l
 ), sample AS (
  -- One plant sample can list the same PDU more than once. The entries have
  -- one time, so they have no sequence. They count as one sample, and that
  -- sample has a reading only when all its entries give the same reading.
  SELECT e.device_id,e.time,e.meter_kind,e.component_id,time_bucket(INTERVAL '1 hour',e.time) AS bucket,
   CASE WHEN count(*)=count(e.reading) AND min(e.reading)=max(e.reading) THEN min(e.reading) END AS reading
  FROM entry e
  GROUP BY e.device_id,e.time,e.meter_kind,e.component_id
 ), ordered AS (
  -- The partition includes whether the sample has a reading, so the lag is
  -- the previous reading and not a sample without one.
  SELECT s.*,lag(s.reading) OVER (PARTITION BY s.device_id,s.meter_kind,s.component_id,s.bucket,(s.reading IS NULL) ORDER BY s.time) AS previous
  FROM sample s
 )
 SELECT d.org_id,o.device_id,d.device_identifier,o.meter_kind,o.component_id,o.bucket,
  count(*)::integer,count(o.reading)::integer,
  (array_agg(o.reading ORDER BY o.time) FILTER (WHERE o.reading IS NOT NULL))[1],
  min(o.time) FILTER (WHERE o.reading IS NOT NULL),
  (array_agg(o.reading ORDER BY o.time DESC) FILTER (WHERE o.reading IS NOT NULL))[1],
  max(o.time) FILTER (WHERE o.reading IS NOT NULL),
  min(o.reading),max(o.reading),
  (count(*) FILTER (WHERE o.reading<o.previous))::integer
 FROM ordered o JOIN device d ON d.id=o.device_id
 GROUP BY d.org_id,o.device_id,d.device_identifier,o.meter_kind,o.component_id,o.bucket
$$;

-- Close each hour that ended at least grace ago, at most max_hours in one
-- call. Plant samples older than lookback are near their retention limit. If
-- the closer is that far behind, it records the expired hours as one gap and
-- continues after them. The lookback must be at least one hour more than
-- the grace. With a shorter lookback, the closer would record an hour as a
-- gap before that hour can close. Returns the number of rows written.
CREATE FUNCTION container_meter_reporting_hour_close(as_of timestamptz,grace interval DEFAULT INTERVAL '30 minutes',
 lookback interval DEFAULT INTERVAL '28 days',max_hours integer DEFAULT 24)
RETURNS integer LANGUAGE plpgsql AS $$
DECLARE
 control container_meter_reporting_hour_control;
 effective_at timestamptz := LEAST(as_of,clock_timestamp());
 expired_before timestamptz;
 target timestamptz;
 written integer := 0;
BEGIN
 IF grace IS NULL OR grace<INTERVAL '0' THEN RAISE EXCEPTION 'meter evidence grace must not be negative, got %',grace; END IF;
 IF lookback IS NULL OR lookback<=INTERVAL '0' OR lookback>INTERVAL '28 days' THEN
  RAISE EXCEPTION 'meter evidence lookback must be positive and at most 28 days, got %',lookback;
 END IF;
 IF lookback<grace+INTERVAL '1 hour' THEN
  RAISE EXCEPTION 'meter evidence lookback must be at least 1 hour more than the grace, got lookback % and grace %',lookback,grace;
 END IF;
 IF max_hours IS NULL OR max_hours<1 THEN RAISE EXCEPTION 'meter evidence max_hours must be positive, got %',max_hours; END IF;
 SELECT * INTO STRICT control FROM container_meter_reporting_hour_control WHERE singleton FOR UPDATE;
 expired_before := time_bucket(INTERVAL '1 hour',effective_at-lookback);
 IF control.closed_through<expired_before THEN
  INSERT INTO container_meter_reporting_hour_gap(from_bucket,to_bucket,reason)
  VALUES(control.closed_through,expired_before,'closer fell behind past the lookback');
  control.closed_through := expired_before;
 END IF;
 target := LEAST(time_bucket(INTERVAL '1 hour',effective_at-grace),control.closed_through+max_hours*INTERVAL '1 hour');
 IF target>control.closed_through THEN
  INSERT INTO container_meter_reporting_hour(organization_id,device_id,device_identifier,meter_kind,component_id,bucket,revision,capture_reason,
   sample_count,reading_count,first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh,decrease_count)
  SELECT r.organization_id,r.device_id,r.device_identifier,r.meter_kind,r.component_id,r.bucket,1,'closed',
   r.sample_count,r.reading_count,r.first_reading_kwh,r.first_reading_at,r.last_reading_kwh,r.last_reading_at,r.min_reading_kwh,r.max_reading_kwh,r.decrease_count
  FROM container_meter_reporting_hour_rows(control.closed_through,target) r;
  GET DIAGNOSTICS written=ROW_COUNT;
  control.closed_through := target;
 END IF;
 UPDATE container_meter_reporting_hour_control SET closed_through=control.closed_through,last_success_at=clock_timestamp() WHERE singleton;
 RETURN written;
END;
$$;

CREATE PROCEDURE container_meter_reporting_hour_job(job_id integer,config jsonb)
LANGUAGE plpgsql AS $$
BEGIN
 IF NOT COALESCE((config->>'enabled')::boolean,false) THEN RETURN; END IF;
 PERFORM container_meter_reporting_hour_close(clock_timestamp(),
  COALESCE((config->>'grace')::interval,INTERVAL '30 minutes'),
  COALESCE((config->>'lookback')::interval,INTERVAL '28 days'),
  COALESCE((config->>'max_hours')::integer,24));
END;
$$;
SELECT add_job('container_meter_reporting_hour_job',INTERVAL '15 minutes',
 config=>'{"enabled":true,"grace":"30 minutes","lookback":"28 days","max_hours":24}'::jsonb,
 fixed_schedule=>false);
SELECT alter_job(job_id,max_runtime=>INTERVAL '10 minutes',retry_period=>INTERVAL '5 minutes')
FROM timescaledb_information.jobs WHERE proc_name='container_meter_reporting_hour_job';
