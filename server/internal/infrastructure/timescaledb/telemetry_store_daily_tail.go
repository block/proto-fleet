package timescaledb

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
)

const (
	// The telemetry summary worker (telemetry_summary_step, migration 001115)
	// refreshes the daily tier through time_bucket('24 hours', now()-end_offset)
	// and repeats that refresh on a fixed cadence. Must track the daily
	// end_offset in telemetry_summary_progress and the step's daily cadence.
	dailySummaryEndOffset = 24 * time.Hour
	dailySummaryCadence   = 6 * time.Hour
)

// dailyTailCoverage is how much of a daily request's right edge is served
// from the hourly aggregate and its raw tail instead of the daily aggregate.
// Daily buckets that start within end_offset+cadence of now can be
// unmaterialized. Rounding up to whole days, with the tail start truncated to
// the day, keeps the body on refreshed buckets and leaves at least 18h for a
// late worker run.
var dailyTailCoverage = roundUpDuration(dailySummaryEndOffset+dailySummaryCadence, dailyBucketDuration)

// roundUpDuration rounds d up to a whole multiple of unit.
func roundUpDuration(d, unit time.Duration) time.Duration {
	if rounded := d.Truncate(unit); rounded < d {
		return rounded + unit
	}
	return d
}

// appendDailyTail serves [tailStart, endTime] of a daily request. Hourly
// aggregate buckets are merged to the requested granularity up to the hourly
// raw tail boundary, and the hourly path's raw tail covers the rest. The
// merge keeps the daily body's per-device semantics, so averages and fleet
// sums agree across the seam. Metric failures propagate for the same reason
// as in appendHourlyRawTail.
//
// The raw tail is at most an hour wide per bucket and covers two to three
// hours. When the merged buckets are wider than an hour (90d and 1y charts),
// several raw points and the last merged bucket can share one chart bucket,
// and the chart keeps only one of them. Raw rows are fleet totals per bucket,
// so they cannot join the per-device merge. Those requests therefore end at
// the raw tail boundary: the newest data is at most hourlyRawTailCoverage plus
// one hour old, which is less than one requested bucket at 1y and about one
// at 90d.
func (s *TimescaleTelemetryStore) appendDailyTail(ctx context.Context, query models.CombinedMetricsQuery, body *models.CombinedMetric, tailStart, endTime time.Time) error {
	rawTailStart := endTime.Add(-hourlyRawTailCoverage).Truncate(time.Hour)
	if rawTailStart.Before(tailStart) {
		rawTailStart = tailStart
	}
	width := dailyTailBucketDuration(query.SlideInterval)

	if hourStart, hourEnd, ok := normalizeCompleteBucketRange(tailStart, rawTailStart, hourlyBucketDuration); ok {
		rows, err := s.hourlyMetricRows(ctx, query, hourStart, hourEnd)
		if err != nil {
			return fmt.Errorf("daily tail: %w", err)
		}
		if len(rows) > 0 {
			merged := mergeHourlyMetricRows(rows, tailStart, width)
			body.Metrics = append(body.Metrics, s.aggregateHourlyRows(merged, query.MeasurementTypes, query.AggregationTypes)...)
		}

		statusRows, err := s.hourlyStatusRows(ctx, query.OrganizationID, query.DeviceIDs, hourStart, hourEnd)
		if err != nil {
			s.logger.Error("failed to query hourly status aggregates", slog.String("error", err.Error()))
		} else {
			merged := mergeHourlyStatusRows(statusRows, tailStart, width)
			body.TemperatureStatusCounts = append(body.TemperatureStatusCounts, aggregateStatusRows(merged)...)
		}
	}

	if width > hourlyBucketDuration {
		return nil
	}
	if err := s.appendHourlyRawTail(ctx, query, body, rawTailStart, endTime); err != nil {
		return fmt.Errorf("daily tail: %w", err)
	}
	return nil
}

// dailyTailBucketDuration is the bucket width of the hourly part of a daily
// tail: the requested slide interval rounded up to whole hours, so no hourly
// row is split, and capped at the daily body width. A request without a slide
// interval gets the daily width, the same shape as the daily body.
func dailyTailBucketDuration(slideInterval *time.Duration) time.Duration {
	if slideInterval == nil || *slideInterval <= 0 {
		return dailyBucketDuration
	}
	if *slideInterval <= hourlyBucketDuration {
		return hourlyBucketDuration
	}
	return min(roundUpDuration(*slideInterval, hourlyBucketDuration), dailyBucketDuration)
}

// tailGridBucket returns the start of the width-wide bucket that contains at,
// on a grid anchored at origin.
func tailGridBucket(at, origin time.Time, width time.Duration) time.Time {
	return origin.Add(time.Duration(floorDiv(at.Sub(origin).Nanoseconds(), width.Nanoseconds()) * width.Nanoseconds()))
}

// hourlyMeasureSum accumulates one measurement of one device across hourly
// rows.
type hourlyMeasureSum struct {
	weighted   float64
	points     int64
	hours      int
	minVal     float64
	maxVal     float64
	realMinMax bool
}

func (m *hourlyMeasureSum) add(avg, minVal, maxVal float64, hasRealMinMax bool, dataPoints int64) {
	if m.hours == 0 {
		m.minVal, m.maxVal, m.realMinMax = minVal, maxVal, hasRealMinMax
	} else {
		m.minVal = min(m.minVal, minVal)
		m.maxVal = max(m.maxVal, maxVal)
		m.realMinMax = m.realMinMax && hasRealMinMax
	}
	m.weighted += avg * float64(dataPoints)
	m.points += dataPoints
	m.hours++
}

func (m *hourlyMeasureSum) avg() float64 {
	if m.points == 0 {
		return 0
	}
	return m.weighted / float64(m.points)
}

func (m *hourlyMeasureSum) bounds() (minVal, maxVal sql.NullFloat64) {
	if m.hours == 0 || !m.realMinMax {
		return sql.NullFloat64{}, sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: m.minVal, Valid: true}, sql.NullFloat64{Float64: m.maxVal, Valid: true}
}

// tailDeviceBucket keys a device's rows inside one merged tail bucket.
type tailDeviceBucket struct {
	bucket time.Time
	device string
}

// hourlySampleWeight is the number of samples behind an hourly average of mt.
// device_metrics_hourly stores no per-measurement counts: data_points is
// COUNT(*), while each avg_* is AVG(column), which skips NULL readings. Power
// alone has an exact count, SUM(power_w)/AVG(power_w). The other measurements
// fall back to data_points, so their merged average is exact only when every
// sample in the merged hours reports the measurement, or when each hour lacks
// it in the same share of samples. Otherwise an hour with few readings gets
// too much weight, and the result can differ from the daily aggregate, which
// averages raw readings directly. Exact counts need new aggregate columns.
func hourlySampleWeight(row sqlc.DeviceMetricsHourly, mt models.MeasurementType) int64 {
	if mt == models.MeasurementTypePower && row.TotalPower.Valid && row.AvgPower > 0 {
		if samples := math.Round(row.TotalPower.Float64 / row.AvgPower); samples >= 1 {
			return int64(samples)
		}
	}
	return row.DataPoints
}

// hourlyMergeValues is extractHourlyValues for the tail merge. The daily
// aggregate averages zero-watt readings with the rest of the day, so a merged
// hour at 0 W must count too. extractHourlyValues treats avg_power 0 as no
// reading; SUM(power_w) is non-NULL whenever the hour has a power reading,
// so the merge uses it instead. A 0 W hour has no SUM/AVG count and weighs by
// data_points. Fan speed and efficiency have no such column, so a 0 average
// still reads as no reading for them.
func hourlyMergeValues(row sqlc.DeviceMetricsHourly, mt models.MeasurementType) (avg, minVal, maxVal float64, hasRealMinMax, ok bool) {
	if mt == models.MeasurementTypePower {
		return row.AvgPower, 0, 0, false, row.TotalPower.Valid
	}
	return extractHourlyValues(row, mt)
}

// mergeHourlyMetricRows folds each device's hourly rows into width-wide
// buckets on a grid anchored at origin. A measurement averages only the hours
// that report it (hourlyMergeValues), weighted by hourlySampleWeight, to
// approximate the raw-reading average that the daily aggregate stores. The
// merged data_points is the sum of COUNT(*), equal to the daily aggregate's
// value, so fleet weighting across devices matches the daily body. Min and
// max stay real only when every contributing hour has them.
func mergeHourlyMetricRows(rows []sqlc.DeviceMetricsHourly, origin time.Time, width time.Duration) []sqlc.DeviceMetricsHourly {
	if width <= hourlyBucketDuration {
		return rows
	}
	type deviceSums struct {
		hashRate, temp, fanRpm, power, efficiency hourlyMeasureSum
		dataPoints                                int64
	}
	sums := make(map[tailDeviceBucket]*deviceSums)
	var order []tailDeviceBucket
	for _, row := range rows {
		key := tailDeviceBucket{tailGridBucket(row.Bucket, origin, width), row.DeviceIdentifier}
		acc, ok := sums[key]
		if !ok {
			acc = &deviceSums{}
			sums[key] = acc
			order = append(order, key)
		}
		acc.dataPoints += row.DataPoints
		measures := [...]struct {
			mt  models.MeasurementType
			sum *hourlyMeasureSum
		}{
			{models.MeasurementTypeHashrate, &acc.hashRate},
			{models.MeasurementTypeTemperature, &acc.temp},
			{models.MeasurementTypeFanSpeed, &acc.fanRpm},
			{models.MeasurementTypePower, &acc.power},
			{models.MeasurementTypeEfficiency, &acc.efficiency},
		}
		for _, measure := range measures {
			if avg, minVal, maxVal, hasRealMinMax, ok := hourlyMergeValues(row, measure.mt); ok {
				measure.sum.add(avg, minVal, maxVal, hasRealMinMax, hourlySampleWeight(row, measure.mt))
			}
		}
	}

	merged := make([]sqlc.DeviceMetricsHourly, 0, len(order))
	for _, key := range order {
		acc := sums[key]
		row := sqlc.DeviceMetricsHourly{
			Bucket:           key.bucket,
			DeviceIdentifier: key.device,
			AvgHashRate:      acc.hashRate.avg(),
			AvgTemp:          acc.temp.avg(),
			AvgFanRpm:        acc.fanRpm.avg(),
			AvgPower:         acc.power.avg(),
			AvgEfficiency:    acc.efficiency.avg(),
			DataPoints:       acc.dataPoints,
		}
		row.MinHashRate, row.MaxHashRate = acc.hashRate.bounds()
		row.MinTemp, row.MaxTemp = acc.temp.bounds()
		merged = append(merged, row)
	}
	return merged
}

// mergeHourlyStatusRows sums each device's hourly temperature histograms into
// width-wide buckets on a grid anchored at origin, so aggregateStatusRows
// still counts each device once per bucket.
func mergeHourlyStatusRows(rows []sqlc.DeviceStatusHourly, origin time.Time, width time.Duration) []statusData {
	merged := make(map[tailDeviceBucket]*statusData)
	var order []tailDeviceBucket
	for _, row := range rows {
		key := tailDeviceBucket{tailGridBucket(row.Bucket, origin, width), row.DeviceIdentifier}
		acc, ok := merged[key]
		if !ok {
			acc = &statusData{bucket: key.bucket}
			merged[key] = acc
			order = append(order, key)
		}
		d := extractStatusDataHourly(row)
		acc.tempBelow0 += d.tempBelow0
		acc.temp010 += d.temp010
		acc.temp1020 += d.temp1020
		acc.temp2030 += d.temp2030
		acc.temp3040 += d.temp3040
		acc.temp4050 += d.temp4050
		acc.temp5060 += d.temp5060
		acc.temp6070 += d.temp6070
		acc.temp7080 += d.temp7080
		acc.temp8090 += d.temp8090
		acc.temp90100 += d.temp90100
		acc.temp100Plus += d.temp100Plus
	}

	result := make([]statusData, 0, len(order))
	for _, key := range order {
		result = append(result, *merged[key])
	}
	return result
}
