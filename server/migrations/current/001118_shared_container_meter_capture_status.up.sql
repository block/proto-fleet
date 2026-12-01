-- Internal operations view of the meter evidence hold: one row for each meter
-- of each current container. It shows whether the closer is current and
-- whether each meter gives counter readings.
--
-- The facility meter of a container is always listed, so a container that
-- never sent a plant sample is visible. A PDU is listed when it has an hour
-- row in the last 28 days, which is the lookback of the closer.
--
-- The hour counts cover the checked hours: from checked_from to
-- closed_through. checked_from is the latest of the hold start, the start of
-- the 28 days, and the first hour row of the meter. Hours before the first
-- row of a meter are not counted, because the meter was not known then.
CREATE VIEW container_meter_reporting_capture_status AS
SELECT d.org_id AS organization_id,d.id AS device_id,d.device_identifier,meter.meter_kind,meter.component_id,
 control.hold_started_at,control.closed_through,control.last_success_at AS closer_last_success_at,
 extract(epoch FROM now()-control.closed_through)::double precision AS closer_lag_seconds,
 (reading.bucket IS NOT NULL)::boolean AS has_reading,
 reading.bucket AS last_reading_bucket,reading.last_reading_at,reading.last_reading_kwh,
 closed.bucket AS last_closed_bucket,closed.sample_count AS last_closed_sample_count,closed.reading_count AS last_closed_reading_count,
 checked.from_hour::timestamptz AS checked_from,
 -- A checked hour without a row and without a gap: the container sent no
 -- plant sample that listed the meter.
 GREATEST(checked.hours-stats.closed_hours-gap.checked_hours,0)::integer AS missing_hours,
 stats.hours_without_reading,
 -- The counter went down in the hour, or between the hour and the last
 -- earlier checked hour that has a reading.
 stats.hours_with_decrease,
 gap.hours AS gap_hours
FROM device d
JOIN discovered_device dd ON dd.id=d.discovered_device_id AND dd.org_id=d.org_id
CROSS JOIN container_meter_reporting_hour_control control
CROSS JOIN LATERAL (SELECT time_bucket(INTERVAL '1 hour',now()-INTERVAL '28 days') AS floor) recent
CROSS JOIN LATERAL (
 SELECT 'plant'::text AS meter_kind,''::text AS component_id
 UNION
 SELECT h.meter_kind,h.component_id FROM container_meter_reporting_hour h
 WHERE h.organization_id=d.org_id AND h.device_id=d.id AND h.bucket>=recent.floor
) meter
CROSS JOIN LATERAL (
 SELECT min(h.bucket) AS bucket FROM container_meter_reporting_hour h
 WHERE h.device_id=d.id AND h.meter_kind=meter.meter_kind AND h.component_id=meter.component_id
) first
-- Checked hours: [from_hour, to_hour). A meter without a row has none.
CROSS JOIN LATERAL (
 SELECT span.from_hour,span.to_hour,
  CASE WHEN span.to_hour>span.from_hour THEN (extract(epoch FROM span.to_hour-span.from_hour)/3600)::integer ELSE 0 END AS hours
 FROM (SELECT CASE WHEN first.bucket IS NOT NULL THEN GREATEST(control.hold_started_at,recent.floor,first.bucket) END AS from_hour,
  CASE WHEN first.bucket IS NOT NULL THEN control.closed_through END AS to_hour) span
) checked
LEFT JOIN LATERAL (
 SELECT h.bucket,h.sample_count,h.reading_count FROM container_meter_reporting_hour h
 WHERE h.device_id=d.id AND h.meter_kind=meter.meter_kind AND h.component_id=meter.component_id
 ORDER BY h.bucket DESC,h.revision DESC LIMIT 1
) closed ON true
LEFT JOIN LATERAL (
 SELECT h.bucket,h.last_reading_at,h.last_reading_kwh FROM container_meter_reporting_hour h
 WHERE h.device_id=d.id AND h.meter_kind=meter.meter_kind AND h.component_id=meter.component_id
  AND h.bucket>=checked.from_hour AND h.bucket<checked.to_hour
  AND h.reading_count>0
  AND h.revision=(SELECT max(r.revision) FROM container_meter_reporting_hour r
   WHERE r.device_id=h.device_id AND r.meter_kind=h.meter_kind AND r.component_id=h.component_id AND r.bucket=h.bucket)
 ORDER BY h.bucket DESC LIMIT 1
) reading ON true
CROSS JOIN LATERAL (
 SELECT count(*)::integer AS closed_hours,
  (count(*) FILTER (WHERE o.reading_count=0))::integer AS hours_without_reading,
  (count(*) FILTER (WHERE o.decrease_count>0 OR o.first_reading_kwh<o.previous_last))::integer AS hours_with_decrease
 FROM (
  SELECT l.*,lag(l.last_reading_kwh) OVER (PARTITION BY (l.reading_count>0) ORDER BY l.bucket) AS previous_last
  FROM (
   SELECT DISTINCT ON (h.bucket) h.bucket,h.reading_count,h.decrease_count,h.first_reading_kwh,h.last_reading_kwh
   FROM container_meter_reporting_hour h
   WHERE h.device_id=d.id AND h.meter_kind=meter.meter_kind AND h.component_id=meter.component_id
    AND h.bucket>=checked.from_hour AND h.bucket<checked.to_hour
   ORDER BY h.bucket,h.revision DESC
  ) l
 ) o
) stats
-- Gap hours from the first row of the meter, at any age, and the part of
-- them that is in the checked hours.
CROSS JOIN LATERAL (
 SELECT COALESCE(sum(GREATEST(extract(epoch FROM LEAST(g.to_bucket,control.closed_through)-GREATEST(g.from_bucket,first.bucket))/3600,0)),0)::integer AS hours,
  COALESCE(sum(GREATEST(extract(epoch FROM LEAST(g.to_bucket,checked.to_hour)-GREATEST(g.from_bucket,checked.from_hour))/3600,0)),0)::integer AS checked_hours
 FROM container_meter_reporting_hour_gap g
 WHERE first.bucket IS NOT NULL AND g.to_bucket>first.bucket
) gap
WHERE d.deleted_at IS NULL AND dd.deleted_at IS NULL AND dd.device_class=2;
