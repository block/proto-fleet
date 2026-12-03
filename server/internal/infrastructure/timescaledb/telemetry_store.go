package timescaledb

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/telemetry"
	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
)

const (
	// Data source selection thresholds
	// Queries <= 1 day use raw data for highest resolution
	rawDataMaxDuration = 24 * time.Hour
	// Queries between 1 day and 10 days use hourly aggregates
	hourlyMaxDuration = 10 * 24 * time.Hour
	// Queries > 10 days use daily aggregates
	hourlyBucketDuration = time.Hour
	dailyBucketDuration  = 24 * time.Hour
	maxRawMetricBuckets  = 10000

	// Stay inside three calendar months, including daylight-saving changes.
	deviceStatusHourlyReadWindow = 88 * dailyBucketDuration

	// Wide selectors scan one raw row per device per poll interval, so an
	// org-wide 24h request at a 5k fleet reads ~43M rows; past these exact
	// limits (no estimates) such requests serve from the hourly aggregates.
	rawAllDevicesMaxDuration = 5 * time.Hour
	maxRawDeviceList         = 500

	// hourlyRawTailCoverage is how much of a raw-window request's right edge
	// the hourly path serves from raw data instead of the aggregate. The
	// hourly CAGG refresh policy (migration 000006) materializes on a
	// 30 minute schedule with a 1 hour end_offset, so hour buckets starting
	// within the last ~2.5h can be unmaterialized. A 2h tail whose start is
	// truncated to the hour keeps the body at buckets starting >=3h before
	// the request end, clear of that worst case. Must track those policy
	// values.
	hourlyRawTailCoverage = 2 * time.Hour

	// The telemetry summary worker (telemetry_summary_step, migration 001115)
	// refreshes the daily tier through time_bucket('24 hours', now()-end_offset)
	// and repeats that refresh on a fixed cadence. Must track the daily
	// end_offset in telemetry_summary_progress and the step's daily cadence.
	dailySummaryEndOffset = 24 * time.Hour
	dailySummaryCadence   = 6 * time.Hour

	// Raw snapshot scans cost one row per device per minute, and rollup gaps
	// come from the same writer outages as raw gaps, so an oversized raw
	// fallback pays a huge scan to recover nothing. All-devices requests are
	// bounded by range alone (fleet size is unknown here); device lists by
	// estimated scanned rows (600k ~ the 2h cap at a 5k-device fleet).
	maxRawUptimeFallbackRange = 2 * time.Hour
	maxRawUptimeFallbackRows  = 600_000

	minuteUptimeRetention = 7 * 24 * time.Hour

	// fleetMetricRollupReadMaxDuration keeps the new 90s dashboard rollup on
	// the raw-window paths. Longer ranges already use hourly/daily aggregates.
	fleetMetricRollupReadMaxDuration = rawDataMaxDuration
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

// dataSource represents which table to query from based on time range
type dataSource int

const (
	dataSourceRaw dataSource = iota
	dataSourceHourly
	dataSourceDaily
)

func (ds dataSource) String() string {
	switch ds {
	case dataSourceRaw:
		return "raw"
	case dataSourceHourly:
		return "hourly"
	case dataSourceDaily:
		return "daily"
	default:
		return "unknown"
	}
}

// selectDataSource routes by resolved duration and selector width. Raw scan
// cost grows with devices x duration, so wide selectors (all devices, or
// device lists past maxRawDeviceList) serve raw only up to
// rawAllDevicesMaxDuration and fall to the continuous aggregates beyond it.
func selectDataSource(startTime, endTime time.Time, deviceCount int) dataSource {
	duration := endTime.Sub(startTime)
	narrow := deviceCount > 0 && deviceCount <= maxRawDeviceList
	if duration <= rawDataMaxDuration && (narrow || duration <= rawAllDevicesMaxDuration) {
		return dataSourceRaw
	}
	if duration <= hourlyMaxDuration {
		return dataSourceHourly
	}
	return dataSourceDaily
}

// normalizeCompleteBucketRange returns a query range that only includes complete buckets.
// The SQL queries filter using `bucket <= end`, where `bucket` is the bucket start time.
// To exclude an in-progress last bucket, shift the end time back by one full bucket.
func normalizeCompleteBucketRange(startTime, endTime time.Time, bucketDuration time.Duration) (time.Time, time.Time, bool) {
	completeEndTime := endTime.Add(-bucketDuration)
	if completeEndTime.Before(startTime) {
		return time.Time{}, time.Time{}, false
	}
	return startTime, completeEndTime, true
}

func rawMetricBucketDuration(slideInterval *time.Duration, allDevices bool) time.Duration {
	bucketDuration := DefaultBucketDuration
	if slideInterval != nil && *slideInterval > 0 {
		bucketDuration = *slideInterval
	}
	if bucketDuration < time.Second {
		return DefaultBucketDuration
	}
	if allDevices && bucketDuration < DefaultBucketDuration {
		return DefaultBucketDuration
	}
	return bucketDuration
}

// timeBucketOrigin is TimescaleDB's default time_bucket origin for
// sub-month intervals. Bucket counting must use the same grid: an unaligned
// window straddles one more boundary than its duration implies, so counting
// duration/width+1 undercounts and can let a request past the bucket cap.
var timeBucketOrigin = time.Date(2000, time.January, 3, 0, 0, 0, 0, time.UTC)

func rawMetricBucketCount(startTime, endTime time.Time, bucketDuration time.Duration) int64 {
	if bucketDuration <= 0 || endTime.Before(startTime) {
		return 0
	}
	width := bucketDuration.Nanoseconds()
	firstBucket := floorDiv(startTime.Sub(timeBucketOrigin).Nanoseconds(), width)
	lastBucket := floorDiv(endTime.Sub(timeBucketOrigin).Nanoseconds(), width)
	return lastBucket - firstBucket + 1
}

// floorDiv floors instead of truncating toward zero so pre-origin timestamps
// still map to the correct bucket index.
func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// completeRawBucketWindow shrinks a window to whole time_bucket cells: the
// start rounds up and the end rounds down to the grid. Partial edge buckets
// only contain devices sampled inside the clipped fragment, so fleet sums sag
// at both window edges and the newest point rewrites itself as the bucket
// fills. ok is false when no complete bucket fits.
func completeRawBucketWindow(startTime, endTime time.Time, bucketDuration time.Duration) (time.Time, time.Time, bool) {
	if bucketDuration <= 0 || endTime.Before(startTime) {
		return time.Time{}, time.Time{}, false
	}
	width := bucketDuration.Nanoseconds()
	startOffset := startTime.Sub(timeBucketOrigin).Nanoseconds()
	firstBucket := floorDiv(startOffset, width)
	if startOffset%width != 0 {
		firstBucket++
	}
	// The queries filter time <= end, so a cell is fully covered once end
	// reaches its last representable instant, one nanosecond short of the
	// next boundary
	lastBucket := floorDiv(endTime.Sub(timeBucketOrigin).Nanoseconds()+1, width) - 1
	if lastBucket < firstBucket {
		return time.Time{}, time.Time{}, false
	}
	alignedStart := timeBucketOrigin.Add(time.Duration(firstBucket * width))
	// The queries filter time <= end, so the end lands just inside the last
	// complete bucket
	alignedEnd := timeBucketOrigin.Add(time.Duration((lastBucket+1)*width) - time.Nanosecond)
	return alignedStart, alignedEnd, true
}

// statusData holds a per-device temperature histogram for one bucket.
type statusData struct {
	bucket      time.Time
	tempBelow0  int32
	temp010     int32
	temp1020    int32
	temp2030    int32
	temp3040    int32
	temp4050    int32
	temp5060    int32
	temp6070    int32
	temp7080    int32
	temp8090    int32
	temp90100   int32
	temp100Plus int32
}

// toStatusCounts converts temperature histogram data to status counts.
// Maps histogram buckets to status categories. The thresholds must match the
// temp_*_count filters in server/sqlc/queries/fleet_metric_rollups.sql:
//   - Cold: temp < 0 → tempBelow0 bucket
//   - Ok: 0 <= temp < 70 → buckets 0-10 through 60-70
//   - Hot: 70 <= temp < 90 → buckets 70-80 and 80-90
//   - Critical: temp >= 90 → buckets 90-100 and 100+
func (d statusData) toStatusCounts() (cold, ok, hot, critical int32) {
	cold = d.tempBelow0
	ok = d.temp010 + d.temp1020 + d.temp2030 + d.temp3040 +
		d.temp4050 + d.temp5060 + d.temp6070
	hot = d.temp7080 + d.temp8090
	critical = d.temp90100 + d.temp100Plus
	return
}

func extractStatusDataHourly(row sqlc.DeviceStatusHourly) statusData {
	return statusData{
		bucket:      row.Bucket,
		tempBelow0:  row.TempBelow0,
		temp010:     row.Temp010,
		temp1020:    row.Temp1020,
		temp2030:    row.Temp2030,
		temp3040:    row.Temp3040,
		temp4050:    row.Temp4050,
		temp5060:    row.Temp5060,
		temp6070:    row.Temp6070,
		temp7080:    row.Temp7080,
		temp8090:    row.Temp8090,
		temp90100:   row.Temp90100,
		temp100Plus: row.Temp100Plus,
	}
}

func extractStatusDataDaily(row sqlc.DeviceStatusDaily) statusData {
	return statusData{
		bucket:      row.Bucket,
		tempBelow0:  row.TempBelow0,
		temp010:     row.Temp010,
		temp1020:    row.Temp1020,
		temp2030:    row.Temp2030,
		temp3040:    row.Temp3040,
		temp4050:    row.Temp4050,
		temp5060:    row.Temp5060,
		temp6070:    row.Temp6070,
		temp7080:    row.Temp7080,
		temp8090:    row.Temp8090,
		temp90100:   row.Temp90100,
		temp100Plus: row.Temp100Plus,
	}
}

// aggregateStatusRows counts each device once in its dominant temp category.
func aggregateStatusRows(rows []statusData) []models.TemperatureStatusCount {
	if len(rows) == 0 {
		return nil
	}

	type statusCounts struct {
		cold, ok, hot, critical int32
	}
	buckets := make(map[time.Time]*statusCounts)

	for _, row := range rows {
		counts, exists := buckets[row.bucket]
		if !exists {
			counts = &statusCounts{}
			buckets[row.bucket] = counts
		}

		cold, ok, hot, critical := row.toStatusCounts()
		maxTempCount := cold
		tempCategory := "cold"
		if ok > maxTempCount {
			maxTempCount = ok
			tempCategory = "ok"
		}
		if hot > maxTempCount {
			maxTempCount = hot
			tempCategory = "hot"
		}
		if critical > maxTempCount {
			tempCategory = "critical"
		}

		switch tempCategory {
		case "cold":
			counts.cold++
		case "ok":
			counts.ok++
		case "hot":
			counts.hot++
		case "critical":
			counts.critical++
		}
	}

	bucketTimes := make([]time.Time, 0, len(buckets))
	for t := range buckets {
		bucketTimes = append(bucketTimes, t)
	}
	sort.Slice(bucketTimes, func(i, j int) bool {
		return bucketTimes[i].Before(bucketTimes[j])
	})

	tempCounts := make([]models.TemperatureStatusCount, 0, len(buckets))
	for _, bucketTime := range bucketTimes {
		counts := buckets[bucketTime]
		tempCounts = append(tempCounts, models.TemperatureStatusCount{
			Timestamp:     bucketTime,
			ColdCount:     counts.cold,
			OkCount:       counts.ok,
			HotCount:      counts.hot,
			CriticalCount: counts.critical,
		})
	}

	return tempCounts
}

var _ telemetry.TelemetryDataStore = &TimescaleTelemetryStore{}

// TimescaleTelemetryStore implements TelemetryDataStore using TimescaleDB.
type TimescaleTelemetryStore struct {
	db      *sql.DB
	queries *sqlc.Queries
	config  Config
	logger  *slog.Logger
}

// NewTelemetryStore creates a new TimescaleDB telemetry store.
func NewTelemetryStore(db *sql.DB, config Config) (*TimescaleTelemetryStore, error) {
	if db == nil {
		return nil, fmt.Errorf("database connection is required")
	}

	return &TimescaleTelemetryStore{
		db:      db,
		queries: sqlc.New(db),
		config:  config,
		logger:  slog.With("component", "timescale_telemetry_store"),
	}, nil
}

// StoreDeviceMetrics stores device metrics in TimescaleDB.
// Measurement inserts are atomic. Recoverable errors in optional freshness
// tracking are isolated by a savepoint; final commit failures roll back both.
func (s *TimescaleTelemetryStore) StoreDeviceMetrics(ctx context.Context, data ...modelsV2.DeviceMetrics) error {
	if len(data) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, s.config.WriteTimeout)
	defer cancel()

	//nolint:forbidigo // The caller isolates failed batches; helper retries would amplify transient failures.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && err != sql.ErrTxDone {
			s.logger.Warn("failed to rollback transaction", "error", err)
		}
	}()

	qtx := s.queries.WithTx(tx)

	// Leave time for the writer to isolate lock contention before WriteTimeout.
	lockTimeout := max(time.Millisecond, min(time.Second, s.config.WriteTimeout/4))
	if err := qtx.SetLocalTelemetryLockTimeout(ctx, lockTimeout.Milliseconds()); err != nil {
		return fmt.Errorf("failed to set telemetry lock timeout: %w", err)
	}

	if s.config.AsyncMetricCommit {
		if err := qtx.DisableSyncCommit(ctx); err != nil {
			return fmt.Errorf("failed to set async commit: %w", err)
		}
	}

	params := newDeviceMetricsBatchParams(len(data))
	for _, metrics := range data {
		if metrics.Container != nil {
			if err := storeContainerDeviceMetrics(ctx, qtx, metrics); err != nil {
				return err
			}
			continue
		}
		appendDeviceMetricsRow(&params, metrics)
	}

	if len(params.Times) > 0 {
		if err := qtx.InsertDeviceMetricsBatch(ctx, params); err != nil {
			return fmt.Errorf("failed to insert %d device metrics: %w", len(params.Times), err)
		}
	}
	if s.config.TrackTelemetryFreshness {
		if err := s.recoverableFreshnessWrite(ctx, qtx, data); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

func storeContainerDeviceMetrics(ctx context.Context, q *sqlc.Queries, metrics modelsV2.DeviceMetrics) error {
	if err := storeContainerInventory(ctx, q, metrics.DeviceIdentifier, metrics.Container); err != nil {
		return fmt.Errorf("store container inventory: %w", err)
	}
	if !metrics.Container.InventoryAccepted {
		return nil
	}
	if plant := metrics.Container.Plant; plant != nil {
		encoded, err := json.Marshal(plant)
		if err != nil {
			return fmt.Errorf("encode container plant: %w", err)
		}
		if err := q.InsertContainerPlantMetrics(ctx, sqlc.InsertContainerPlantMetricsParams{DeviceIdentifier: metrics.DeviceIdentifier, Time: plant.ObservedAt, Metrics: encoded}); err != nil {
			return fmt.Errorf("store container plant: %w", err)
		}
	}

	params := newDeviceMetricsBatchParams(1)
	appendDeviceMetricsRow(&params, metrics)
	if err := q.InsertDeviceMetricsBatch(ctx, params); err != nil {
		return fmt.Errorf("failed to insert metrics for device %s: %w", metrics.DeviceIdentifier, err)
	}
	return q.StampContainerSample(ctx, sqlc.StampContainerSampleParams{DeviceIdentifier: metrics.DeviceIdentifier, Time: metrics.Timestamp})
}

// GetLatestDeviceMetricsBatch retrieves the latest metrics for multiple devices.
func (s *TimescaleTelemetryStore) GetLatestDeviceMetricsBatch(ctx context.Context, deviceIDs []models.DeviceIdentifier) (map[models.DeviceIdentifier]modelsV2.DeviceMetrics, error) {
	ctx, cancel := context.WithTimeout(ctx, s.config.QueryTimeout)
	defer cancel()

	maxAge := time.Now().Add(-s.config.MaxAge)

	var rows []sqlc.DeviceMetric
	var err error

	if len(deviceIDs) == 0 {
		rows, err = s.queries.GetLatestAllDeviceMetrics(ctx, maxAge)
	} else {
		identifiers := make([]string, len(deviceIDs))
		for i, id := range deviceIDs {
			identifiers[i] = string(id)
		}
		rows, err = s.queries.GetLatestDeviceMetrics(ctx, sqlc.GetLatestDeviceMetricsParams{
			DeviceIdentifiers: identifiers,
			Time:              maxAge,
		})
	}

	if err != nil {
		return nil, fmt.Errorf("failed to query latest metrics: %w", err)
	}

	result := make(map[models.DeviceIdentifier]modelsV2.DeviceMetrics, len(rows))
	for _, row := range rows {
		metrics := sqlcMetricsToDeviceMetrics(row)
		result[models.DeviceIdentifier(metrics.DeviceIdentifier)] = metrics
	}

	return result, nil
}

// GetTimeSeriesTelemetry retrieves time series metrics for devices.
func (s *TimescaleTelemetryStore) GetTimeSeriesTelemetry(ctx context.Context, query models.TimeSeriesTelemetryQuery) ([]modelsV2.DeviceMetrics, error) {
	ctx, cancel := context.WithTimeout(ctx, s.config.QueryTimeout)
	defer cancel()

	endTime := time.Now()
	startTime := endTime.Add(-s.config.MaxAge)

	if query.TimeRange.StartTime != nil {
		startTime = *query.TimeRange.StartTime
	}
	if query.TimeRange.EndTime != nil {
		endTime = *query.TimeRange.EndTime
	}

	var rows []sqlc.DeviceMetric
	var err error

	maxRows := safeIntToInt32(s.config.MaxTimeSeriesRows)
	if maxRows <= 0 {
		maxRows = safeIntToInt32(DefaultConfig().MaxTimeSeriesRows)
	}

	if len(query.DeviceIDs) == 0 {
		rows, err = s.queries.GetAllDeviceMetricsTimeSeries(ctx, sqlc.GetAllDeviceMetricsTimeSeriesParams{
			Time:    startTime,
			Time_2:  endTime,
			MaxRows: maxRows,
		})
	} else {
		identifiers := make([]string, len(query.DeviceIDs))
		for i, id := range query.DeviceIDs {
			identifiers[i] = string(id)
		}
		rows, err = s.queries.GetDeviceMetricsTimeSeries(ctx, sqlc.GetDeviceMetricsTimeSeriesParams{
			DeviceIdentifiers: identifiers,
			Time:              startTime,
			Time_2:            endTime,
			MaxRows:           maxRows,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("failed to query time series: %w", err)
	}

	result := make([]modelsV2.DeviceMetrics, 0, len(rows))
	for _, row := range rows {
		result = append(result, sqlcMetricsToDeviceMetrics(row))
	}

	if query.Limit != nil && len(result) > *query.Limit {
		result = result[:*query.Limit]
	}

	return result, nil
}

// StreamTelemetryUpdates returns a channel that streams telemetry updates.
// Respects query.MeasurementTypes if specified, otherwise uses defaults.
func (s *TimescaleTelemetryStore) StreamTelemetryUpdates(ctx context.Context, query models.StreamQuery) (<-chan models.TelemetryUpdate, error) {
	updateChan := make(chan models.TelemetryUpdate, s.config.BufferSize)

	measurementTypes := query.MeasurementTypes
	if len(measurementTypes) == 0 {
		measurementTypes = modelsV2.DefaultMeasurementTypes
	}

	lastSeen := make(map[models.DeviceIdentifier]time.Time)

	go func() {
		defer close(updateChan)

		ticker := time.NewTicker(s.config.PollInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				metrics, err := s.GetLatestDeviceMetricsBatch(ctx, query.DeviceIDs)
				if err != nil {
					s.logger.Debug("telemetry stream query error", "error", err)
					errorMsg := fmt.Sprintf("query error: %v", err)
					select {
					case updateChan <- models.TelemetryUpdate{
						Type:      models.UpdateTypeError,
						Timestamp: time.Now(),
						Error:     &errorMsg,
					}:
					case <-ctx.Done():
						return
					default:
						s.logger.Warn("telemetry update channel full, dropping error update")
					}
					continue
				}

				for deviceID, m := range metrics {
					lastTime, exists := lastSeen[deviceID]

					if !exists || m.Timestamp.After(lastTime) {
						lastSeen[deviceID] = m.Timestamp

						for _, measurementType := range measurementTypes {
							value, _, ok := m.ExtractRawMeasurement(measurementType)
							if !ok {
								continue
							}

							update := models.TelemetryUpdate{
								Type:             models.UpdateTypeTelemetry,
								DeviceIdentifier: deviceID,
								Timestamp:        m.Timestamp,
								MeasurementName:  measurementType.String(),
								MeasurementValue: value,
							}

							select {
							case updateChan <- update:
							case <-ctx.Done():
								return
							default:
								s.logger.Warn("telemetry update channel full, dropping update", "device_id", deviceID)
							}
						}
					}
				}

				if query.IncludeHeartbeat {
					heartbeat := models.TelemetryUpdate{
						Type:      models.UpdateTypeHeartbeat,
						Timestamp: time.Now(),
					}
					select {
					case updateChan <- heartbeat:
					case <-ctx.Done():
						return
					default:
					}
				}
			}
		}
	}()

	return updateChan, nil
}

// GetCombinedMetrics retrieves aggregated metrics across devices.
// Routes queries to the appropriate data source based on time range:
// - Raw data (device_metrics) for queries <= 24h
// - Hourly aggregates (device_metrics_hourly) for queries 24h-10d
// - Daily aggregates (device_metrics_daily) for queries > 10d
func (s *TimescaleTelemetryStore) GetCombinedMetrics(ctx context.Context, query models.CombinedMetricsQuery) (models.CombinedMetric, error) {
	startTime, endTime := s.getTimeRange(query.TimeRange)
	if len(query.DeviceIDs) == 1 {
		container, err := s.queries.IsContainerMetricSelector(ctx, string(query.DeviceIDs[0]))
		if err != nil {
			return models.CombinedMetric{}, err
		}
		if container {
			return s.containerHistory(ctx, query, startTime, endTime)
		}
	}
	ds := selectDataSource(startTime, endTime, len(query.DeviceIDs))

	s.logger.Debug("selected data source for combined metrics",
		slog.String("source", ds.String()),
		slog.Time("start_time", startTime),
		slog.Time("end_time", endTime),
		slog.Int("device_count", len(query.DeviceIDs)))

	useDailyTemperature := time.Since(startTime) > deviceStatusHourlyReadWindow
	switch ds {
	case dataSourceRaw:
		return s.getCombinedMetricsFromRaw(ctx, query, startTime, endTime, useDailyTemperature)
	case dataSourceHourly:
		return s.getCombinedMetricsFromHourly(ctx, query, startTime, endTime, useDailyTemperature)
	case dataSourceDaily:
		return s.getCombinedMetricsFromDaily(ctx, query, startTime, endTime)
	}
	return s.getCombinedMetricsFromRaw(ctx, query, startTime, endTime, useDailyTemperature)
}

// getCombinedMetricsFromRaw queries raw device_metrics table (for short time ranges).
func (s *TimescaleTelemetryStore) getCombinedMetricsFromRaw(ctx context.Context, query models.CombinedMetricsQuery, startTime, endTime time.Time, useDailyTemperature bool) (models.CombinedMetric, error) {
	ctx, cancel := context.WithTimeout(ctx, s.config.QueryTimeout)
	defer cancel()

	if endTime.Before(startTime) {
		return models.CombinedMetric{}, fmt.Errorf("raw combined metrics end time must be after start time")
	}
	if endTime.Sub(startTime) > rawDataMaxDuration {
		return models.CombinedMetric{}, fmt.Errorf("raw combined metrics range exceeds %s", rawDataMaxDuration)
	}

	bucketDuration := rawMetricBucketDuration(query.SlideInterval, len(query.DeviceIDs) == 0)
	if rawMetricBucketCount(startTime, endTime, bucketDuration) > maxRawMetricBuckets {
		return models.CombinedMetric{}, fmt.Errorf("raw combined metrics bucket count exceeds %d", maxRawMetricBuckets)
	}
	var result models.CombinedMetric
	rawStart, rawEnd, hasCompleteBucket := completeRawBucketWindow(startTime, endTime, bucketDuration)
	if hasCompleteBucket {
		buckets, err := s.bucketAggregatesPreferRollup(ctx, query, rawStart, rawEnd, bucketDuration)
		if err != nil {
			return models.CombinedMetric{}, err
		}
		result = aggregateRawMetricBuckets(buckets, query.MeasurementTypes, query.AggregationTypes)
		if models.ShouldIncludeUptimeStatusCounts(query.MeasurementTypes) {
			result.UptimeStatusCounts = s.uptimeCountsForQuery(ctx, query, rawStart, rawEnd, bucketDuration, dataSourceRaw)
		}
	}
	if useDailyTemperature {
		result.TemperatureStatusCounts = s.getCompleteDailyTemperatureCounts(ctx, query, startTime, endTime)
	}

	return result, nil
}

// rawBucketAggregates runs the bucketed raw device_metrics query for the
// selector in the query and returns the rows ordered by bucket ascending.
func (s *TimescaleTelemetryStore) rawBucketAggregates(ctx context.Context, query models.CombinedMetricsQuery, startTime, endTime time.Time, bucketDuration time.Duration) ([]rawMetricBucket, error) {
	bucketSeconds := bucketDuration.Seconds()
	if len(query.DeviceIDs) == 0 {
		if query.OrganizationID != 0 {
			rows, err := s.queries.GetOrgDeviceMetricsRawBucketAggregates(ctx, sqlc.GetOrgDeviceMetricsRawBucketAggregatesParams{
				BucketSeconds: bucketSeconds,
				StartTime:     startTime,
				EndTime:       endTime,
				OrgID:         query.OrganizationID,
			})
			if err != nil {
				return nil, fmt.Errorf("failed to query org raw bucket aggregates: %w", err)
			}
			buckets := make([]rawMetricBucket, 0, len(rows))
			for _, row := range rows {
				buckets = append(buckets, rawMetricBucketFromOrgRaw(row))
			}
			return buckets, nil
		}

		rows, err := s.queries.GetAllDeviceMetricsRawBucketAggregates(ctx, sqlc.GetAllDeviceMetricsRawBucketAggregatesParams{
			BucketSeconds: bucketSeconds,
			StartTime:     startTime,
			EndTime:       endTime,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to query raw bucket aggregates: %w", err)
		}
		buckets := make([]rawMetricBucket, 0, len(rows))
		for _, row := range rows {
			buckets = append(buckets, rawMetricBucketFromAllDevices(row))
		}
		return buckets, nil
	}

	rows, err := s.queries.GetDeviceMetricsRawBucketAggregates(ctx, sqlc.GetDeviceMetricsRawBucketAggregatesParams{
		BucketSeconds:     bucketSeconds,
		DeviceIdentifiers: deviceIDsToStrings(query.DeviceIDs),
		StartTime:         startTime,
		EndTime:           endTime,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query raw bucket aggregates: %w", err)
	}
	buckets := make([]rawMetricBucket, 0, len(rows))
	for _, row := range rows {
		buckets = append(buckets, rawMetricBucketFromDevices(row))
	}
	return buckets, nil
}

// bucketAggregatesPreferRollup serves org-wide fleet requests from the 90s
// rollup where coverage exists and from raw telemetry elsewhere, including the
// newest buckets. Device-list and site-scoped queries stay raw because the
// rollup cannot enforce the service-resolved device predicate.
func (s *TimescaleTelemetryStore) bucketAggregatesPreferRollup(ctx context.Context, query models.CombinedMetricsQuery, startTime, endTime time.Time, bucketDuration time.Duration) ([]rawMetricBucket, error) {
	if !fleetMetricRollupEligible(query, startTime, endTime, bucketDuration) {
		return s.rawBucketAggregates(ctx, query, startTime, endTime, bucketDuration)
	}

	bodyStart, bodyEndExclusive, ok := fleetMetricRollupWindows(startTime, endTime)
	if !ok {
		return s.rawBucketAggregates(ctx, query, startTime, endTime, bucketDuration)
	}

	coverage, err := s.queries.GetFleetMetricRollupCoverage(ctx)
	if err != nil {
		s.logger.Warn("fleet metric rollup coverage lookup failed, falling back to raw",
			slog.Int64("org_id", query.OrganizationID),
			slog.Time("start_time", bodyStart),
			slog.Time("end_time", bodyEndExclusive),
			slog.String("error", err.Error()))
		return s.rawBucketAggregates(ctx, query, startTime, endTime, bucketDuration)
	}
	rollupStart, rollupEnd, ok := fleetMetricRollupCoveredWindow(bodyStart, bodyEndExclusive, coverage.EarliestBucket, coverage.LatestBucket)
	if !ok {
		s.logger.Warn("fleet metric rollup coverage does not overlap request, falling back to raw",
			slog.Int64("org_id", query.OrganizationID),
			slog.Bool("site_scoped", query.DeviceListFromSiteScope),
			slog.Time("start_time", bodyStart),
			slog.Time("end_time", bodyEndExclusive),
			slog.Time("coverage_earliest_bucket", coverage.EarliestBucket),
			slog.Time("coverage_latest_bucket", coverage.LatestBucket))
		return s.rawBucketAggregates(ctx, query, startTime, endTime, bucketDuration)
	}

	s.logger.Debug("selected fleet metric rollup coverage",
		slog.Int64("org_id", query.OrganizationID),
		slog.Time("start_time", startTime),
		slog.Time("end_time", endTime),
		slog.Time("rollup_start", rollupStart),
		slog.Time("rollup_end", rollupEnd))

	body, err := s.readFleetMetricRollupBuckets(ctx, query, rollupStart, rollupEnd)
	if err != nil {
		s.logger.Warn("fleet metric rollup read failed, falling back to raw",
			slog.Int64("org_id", query.OrganizationID),
			slog.Bool("site_scoped", query.DeviceListFromSiteScope),
			slog.Time("start_time", rollupStart),
			slog.Time("end_time", rollupEnd),
			slog.String("error", err.Error()))
		return s.rawBucketAggregates(ctx, query, startTime, endTime, bucketDuration)
	}

	var head []rawMetricBucket
	if rollupStart.After(startTime) {
		// Raw reads include their end; pgx truncates this to the preceding
		// microsecond so a sample at rollupStart belongs only to the rollup.
		head, err = s.rawBucketAggregates(ctx, query, startTime, rollupStart.Add(-time.Nanosecond), bucketDuration)
		if err != nil {
			return nil, err
		}
	}
	tail, err := s.rawBucketAggregates(ctx, query, rollupEnd, endTime, bucketDuration)
	if err != nil {
		return nil, err
	}
	return slices.Concat(head, body, tail), nil
}

func fleetMetricRollupEligible(query models.CombinedMetricsQuery, startTime, endTime time.Time, bucketDuration time.Duration) bool {
	if query.OrganizationID == 0 {
		return false
	}
	if bucketDuration != models.FleetMetricRollupBucketDuration {
		return false
	}
	if endTime.Sub(startTime) > fleetMetricRollupReadMaxDuration {
		return false
	}
	if query.DeviceListFromSiteScope {
		return false
	}
	return len(query.DeviceIDs) == 0
}

func fleetMetricRollupWindows(startTime, endTime time.Time) (bodyStart, bodyEndExclusive time.Time, ok bool) {
	lastBucketStart := models.TruncateToFleetRollupBucket(endTime)
	bodyEndExclusive = lastBucketStart.Add(-time.Duration(models.FleetMetricRollupRawTailBuckets-1) * models.FleetMetricRollupBucketDuration)
	if !bodyEndExclusive.After(startTime) {
		return time.Time{}, time.Time{}, false
	}
	return startTime, bodyEndExclusive, true
}

func fleetMetricRollupCoveredWindow(bodyStart, bodyEndExclusive, earliestBucket, latestBucket time.Time) (start, endExclusive time.Time, ok bool) {
	start, endExclusive = bodyStart, bodyEndExclusive
	if earliestBucket.After(start) {
		start = earliestBucket
	}
	if coverageEnd := latestBucket.Add(models.FleetMetricRollupBucketDuration); coverageEnd.Before(endExclusive) {
		endExclusive = coverageEnd
	}
	return start, endExclusive, endExclusive.After(start)
}

func (s *TimescaleTelemetryStore) readFleetMetricRollupBuckets(ctx context.Context, query models.CombinedMetricsQuery, startTime, endTime time.Time) ([]rawMetricBucket, error) {
	rows, err := s.queries.GetOrgFleetMetricRollups(ctx, sqlc.GetOrgFleetMetricRollupsParams{
		OrgID:     query.OrganizationID,
		StartTime: startTime,
		EndTime:   endTime,
	})
	if err != nil {
		return nil, fmt.Errorf("query org fleet metric rollups: %w", err)
	}
	buckets := make([]rawMetricBucket, 0, len(rows))
	for _, row := range rows {
		buckets = append(buckets, rawMetricBucketFromOrgRollup(row))
	}
	return buckets, nil
}

// getCombinedMetricsFromHourly queries device_metrics_hourly continuous aggregate.
func (s *TimescaleTelemetryStore) getCombinedMetricsFromHourly(ctx context.Context, query models.CombinedMetricsQuery, startTime, endTime time.Time, useDailyTemperature bool) (models.CombinedMetric, error) {
	ctx, cancel := context.WithTimeout(ctx, s.config.QueryTimeout)
	defer cancel()

	// Requests inside the raw window get their right edge served from raw
	// data because the CAGG materializes on a delay (see
	// hourlyRawTailCoverage). The body is normalized against the tail start
	// so body buckets end exactly where the tail begins. Longer ranges keep
	// the long-standing complete-bucket behavior with no tail.
	bodyWindowEnd := endTime
	var tailStart time.Time
	hasTail := endTime.After(startTime) && endTime.Sub(startTime) <= rawDataMaxDuration
	if hasTail {
		tailStart = endTime.Add(-hourlyRawTailCoverage).Truncate(time.Hour)
		if tailStart.Before(startTime) {
			tailStart = startTime
		}
		bodyWindowEnd = tailStart
	}

	var result models.CombinedMetric
	bodyStart, bodyEnd, hasCompleteBucket := normalizeCompleteBucketRange(startTime, bodyWindowEnd, hourlyBucketDuration)
	if hasCompleteBucket {
		rows, err := s.hourlyMetricRows(ctx, query, bodyStart, bodyEnd)
		if err != nil {
			return models.CombinedMetric{}, err
		}

		if len(rows) > 0 {
			result.Metrics = s.aggregateHourlyRows(rows, query.MeasurementTypes, query.AggregationTypes)
		}
		if !useDailyTemperature {
			result.TemperatureStatusCounts = s.getTemperatureCountsFromHourlyAggregates(ctx, query.OrganizationID, query.DeviceIDs, bodyStart, bodyEnd)
		}
	}

	if hasTail {
		if err := s.appendHourlyRawTail(ctx, query, &result, tailStart, endTime); err != nil {
			return models.CombinedMetric{}, err
		}
	}

	if useDailyTemperature {
		result.TemperatureStatusCounts = s.getCompleteDailyTemperatureCounts(ctx, query, startTime, endTime)
	}

	// Uptime is computed independently of the metric body: a lagging CAGG can
	// leave the body empty while the raw tail still returns recent metrics.
	// It has its own rollup and raw tail merge, so tail-enabled requests pass
	// the true request end and the uptime series covers the same right edge
	// as the metric series.
	if models.ShouldIncludeUptimeStatusCounts(query.MeasurementTypes) {
		uptimeEnd := endTime.Add(-hourlyBucketDuration)
		if hasTail {
			uptimeEnd = endTime
		}
		result.UptimeStatusCounts = s.uptimeCountsForQuery(ctx, query, startTime, uptimeEnd, hourlyBucketDuration, dataSourceHourly)
	}

	return result, nil
}

// hourlyMetricRows reads device_metrics_hourly buckets in [startTime,
// endTime] for the selector in the query.
func (s *TimescaleTelemetryStore) hourlyMetricRows(ctx context.Context, query models.CombinedMetricsQuery, startTime, endTime time.Time) ([]sqlc.DeviceMetricsHourly, error) {
	var rows []sqlc.DeviceMetricsHourly
	var err error
	if len(query.DeviceIDs) == 0 {
		if query.OrganizationID != 0 {
			rows, err = s.queries.GetOrgDeviceMetricsHourlyAggregates(ctx, sqlc.GetOrgDeviceMetricsHourlyAggregatesParams{
				OrgID:     query.OrganizationID,
				StartTime: startTime,
				EndTime:   endTime,
			})
		} else {
			rows, err = s.queries.GetAllDeviceMetricsHourlyAggregates(ctx, sqlc.GetAllDeviceMetricsHourlyAggregatesParams{
				Bucket:   startTime,
				Bucket_2: endTime,
			})
		}
	} else {
		rows, err = s.queries.GetDeviceMetricsHourlyAggregates(ctx, sqlc.GetDeviceMetricsHourlyAggregatesParams{
			DeviceIdentifiers: deviceIDsToStrings(query.DeviceIDs),
			Bucket:            startTime,
			Bucket_2:          endTime,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("failed to query hourly aggregates: %w", err)
	}
	return rows, nil
}

// appendHourlyRawTail merges raw-granularity buckets over [tailStart, endTime]
// onto the hourly aggregate body. The tail spans at most hourlyRawTailCoverage
// plus one hour of alignment slack, so it is bounded by construction and skips
// the maxRawMetricBuckets check. UptimeStatusCounts stay untouched:
// uptimeCountsForQuery does its own raw tail merge. Tail failures propagate:
// the tail covers hours the materialized-only CAGG may not carry yet, so a
// body-only success would present incomplete recent data as fresh.
func (s *TimescaleTelemetryStore) appendHourlyRawTail(ctx context.Context, query models.CombinedMetricsQuery, body *models.CombinedMetric, tailStart, endTime time.Time) error {
	bucketDuration := rawMetricBucketDuration(query.SlideInterval, len(query.DeviceIDs) == 0)
	// Buckets wider than an hour get time_bucket grid labels that can precede
	// the hour-truncated tailStart, colliding with or preceding the hourly
	// body labels. Cap at the body granularity so OpenTime stays ascending
	// across the seam.
	if bucketDuration > hourlyBucketDuration {
		bucketDuration = hourlyBucketDuration
	}
	// Drop the in-progress final bucket (keep the seam start so the tail
	// stays contiguous with the body): a partial bucket undercounts the fleet
	// and rewrites itself on the next poll.
	_, alignedEnd, hasCompleteBucket := completeRawBucketWindow(tailStart, endTime, bucketDuration)
	if !hasCompleteBucket {
		return nil
	}
	buckets, err := s.bucketAggregatesPreferRollup(ctx, query, tailStart, alignedEnd, bucketDuration)
	if err != nil {
		return fmt.Errorf("failed to query raw tail for hourly combined metrics: %w", err)
	}

	tail := aggregateRawMetricBuckets(buckets, query.MeasurementTypes, query.AggregationTypes)
	// Body buckets end at tailStart while tail buckets start at it, and both
	// sides are bucket-ascending, so appending keeps the response ordered by
	// OpenTime.
	body.Metrics = append(body.Metrics, tail.Metrics...)
	body.TemperatureStatusCounts = append(body.TemperatureStatusCounts, tail.TemperatureStatusCounts...)
	return nil
}

// getCombinedMetricsFromDaily queries the device_metrics_daily continuous
// aggregate. The summary worker materializes daily buckets on a delay (see
// dailyTailCoverage), so buckets from the tail start on are served from the
// hourly aggregate and its raw tail instead. The tail start depends on wall
// time because the delay does; requests that end before it keep the
// daily-only shape. The body is normalized against the tail start so body
// buckets end exactly where the tail begins.
func (s *TimescaleTelemetryStore) getCombinedMetricsFromDaily(ctx context.Context, query models.CombinedMetricsQuery, startTime, endTime time.Time) (models.CombinedMetric, error) {
	ctx, cancel := context.WithTimeout(ctx, s.config.QueryTimeout)
	defer cancel()

	bodyWindowEnd := endTime
	tailStart := time.Now().Add(-dailyTailCoverage).Truncate(dailyBucketDuration)
	if tailStart.Before(startTime) {
		tailStart = startTime
	}
	hasTail := tailStart.Before(endTime)
	if hasTail {
		bodyWindowEnd = tailStart
	}

	var result models.CombinedMetric
	bodyStart, bodyEnd, hasCompleteBucket := normalizeCompleteBucketRange(startTime, bodyWindowEnd, dailyBucketDuration)
	if hasCompleteBucket {
		var rows []sqlc.DeviceMetricsDaily
		var err error

		if len(query.DeviceIDs) == 0 {
			if query.OrganizationID != 0 {
				rows, err = s.queries.GetOrgDeviceMetricsDailyAggregates(ctx, sqlc.GetOrgDeviceMetricsDailyAggregatesParams{
					OrgID:     query.OrganizationID,
					StartTime: bodyStart,
					EndTime:   bodyEnd,
				})
			} else {
				rows, err = s.queries.GetAllDeviceMetricsDailyAggregates(ctx, sqlc.GetAllDeviceMetricsDailyAggregatesParams{
					Bucket:   bodyStart,
					Bucket_2: bodyEnd,
				})
			}
		} else {
			identifiers := deviceIDsToStrings(query.DeviceIDs)
			rows, err = s.queries.GetDeviceMetricsDailyAggregates(ctx, sqlc.GetDeviceMetricsDailyAggregatesParams{
				DeviceIdentifiers: identifiers,
				Bucket:            bodyStart,
				Bucket_2:          bodyEnd,
			})
		}

		if err != nil {
			return models.CombinedMetric{}, fmt.Errorf("failed to query daily aggregates: %w", err)
		}

		if len(rows) > 0 {
			result.Metrics = s.aggregateDailyRows(rows, query.MeasurementTypes, query.AggregationTypes)
		}
		result.TemperatureStatusCounts = s.getTemperatureCountsFromDailyAggregates(ctx, query.OrganizationID, query.DeviceIDs, bodyStart, bodyEnd)
	}

	if hasTail {
		if err := s.appendDailyTail(ctx, query, &result, tailStart, endTime); err != nil {
			return models.CombinedMetric{}, err
		}
	}

	// Uptime reads its own rollups, which do not share the metric tail
	// boundary, so it keeps the complete-bucket range of the whole request.
	if models.ShouldIncludeUptimeStatusCounts(query.MeasurementTypes) {
		if uptimeStart, uptimeEnd, ok := normalizeCompleteBucketRange(startTime, endTime, dailyBucketDuration); ok {
			result.UptimeStatusCounts = s.uptimeCountsForQuery(ctx, query, uptimeStart, uptimeEnd, dailyBucketDuration, dataSourceDaily)
		}
	}

	return result, nil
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
// row is split, and capped at the daily body width.
func dailyTailBucketDuration(slideInterval *time.Duration) time.Duration {
	if slideInterval == nil || *slideInterval <= hourlyBucketDuration {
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

// uptimeCountsForQuery returns nil when OrganizationID is unset so callers
// without session context can't leak another org's counts. Callers pass the
// same start/end used for the surrounding metric query so uptime bars line up
// with metric bars (notably: hourly/daily callers pass a range normalized to
// complete buckets, not the raw request range).
func (s *TimescaleTelemetryStore) uptimeCountsForQuery(ctx context.Context, query models.CombinedMetricsQuery, startTime, endTime time.Time, bucketDuration time.Duration, ds dataSource) []models.UptimeStatusCount {
	if query.OrganizationID == 0 {
		return nil
	}

	bucketDuration = normalizedUptimeBucketDuration(bucketDuration)
	var rollupCounts []models.UptimeStatusCount

	// Use one resolution across the range when minute rollups may have expired.
	if ds == dataSourceRaw && startTime.Before(time.Now().Add(-minuteUptimeRetention)) {
		hourlyStart, hourlyEnd, ok := completeRawBucketWindow(startTime, endTime, hourlyBucketDuration)
		if ok {
			rollupCounts = s.getUptimeStatusCountsFromDeviceRollups(ctx, query.OrganizationID, query.DeviceIDs, hourlyStart, hourlyEnd, hourlyBucketDuration, dataSourceHourly)
			if len(rollupCounts) > 0 {
				startTime, endTime = hourlyStart, hourlyEnd
				bucketDuration = hourlyBucketDuration
			}
		}
	}
	if len(rollupCounts) == 0 {
		rollupCounts = s.getUptimeStatusCountsFromDeviceRollups(ctx, query.OrganizationID, query.DeviceIDs, startTime, endTime, bucketDuration, ds)
	}
	complete, rawTailStart, canMergeTail := uptimeRollupCoverage(rollupCounts, startTime, endTime, bucketDuration)
	if complete {
		return rollupCounts
	}
	rawStart := startTime
	if canMergeTail {
		rawStart = rawTailStart
	}
	if rawUptimeFallbackTooLarge(len(query.DeviceIDs), rawStart, endTime) {
		s.logger.Warn("uptime rollup coverage gap exceeds raw fallback budget, returning partial rollup counts",
			slog.Int64("org_id", query.OrganizationID),
			slog.Int("device_count", len(query.DeviceIDs)),
			slog.Time("start_time", rawStart),
			slog.Time("end_time", endTime),
			slog.Int("rollup_bucket_count", len(rollupCounts)))
		return rollupCounts
	}
	rawCounts := s.getUptimeStatusCountsFromSnapshots(ctx, query.OrganizationID, query.DeviceIDs, rawStart, endTime, bucketDuration)
	if canMergeTail {
		if len(rawCounts) == 0 {
			return rollupCounts
		}
		return mergeUptimeStatusCounts(rollupCounts, rawCounts)
	}
	return rawCounts
}

// getTimeRange extracts start and end times from the query, using defaults if not set.
func (s *TimescaleTelemetryStore) getTimeRange(tr models.TimeRange) (time.Time, time.Time) {
	endTime := time.Now()
	startTime := endTime.Add(-s.config.MaxAge)

	if tr.StartTime != nil {
		startTime = *tr.StartTime
	}
	if tr.EndTime != nil {
		endTime = *tr.EndTime
	}
	return startTime, endTime
}

// deviceIDsToStrings converts device identifiers to strings.
func deviceIDsToStrings(ids []models.DeviceIdentifier) []string {
	result := make([]string, len(ids))
	for i, id := range ids {
		result[i] = string(id)
	}
	return result
}

// Use complete UTC days across the range when hourly status may have expired.
func (s *TimescaleTelemetryStore) getCompleteDailyTemperatureCounts(
	ctx context.Context,
	query models.CombinedMetricsQuery,
	startTime, endTime time.Time,
) []models.TemperatureStatusCount {
	startTime, endTime, ok := normalizeCompleteBucketRange(startTime, endTime, dailyBucketDuration)
	if !ok {
		return nil
	}
	return s.getTemperatureCountsFromDailyAggregates(ctx, query.OrganizationID, query.DeviceIDs, startTime, endTime)
}

func (s *TimescaleTelemetryStore) getTemperatureCountsFromHourlyAggregates(
	ctx context.Context,
	orgID int64,
	deviceIDs []models.DeviceIdentifier,
	startTime, endTime time.Time,
) []models.TemperatureStatusCount {
	rows, err := s.hourlyStatusRows(ctx, orgID, deviceIDs, startTime, endTime)
	if err != nil {
		s.logger.Error("failed to query hourly status aggregates", slog.String("error", err.Error()))
		return nil
	}

	statusRows := make([]statusData, len(rows))
	for i, row := range rows {
		statusRows[i] = extractStatusDataHourly(row)
	}
	return aggregateStatusRows(statusRows)
}

// hourlyStatusRows reads device_status_hourly buckets in [startTime, endTime]
// for the selector.
func (s *TimescaleTelemetryStore) hourlyStatusRows(
	ctx context.Context,
	orgID int64,
	deviceIDs []models.DeviceIdentifier,
	startTime, endTime time.Time,
) ([]sqlc.DeviceStatusHourly, error) {
	if len(deviceIDs) == 0 {
		if orgID != 0 {
			return s.queries.GetOrgDeviceStatusHourlyAggregates(ctx, sqlc.GetOrgDeviceStatusHourlyAggregatesParams{
				OrgID:     orgID,
				StartTime: startTime,
				EndTime:   endTime,
			})
		}
		return s.queries.GetAllDeviceStatusHourlyAggregates(ctx, sqlc.GetAllDeviceStatusHourlyAggregatesParams{
			Bucket:   startTime,
			Bucket_2: endTime,
		})
	}
	return s.queries.GetDeviceStatusHourlyAggregates(ctx, sqlc.GetDeviceStatusHourlyAggregatesParams{
		DeviceIdentifiers: deviceIDsToStrings(deviceIDs),
		Bucket:            startTime,
		Bucket_2:          endTime,
	})
}

func (s *TimescaleTelemetryStore) getTemperatureCountsFromDailyAggregates(
	ctx context.Context,
	orgID int64,
	deviceIDs []models.DeviceIdentifier,
	startTime, endTime time.Time,
) []models.TemperatureStatusCount {
	var rows []sqlc.DeviceStatusDaily
	var err error

	if len(deviceIDs) == 0 {
		if orgID != 0 {
			rows, err = s.queries.GetOrgDeviceStatusDailyAggregates(ctx, sqlc.GetOrgDeviceStatusDailyAggregatesParams{
				OrgID:     orgID,
				StartTime: startTime,
				EndTime:   endTime,
			})
		} else {
			rows, err = s.queries.GetAllDeviceStatusDailyAggregates(ctx, sqlc.GetAllDeviceStatusDailyAggregatesParams{
				Bucket:   startTime,
				Bucket_2: endTime,
			})
		}
	} else {
		identifiers := deviceIDsToStrings(deviceIDs)
		rows, err = s.queries.GetDeviceStatusDailyAggregates(ctx, sqlc.GetDeviceStatusDailyAggregatesParams{
			DeviceIdentifiers: identifiers,
			Bucket:            startTime,
			Bucket_2:          endTime,
		})
	}

	if err != nil {
		s.logger.Error("failed to query daily status aggregates", slog.String("error", err.Error()))
		return nil
	}

	statusRows := make([]statusData, len(rows))
	for i, row := range rows {
		statusRows[i] = extractStatusDataDaily(row)
	}
	return aggregateStatusRows(statusRows)
}

// aggregateHourlyRows aggregates hourly data rows into metrics.
func (s *TimescaleTelemetryStore) aggregateHourlyRows(
	rows []sqlc.DeviceMetricsHourly,
	measurementTypes []models.MeasurementType,
	aggregationTypes []models.AggregationType,
) []models.Metric {
	if len(measurementTypes) == 0 {
		measurementTypes = modelsV2.DefaultMeasurementTypes
	}
	if len(aggregationTypes) == 0 {
		aggregationTypes = []models.AggregationType{models.AggregationTypeAverage}
	}

	// Group by bucket time
	buckets := make(map[time.Time][]sqlc.DeviceMetricsHourly)
	for _, row := range rows {
		buckets[row.Bucket] = append(buckets[row.Bucket], row)
	}

	bucketTimes := make([]time.Time, 0, len(buckets))
	for t := range buckets {
		bucketTimes = append(bucketTimes, t)
	}
	sort.Slice(bucketTimes, func(i, j int) bool {
		return bucketTimes[i].Before(bucketTimes[j])
	})

	var allMetrics []models.Metric

	for _, bucketTime := range bucketTimes {
		bucketData := buckets[bucketTime]

		for _, measurementType := range measurementTypes {
			aggregatedValues, metricDeviceCount := s.aggregateHourlyBucket(bucketData, measurementType, aggregationTypes)
			if len(aggregatedValues) == 0 {
				continue
			}

			allMetrics = append(allMetrics, models.Metric{
				MeasurementType:  measurementType,
				AggregatedValues: aggregatedValues,
				OpenTime:         bucketTime,
				DeviceCount:      safeIntToInt32(metricDeviceCount),
			})
		}
	}

	return allMetrics
}

// aggregateHourlyBucket aggregates values from hourly rows for a single bucket.
// For non-cumulative metrics (temperature, efficiency, fan speed), averages are
// weighted by data_points so devices with more readings have proportionally more
// influence. Cumulative metrics (hashrate, power, current) sum per-device averages
// for fleet totals, unweighted.
func (s *TimescaleTelemetryStore) aggregateHourlyBucket(
	rows []sqlc.DeviceMetricsHourly,
	measurementType models.MeasurementType,
	aggregationTypes []models.AggregationType,
) ([]models.AggregatedValue, int) {
	isCumulative := isCumulativeMetric(measurementType)

	var avgSum float64
	var weightedSum float64
	var totalDataPoints int64
	var deviceCount int
	var realMinMaxCount int
	minOfMins := math.MaxFloat64
	maxOfMaxes := -math.MaxFloat64
	var cumulativeMinSum, cumulativeMaxSum float64

	for _, row := range rows {
		avg, minVal, maxVal, hasRealMinMax, ok := extractHourlyValues(row, measurementType)
		if !ok {
			continue
		}
		avgSum += avg
		weightedSum += avg * float64(row.DataPoints)
		totalDataPoints += row.DataPoints
		deviceCount++
		if hasRealMinMax {
			realMinMaxCount++
			if minVal < minOfMins {
				minOfMins = minVal
			}
			if maxVal > maxOfMaxes {
				maxOfMaxes = maxVal
			}
			cumulativeMinSum += minVal
			cumulativeMaxSum += maxVal
		}
	}

	if deviceCount == 0 {
		return nil, 0
	}

	// Emit MIN/MAX only when every contributing device had real min/max in the view —
	// otherwise a partial fleet sum (cumulative) or a biased extremum (non-cumulative)
	// would silently replace real data with a fabricated number.
	canEmitMinMax := realMinMaxCount == deviceCount && realMinMaxCount > 0

	var result []models.AggregatedValue
	for _, aggType := range aggregationTypes {
		var value float64
		switch aggType {
		case models.AggregationTypeAverage:
			if isCumulative {
				value = avgSum
			} else if totalDataPoints > 0 {
				value = weightedSum / float64(totalDataPoints)
			} else {
				value = avgSum / float64(deviceCount)
			}
		case models.AggregationTypeMin:
			if !canEmitMinMax {
				continue
			}
			if isCumulative {
				value = cumulativeMinSum
			} else {
				value = minOfMins
			}
		case models.AggregationTypeMax:
			if !canEmitMinMax {
				continue
			}
			if isCumulative {
				value = cumulativeMaxSum
			} else {
				value = maxOfMaxes
			}
		case models.AggregationTypeSum:
			value = avgSum
		case models.AggregationTypeCount:
			value = float64(deviceCount)
		case models.AggregationTypeUnknown, models.AggregationTypeTotal, models.AggregationTypeMeanChange:
			continue
		}
		result = append(result, models.AggregatedValue{
			Type:  aggType,
			Value: value,
		})
	}

	return result, deviceCount
}

// extractHourlyValues extracts avg, min, max values from an hourly row for a measurement type.
// hasRealMinMax reports whether the row's backing continuous aggregate stores true min/max for
// this measurement — when false, only avg is meaningful and min/max must be ignored.
func extractHourlyValues(row sqlc.DeviceMetricsHourly, mt models.MeasurementType) (avg, minVal, maxVal float64, hasRealMinMax, ok bool) {
	switch mt {
	case models.MeasurementTypeHashrate:
		if row.MaxHashRate.Valid && row.MinHashRate.Valid {
			return row.AvgHashRate, row.MinHashRate.Float64, row.MaxHashRate.Float64, true, true
		}
		return row.AvgHashRate, 0, 0, false, row.AvgHashRate > 0
	case models.MeasurementTypeTemperature:
		if row.MaxTemp.Valid && row.MinTemp.Valid {
			return row.AvgTemp, row.MinTemp.Float64, row.MaxTemp.Float64, true, true
		}
		return row.AvgTemp, 0, 0, false, row.AvgTemp > 0
	case models.MeasurementTypePower:
		return row.AvgPower, 0, 0, false, row.AvgPower > 0
	case models.MeasurementTypeEfficiency:
		return row.AvgEfficiency, 0, 0, false, row.AvgEfficiency > 0
	case models.MeasurementTypeFanSpeed:
		return row.AvgFanRpm, 0, 0, false, row.AvgFanRpm > 0
	case models.MeasurementTypeUnknown,
		models.MeasurementTypeVoltage,
		models.MeasurementTypeCurrent,
		models.MeasurementTypeUptime,
		models.MeasurementTypeErrorRate:
		return 0, 0, 0, false, false
	}
	return 0, 0, 0, false, false
}

// aggregateDailyRows aggregates daily data rows into metrics.
func (s *TimescaleTelemetryStore) aggregateDailyRows(
	rows []sqlc.DeviceMetricsDaily,
	measurementTypes []models.MeasurementType,
	aggregationTypes []models.AggregationType,
) []models.Metric {
	if len(measurementTypes) == 0 {
		measurementTypes = modelsV2.DefaultMeasurementTypes
	}
	if len(aggregationTypes) == 0 {
		aggregationTypes = []models.AggregationType{models.AggregationTypeAverage}
	}

	// Group by bucket time
	buckets := make(map[time.Time][]sqlc.DeviceMetricsDaily)
	for _, row := range rows {
		buckets[row.Bucket] = append(buckets[row.Bucket], row)
	}

	bucketTimes := make([]time.Time, 0, len(buckets))
	for t := range buckets {
		bucketTimes = append(bucketTimes, t)
	}
	sort.Slice(bucketTimes, func(i, j int) bool {
		return bucketTimes[i].Before(bucketTimes[j])
	})

	var allMetrics []models.Metric

	for _, bucketTime := range bucketTimes {
		bucketData := buckets[bucketTime]

		for _, measurementType := range measurementTypes {
			aggregatedValues, metricDeviceCount := s.aggregateDailyBucket(bucketData, measurementType, aggregationTypes)
			if len(aggregatedValues) == 0 {
				continue
			}

			allMetrics = append(allMetrics, models.Metric{
				MeasurementType:  measurementType,
				AggregatedValues: aggregatedValues,
				OpenTime:         bucketTime,
				DeviceCount:      safeIntToInt32(metricDeviceCount),
			})
		}
	}

	return allMetrics
}

// aggregateDailyBucket aggregates values from daily rows for a single bucket.
// For non-cumulative metrics (temperature, efficiency), averages are weighted by
// data_points so devices with more readings have proportionally more influence.
// Cumulative metrics (hashrate, power, current) sum per-device averages for fleet
// totals, unweighted.
func (s *TimescaleTelemetryStore) aggregateDailyBucket(
	rows []sqlc.DeviceMetricsDaily,
	measurementType models.MeasurementType,
	aggregationTypes []models.AggregationType,
) ([]models.AggregatedValue, int) {
	isCumulative := isCumulativeMetric(measurementType)

	var avgSum float64
	var weightedSum float64
	var totalDataPoints int64
	var deviceCount int
	var realMinMaxCount int
	minOfMins := math.MaxFloat64
	maxOfMaxes := -math.MaxFloat64
	var cumulativeMinSum, cumulativeMaxSum float64

	for _, row := range rows {
		avg, minVal, maxVal, hasRealMinMax, ok := extractDailyValues(row, measurementType)
		if !ok {
			continue
		}
		avgSum += avg
		weightedSum += avg * float64(row.DataPoints)
		totalDataPoints += row.DataPoints
		deviceCount++
		if hasRealMinMax {
			realMinMaxCount++
			if minVal < minOfMins {
				minOfMins = minVal
			}
			if maxVal > maxOfMaxes {
				maxOfMaxes = maxVal
			}
			cumulativeMinSum += minVal
			cumulativeMaxSum += maxVal
		}
	}

	if deviceCount == 0 {
		return nil, 0
	}

	canEmitMinMax := realMinMaxCount == deviceCount && realMinMaxCount > 0

	var result []models.AggregatedValue
	for _, aggType := range aggregationTypes {
		var value float64
		switch aggType {
		case models.AggregationTypeAverage:
			if isCumulative {
				value = avgSum
			} else if totalDataPoints > 0 {
				value = weightedSum / float64(totalDataPoints)
			} else {
				value = avgSum / float64(deviceCount)
			}
		case models.AggregationTypeMin:
			if !canEmitMinMax {
				continue
			}
			if isCumulative {
				value = cumulativeMinSum
			} else {
				value = minOfMins
			}
		case models.AggregationTypeMax:
			if !canEmitMinMax {
				continue
			}
			if isCumulative {
				value = cumulativeMaxSum
			} else {
				value = maxOfMaxes
			}
		case models.AggregationTypeSum:
			value = avgSum
		case models.AggregationTypeCount:
			value = float64(deviceCount)
		case models.AggregationTypeUnknown, models.AggregationTypeTotal, models.AggregationTypeMeanChange:
			continue
		}
		result = append(result, models.AggregatedValue{
			Type:  aggType,
			Value: value,
		})
	}

	return result, deviceCount
}

// extractDailyValues extracts avg, min, max values from a daily row for a measurement type.
// hasRealMinMax reports whether the row's backing continuous aggregate stores true min/max for
// this measurement — when false, only avg is meaningful and min/max must be ignored.
func extractDailyValues(row sqlc.DeviceMetricsDaily, mt models.MeasurementType) (avg, minVal, maxVal float64, hasRealMinMax, ok bool) {
	switch mt {
	case models.MeasurementTypeHashrate:
		if row.MaxHashRate.Valid && row.MinHashRate.Valid {
			return row.AvgHashRate, row.MinHashRate.Float64, row.MaxHashRate.Float64, true, true
		}
		return row.AvgHashRate, 0, 0, false, row.AvgHashRate > 0
	case models.MeasurementTypeTemperature:
		if row.MaxTemp.Valid && row.MinTemp.Valid {
			return row.AvgTemp, row.MinTemp.Float64, row.MaxTemp.Float64, true, true
		}
		return row.AvgTemp, 0, 0, false, row.AvgTemp > 0
	case models.MeasurementTypePower:
		return row.AvgPower, 0, 0, false, row.AvgPower > 0
	case models.MeasurementTypeEfficiency:
		return row.AvgEfficiency, 0, 0, false, row.AvgEfficiency > 0
	case models.MeasurementTypeFanSpeed,
		models.MeasurementTypeUnknown,
		models.MeasurementTypeVoltage,
		models.MeasurementTypeCurrent,
		models.MeasurementTypeUptime,
		models.MeasurementTypeErrorRate:
		return 0, 0, 0, false, false
	}
	return 0, 0, 0, false, false
}

type rawMetricBucket struct {
	bucket                time.Time
	avgHashRate           float64
	minHashRate           float64
	maxHashRate           float64
	latestHashRate        float64
	hashRateDeviceCount   int64
	avgTemp               float64
	minTemp               float64
	maxTemp               float64
	sumTemp               float64
	tempPoints            int64
	tempDeviceCount       int64
	tempColdCount         int32
	tempOkCount           int32
	tempHotCount          int32
	tempCriticalCount     int32
	avgFanRpm             float64
	minFanRpm             float64
	maxFanRpm             float64
	sumFanRpm             float64
	fanRpmPoints          int64
	fanRpmDeviceCount     int64
	avgPower              float64
	minPower              float64
	maxPower              float64
	latestPower           float64
	powerDeviceCount      int64
	avgEfficiency         float64
	minEfficiency         float64
	maxEfficiency         float64
	sumEfficiency         float64
	efficiencyPoints      int64
	efficiencyDeviceCount int64
}

func rawMetricBucketFromAllDevices(row sqlc.GetAllDeviceMetricsRawBucketAggregatesRow) rawMetricBucket {
	return rawMetricBucket{
		bucket:                row.Bucket,
		avgHashRate:           row.AvgHashRate,
		minHashRate:           row.MinHashRate,
		maxHashRate:           row.MaxHashRate,
		latestHashRate:        row.LatestHashRate,
		hashRateDeviceCount:   row.HashRateDeviceCount,
		avgTemp:               row.AvgTemp,
		minTemp:               row.MinTemp,
		maxTemp:               row.MaxTemp,
		sumTemp:               row.SumTemp,
		tempPoints:            row.TempPoints,
		tempDeviceCount:       row.TempDeviceCount,
		tempColdCount:         row.TempColdCount,
		tempOkCount:           row.TempOkCount,
		tempHotCount:          row.TempHotCount,
		tempCriticalCount:     row.TempCriticalCount,
		avgFanRpm:             row.AvgFanRpm,
		minFanRpm:             row.MinFanRpm,
		maxFanRpm:             row.MaxFanRpm,
		sumFanRpm:             row.SumFanRpm,
		fanRpmPoints:          row.FanRpmPoints,
		fanRpmDeviceCount:     row.FanRpmDeviceCount,
		avgPower:              row.AvgPower,
		minPower:              row.MinPower,
		maxPower:              row.MaxPower,
		latestPower:           row.LatestPower,
		powerDeviceCount:      row.PowerDeviceCount,
		avgEfficiency:         row.AvgEfficiency,
		minEfficiency:         row.MinEfficiency,
		maxEfficiency:         row.MaxEfficiency,
		sumEfficiency:         row.SumEfficiency,
		efficiencyPoints:      row.EfficiencyPoints,
		efficiencyDeviceCount: row.EfficiencyDeviceCount,
	}
}

func rawMetricBucketFromOrgRaw(row sqlc.GetOrgDeviceMetricsRawBucketAggregatesRow) rawMetricBucket {
	return rawMetricBucket{
		bucket:                row.Bucket,
		avgHashRate:           row.AvgHashRate,
		minHashRate:           row.MinHashRate,
		maxHashRate:           row.MaxHashRate,
		latestHashRate:        row.LatestHashRate,
		hashRateDeviceCount:   row.HashRateDeviceCount,
		avgTemp:               row.AvgTemp,
		minTemp:               row.MinTemp,
		maxTemp:               row.MaxTemp,
		sumTemp:               row.SumTemp,
		tempPoints:            row.TempPoints,
		tempDeviceCount:       row.TempDeviceCount,
		tempColdCount:         row.TempColdCount,
		tempOkCount:           row.TempOkCount,
		tempHotCount:          row.TempHotCount,
		tempCriticalCount:     row.TempCriticalCount,
		avgFanRpm:             row.AvgFanRpm,
		minFanRpm:             row.MinFanRpm,
		maxFanRpm:             row.MaxFanRpm,
		sumFanRpm:             row.SumFanRpm,
		fanRpmPoints:          row.FanRpmPoints,
		fanRpmDeviceCount:     row.FanRpmDeviceCount,
		avgPower:              row.AvgPower,
		minPower:              row.MinPower,
		maxPower:              row.MaxPower,
		latestPower:           row.LatestPower,
		powerDeviceCount:      row.PowerDeviceCount,
		avgEfficiency:         row.AvgEfficiency,
		minEfficiency:         row.MinEfficiency,
		maxEfficiency:         row.MaxEfficiency,
		sumEfficiency:         row.SumEfficiency,
		efficiencyPoints:      row.EfficiencyPoints,
		efficiencyDeviceCount: row.EfficiencyDeviceCount,
	}
}

func rawMetricBucketFromDevices(row sqlc.GetDeviceMetricsRawBucketAggregatesRow) rawMetricBucket {
	return rawMetricBucket{
		bucket:                row.Bucket,
		avgHashRate:           row.AvgHashRate,
		minHashRate:           row.MinHashRate,
		maxHashRate:           row.MaxHashRate,
		latestHashRate:        row.LatestHashRate,
		hashRateDeviceCount:   row.HashRateDeviceCount,
		avgTemp:               row.AvgTemp,
		minTemp:               row.MinTemp,
		maxTemp:               row.MaxTemp,
		sumTemp:               row.SumTemp,
		tempPoints:            row.TempPoints,
		tempDeviceCount:       row.TempDeviceCount,
		tempColdCount:         row.TempColdCount,
		tempOkCount:           row.TempOkCount,
		tempHotCount:          row.TempHotCount,
		tempCriticalCount:     row.TempCriticalCount,
		avgFanRpm:             row.AvgFanRpm,
		minFanRpm:             row.MinFanRpm,
		maxFanRpm:             row.MaxFanRpm,
		sumFanRpm:             row.SumFanRpm,
		fanRpmPoints:          row.FanRpmPoints,
		fanRpmDeviceCount:     row.FanRpmDeviceCount,
		avgPower:              row.AvgPower,
		minPower:              row.MinPower,
		maxPower:              row.MaxPower,
		latestPower:           row.LatestPower,
		powerDeviceCount:      row.PowerDeviceCount,
		avgEfficiency:         row.AvgEfficiency,
		minEfficiency:         row.MinEfficiency,
		maxEfficiency:         row.MaxEfficiency,
		sumEfficiency:         row.SumEfficiency,
		efficiencyPoints:      row.EfficiencyPoints,
		efficiencyDeviceCount: row.EfficiencyDeviceCount,
	}
}

func rawMetricBucketFromOrgRollup(row sqlc.GetOrgFleetMetricRollupsRow) rawMetricBucket {
	return rawMetricBucket{
		bucket:                row.Bucket,
		avgHashRate:           row.AvgHashRate,
		minHashRate:           row.MinHashRate,
		maxHashRate:           row.MaxHashRate,
		latestHashRate:        row.LatestHashRate,
		hashRateDeviceCount:   row.HashRateDeviceCount,
		avgTemp:               row.AvgTemp,
		minTemp:               row.MinTemp,
		maxTemp:               row.MaxTemp,
		sumTemp:               row.SumTemp,
		tempPoints:            row.TempPoints,
		tempDeviceCount:       row.TempDeviceCount,
		tempColdCount:         row.TempColdCount,
		tempOkCount:           row.TempOkCount,
		tempHotCount:          row.TempHotCount,
		tempCriticalCount:     row.TempCriticalCount,
		avgFanRpm:             row.AvgFanRpm,
		minFanRpm:             row.MinFanRpm,
		maxFanRpm:             row.MaxFanRpm,
		sumFanRpm:             row.SumFanRpm,
		fanRpmPoints:          row.FanRpmPoints,
		fanRpmDeviceCount:     row.FanRpmDeviceCount,
		avgPower:              row.AvgPower,
		minPower:              row.MinPower,
		maxPower:              row.MaxPower,
		latestPower:           row.LatestPower,
		powerDeviceCount:      row.PowerDeviceCount,
		avgEfficiency:         row.AvgEfficiency,
		minEfficiency:         row.MinEfficiency,
		maxEfficiency:         row.MaxEfficiency,
		sumEfficiency:         row.SumEfficiency,
		efficiencyPoints:      row.EfficiencyPoints,
		efficiencyDeviceCount: row.EfficiencyDeviceCount,
	}
}

type rawMetricValues struct {
	avg         float64
	min         float64
	max         float64
	sum         float64
	count       int64
	deviceCount int64
}

func aggregateRawMetricBuckets(rows []rawMetricBucket, measurementTypes []models.MeasurementType, aggregationTypes []models.AggregationType) models.CombinedMetric {
	if len(rows) == 0 {
		return models.CombinedMetric{}
	}
	if len(measurementTypes) == 0 {
		measurementTypes = modelsV2.DefaultMeasurementTypes
	}
	if len(aggregationTypes) == 0 {
		aggregationTypes = []models.AggregationType{models.AggregationTypeAverage}
	}

	metrics := make([]models.Metric, 0, len(rows)*len(measurementTypes))
	tempCounts := make([]models.TemperatureStatusCount, 0, len(rows))

	for _, row := range rows {
		tempCounts = append(tempCounts, models.TemperatureStatusCount{
			Timestamp:     row.bucket,
			ColdCount:     row.tempColdCount,
			OkCount:       row.tempOkCount,
			HotCount:      row.tempHotCount,
			CriticalCount: row.tempCriticalCount,
		})

		for _, measurementType := range measurementTypes {
			values, ok := rawMetricValuesForMeasurement(row, measurementType)
			if !ok {
				continue
			}

			aggregatedValues := make([]models.AggregatedValue, 0, len(aggregationTypes))
			for _, aggType := range aggregationTypes {
				value, ok := rawMetricAggregationValue(values, aggType)
				if !ok {
					continue
				}
				aggregatedValues = append(aggregatedValues, models.AggregatedValue{
					Type:  aggType,
					Value: value,
				})
			}
			if len(aggregatedValues) == 0 {
				continue
			}
			metrics = append(metrics, models.Metric{
				MeasurementType:  measurementType,
				AggregatedValues: aggregatedValues,
				OpenTime:         row.bucket,
				DeviceCount:      safeInt64ToInt32(values.deviceCount),
			})
		}
	}

	return models.CombinedMetric{
		Metrics:                 metrics,
		TemperatureStatusCounts: tempCounts,
	}
}

func rawMetricValuesForMeasurement(row rawMetricBucket, mt models.MeasurementType) (rawMetricValues, bool) {
	switch mt {
	case models.MeasurementTypeHashrate:
		return rawMetricValues{
			avg:         row.avgHashRate,
			min:         row.minHashRate,
			max:         row.maxHashRate,
			sum:         row.latestHashRate,
			count:       row.hashRateDeviceCount,
			deviceCount: row.hashRateDeviceCount,
		}, row.hashRateDeviceCount > 0
	case models.MeasurementTypeTemperature:
		return rawMetricValues{
			avg:         row.avgTemp,
			min:         row.minTemp,
			max:         row.maxTemp,
			sum:         row.sumTemp,
			count:       row.tempPoints,
			deviceCount: row.tempDeviceCount,
		}, row.tempPoints > 0
	case models.MeasurementTypePower:
		return rawMetricValues{
			avg:         row.avgPower,
			min:         row.minPower,
			max:         row.maxPower,
			sum:         row.latestPower,
			count:       row.powerDeviceCount,
			deviceCount: row.powerDeviceCount,
		}, row.powerDeviceCount > 0
	case models.MeasurementTypeEfficiency:
		return rawMetricValues{
			avg:         row.avgEfficiency,
			min:         row.minEfficiency,
			max:         row.maxEfficiency,
			sum:         row.sumEfficiency,
			count:       row.efficiencyPoints,
			deviceCount: row.efficiencyDeviceCount,
		}, row.efficiencyPoints > 0
	case models.MeasurementTypeFanSpeed:
		return rawMetricValues{
			avg:         row.avgFanRpm,
			min:         row.minFanRpm,
			max:         row.maxFanRpm,
			sum:         row.sumFanRpm,
			count:       row.fanRpmPoints,
			deviceCount: row.fanRpmDeviceCount,
		}, row.fanRpmPoints > 0
	case models.MeasurementTypeUnknown,
		models.MeasurementTypeVoltage,
		models.MeasurementTypeCurrent,
		models.MeasurementTypeUptime,
		models.MeasurementTypeErrorRate:
		return rawMetricValues{}, false
	}
	return rawMetricValues{}, false
}

func rawMetricAggregationValue(values rawMetricValues, aggType models.AggregationType) (float64, bool) {
	switch aggType {
	case models.AggregationTypeAverage:
		return values.avg, true
	case models.AggregationTypeMin:
		return values.min, true
	case models.AggregationTypeMax:
		return values.max, true
	case models.AggregationTypeSum:
		return values.sum, true
	case models.AggregationTypeCount:
		return float64(values.count), true
	case models.AggregationTypeUnknown, models.AggregationTypeTotal, models.AggregationTypeMeanChange:
		return 0, false
	}
	return 0, false
}

// Ping checks if the database connection is alive.
func (s *TimescaleTelemetryStore) Ping(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return nil
}

func (s *TimescaleTelemetryStore) InsertMinerStateSnapshot(ctx context.Context, at time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, s.config.WriteTimeout)
	defer cancel()

	return db.WithTransactionNoResult(ctx, s.db, func(q sqlc.Querier) error {
		if err := q.InsertMinerStateSnapshot(ctx, at); err != nil {
			return fmt.Errorf("insert miner state snapshot: %w", err)
		}
		return nil
	})
}

func (s *TimescaleTelemetryStore) UpsertFleetMetricRollups(ctx context.Context, startTime, endTime time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, s.config.WriteTimeout)
	defer cancel()

	return db.WithTransactionNoResult(ctx, s.db, func(q sqlc.Querier) error {
		if err := q.DeleteFleetMetricRollupsForWindow(ctx, sqlc.DeleteFleetMetricRollupsForWindowParams{
			StartTime: startTime,
			EndTime:   endTime,
		}); err != nil {
			return fmt.Errorf("delete fleet metric rollups for window: %w", err)
		}
		if err := q.UpsertFleetMetricRollups(ctx, sqlc.UpsertFleetMetricRollupsParams{
			StartTime: startTime,
			EndTime:   endTime,
		}); err != nil {
			return fmt.Errorf("upsert fleet metric rollups: %w", err)
		}
		if err := q.AdvanceFleetMetricRollupProgress(ctx, sqlc.AdvanceFleetMetricRollupProgressParams{
			EarliestBucket: models.TruncateToFleetRollupBucket(startTime),
			LatestBucket:   models.TruncateToFleetRollupBucket(endTime.Add(-time.Nanosecond)),
		}); err != nil {
			return fmt.Errorf("advance fleet metric rollup progress: %w", err)
		}
		return nil
	})
}

func (s *TimescaleTelemetryStore) GetLatestFleetMetricRollupBucket(ctx context.Context) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, s.config.QueryTimeout)
	defer cancel()

	bucket, err := s.queries.GetLatestFleetMetricRollupBucket(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("get latest fleet metric rollup bucket: %w", err)
	}
	return bucket, nil
}

func (s *TimescaleTelemetryStore) getUptimeStatusCountsFromDeviceRollups(
	ctx context.Context,
	orgID int64,
	deviceIDs []models.DeviceIdentifier,
	startTime, endTime time.Time,
	bucketDuration time.Duration,
	ds dataSource,
) []models.UptimeStatusCount {
	if orgID == 0 {
		return nil
	}
	bucketDuration = normalizedUptimeBucketDuration(bucketDuration)

	ctx, cancel := context.WithTimeout(ctx, s.config.QueryTimeout)
	defer cancel()

	switch ds {
	case dataSourceRaw:
		bucketInterval := fmt.Sprintf("%d seconds", int64(bucketDuration.Seconds()))
		if len(deviceIDs) == 0 {
			rows, err := s.queries.GetAllMinerStateSnapshotDeviceRollups1m(ctx, sqlc.GetAllMinerStateSnapshotDeviceRollups1mParams{
				BucketInterval: bucketInterval,
				OrgID:          orgID,
				StartTime:      startTime,
				EndTime:        endTime,
			})
			if err != nil {
				s.logUptimeRollupQueryError(orgID, len(deviceIDs), ds, err)
				return nil
			}
			result := make([]models.UptimeStatusCount, 0, len(rows))
			for _, row := range rows {
				result = appendUptimeStatusCount(result, row.Bucket, row.HashingCount, row.BrokenCount, row.OfflineCount, row.SleepingCount)
			}
			return result
		}
		rows, err := s.queries.GetMinerStateSnapshotDeviceRollups1m(ctx, sqlc.GetMinerStateSnapshotDeviceRollups1mParams{
			BucketInterval:         bucketInterval,
			DeviceIdentifierValues: deviceIDsToStrings(deviceIDs),
			OrgID:                  orgID,
			StartTime:              startTime,
			EndTime:                endTime,
		})
		if err != nil {
			s.logUptimeRollupQueryError(orgID, len(deviceIDs), ds, err)
			return nil
		}
		result := make([]models.UptimeStatusCount, 0, len(rows))
		for _, row := range rows {
			result = appendUptimeStatusCount(result, row.Bucket, row.HashingCount, row.BrokenCount, row.OfflineCount, row.SleepingCount)
		}
		return result

	case dataSourceHourly:
		if len(deviceIDs) == 0 {
			rows, err := s.queries.GetAllMinerStateSnapshotDeviceRollupsHourly(ctx, sqlc.GetAllMinerStateSnapshotDeviceRollupsHourlyParams{
				OrgID:     orgID,
				StartTime: startTime,
				EndTime:   endTime,
			})
			if err != nil {
				s.logUptimeRollupQueryError(orgID, len(deviceIDs), ds, err)
				return nil
			}
			result := make([]models.UptimeStatusCount, 0, len(rows))
			for _, row := range rows {
				result = appendUptimeStatusCount(result, row.Bucket, row.HashingCount, row.BrokenCount, row.OfflineCount, row.SleepingCount)
			}
			return result
		}
		rows, err := s.queries.GetMinerStateSnapshotDeviceRollupsHourly(ctx, sqlc.GetMinerStateSnapshotDeviceRollupsHourlyParams{
			DeviceIdentifierValues: deviceIDsToStrings(deviceIDs),
			OrgID:                  orgID,
			StartTime:              startTime,
			EndTime:                endTime,
		})
		if err != nil {
			s.logUptimeRollupQueryError(orgID, len(deviceIDs), ds, err)
			return nil
		}
		result := make([]models.UptimeStatusCount, 0, len(rows))
		for _, row := range rows {
			result = appendUptimeStatusCount(result, row.Bucket, row.HashingCount, row.BrokenCount, row.OfflineCount, row.SleepingCount)
		}
		return result

	case dataSourceDaily:
		if len(deviceIDs) == 0 {
			rows, err := s.queries.GetAllMinerStateSnapshotDeviceRollupsDaily(ctx, sqlc.GetAllMinerStateSnapshotDeviceRollupsDailyParams{
				OrgID:     orgID,
				StartTime: startTime,
				EndTime:   endTime,
			})
			if err != nil {
				s.logUptimeRollupQueryError(orgID, len(deviceIDs), ds, err)
				return nil
			}
			result := make([]models.UptimeStatusCount, 0, len(rows))
			for _, row := range rows {
				result = appendUptimeStatusCount(result, row.Bucket, row.HashingCount, row.BrokenCount, row.OfflineCount, row.SleepingCount)
			}
			return result
		}
		rows, err := s.queries.GetMinerStateSnapshotDeviceRollupsDaily(ctx, sqlc.GetMinerStateSnapshotDeviceRollupsDailyParams{
			DeviceIdentifierValues: deviceIDsToStrings(deviceIDs),
			OrgID:                  orgID,
			StartTime:              startTime,
			EndTime:                endTime,
		})
		if err != nil {
			s.logUptimeRollupQueryError(orgID, len(deviceIDs), ds, err)
			return nil
		}
		result := make([]models.UptimeStatusCount, 0, len(rows))
		for _, row := range rows {
			result = appendUptimeStatusCount(result, row.Bucket, row.HashingCount, row.BrokenCount, row.OfflineCount, row.SleepingCount)
		}
		return result
	default:
		return nil
	}
}

func (s *TimescaleTelemetryStore) logUptimeRollupQueryError(orgID int64, deviceCount int, ds dataSource, err error) {
	s.logger.Error("failed to query miner state snapshot device rollups",
		slog.Int64("org_id", orgID),
		slog.Int("device_count", deviceCount),
		slog.String("source", ds.String()),
		slog.String("error", err.Error()))
}

func appendUptimeStatusCount(result []models.UptimeStatusCount, bucket time.Time, hashing, broken, offline, sleeping int32) []models.UptimeStatusCount {
	return append(result, models.UptimeStatusCount{
		Timestamp:       bucket,
		HashingCount:    hashing,
		BrokenCount:     broken,
		NotHashingCount: offline + sleeping,
	})
}

func normalizedUptimeBucketDuration(bucketDuration time.Duration) time.Duration {
	// Snapshot cadence is ~60s, so finer buckets would yield empty slots.
	if bucketDuration < time.Minute {
		return time.Minute
	}
	return bucketDuration
}

func rawUptimeFallbackTooLarge(deviceCount int, startTime, endTime time.Time) bool {
	timeRange := endTime.Sub(startTime)
	if deviceCount == 0 {
		return timeRange > maxRawUptimeFallbackRange
	}
	estimatedRows := int64(deviceCount) * int64(timeRange/time.Minute)
	return estimatedRows > maxRawUptimeFallbackRows
}

func uptimeRollupCoverage(counts []models.UptimeStatusCount, startTime, endTime time.Time, bucketDuration time.Duration) (complete bool, rawTailStart time.Time, canMergeTail bool) {
	if len(counts) == 0 {
		return false, time.Time{}, false
	}

	ordered := append([]models.UptimeStatusCount(nil), counts...)
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].Timestamp.Before(ordered[j].Timestamp)
	})

	first := ordered[0].Timestamp
	last := first
	for i, count := range ordered {
		if i > 0 && count.Timestamp.Sub(last) > bucketDuration {
			return false, time.Time{}, false
		}
		last = count.Timestamp
	}

	if first.After(startTime) && first.Sub(startTime) >= bucketDuration {
		return false, time.Time{}, false
	}
	if endTime.After(last) && endTime.Sub(last) >= bucketDuration {
		// The tail starts AT the last rollup bucket, not after it: with chart
		// buckets wider than the 1m rollup cadence, refresh lag can leave that
		// bucket built from only its first minute, so the raw merge must
		// recompute it (the merge overwrites base entries by timestamp).
		return false, last, true
	}
	return true, time.Time{}, false
}

func mergeUptimeStatusCounts(base, tail []models.UptimeStatusCount) []models.UptimeStatusCount {
	if len(base) == 0 {
		return tail
	}
	if len(tail) == 0 {
		return base
	}

	byTimestamp := make(map[time.Time]models.UptimeStatusCount, len(base)+len(tail))
	for _, count := range base {
		byTimestamp[count.Timestamp] = count
	}
	for _, count := range tail {
		byTimestamp[count.Timestamp] = count
	}

	result := make([]models.UptimeStatusCount, 0, len(byTimestamp))
	for _, count := range byTimestamp {
		result = append(result, count)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Timestamp.Before(result[j].Timestamp)
	})
	return result
}

func (s *TimescaleTelemetryStore) getUptimeStatusCountsFromSnapshots(
	ctx context.Context,
	orgID int64,
	deviceIDs []models.DeviceIdentifier,
	startTime, endTime time.Time,
	bucketDuration time.Duration,
) []models.UptimeStatusCount {
	if orgID == 0 {
		return nil
	}
	bucketDuration = normalizedUptimeBucketDuration(bucketDuration)

	ctx, cancel := context.WithTimeout(ctx, s.config.QueryTimeout)
	defer cancel()

	params := sqlc.GetMinerStateSnapshotsParams{
		BucketInterval: fmt.Sprintf("%d seconds", int64(bucketDuration.Seconds())),
		OrgID:          orgID,
		StartTime:      startTime,
		EndTime:        endTime,
	}
	if len(deviceIDs) > 0 {
		params.DeviceIdentifiersFilter = sql.NullString{String: "1", Valid: true}
		params.DeviceIdentifierValues = deviceIDsToStrings(deviceIDs)
	}

	rows, err := s.queries.GetMinerStateSnapshots(ctx, params)
	if err != nil {
		s.logger.Error("failed to query miner state snapshots",
			slog.Int64("org_id", orgID),
			slog.String("error", err.Error()))
		return nil
	}

	if len(rows) == 0 {
		return nil
	}

	result := make([]models.UptimeStatusCount, 0, len(rows))
	for _, row := range rows {
		result = append(result, models.UptimeStatusCount{
			Timestamp:       row.Bucket,
			HashingCount:    row.HashingCount,
			BrokenCount:     row.BrokenCount,
			NotHashingCount: row.OfflineCount + row.SleepingCount,
		})
	}
	return result
}

func metricColumns(metric *modelsV2.MetricValue) (value float64, kind string) {
	if metric == nil {
		return 0, ""
	}
	return metric.Value, metric.Kind.String()
}

func appendDeviceMetricsRow(params *sqlc.InsertDeviceMetricsBatchParams, metrics modelsV2.DeviceMetrics) {
	// Match pgx's scalar timestamp encoding used by container stamps and rollups.
	params.Times = append(params.Times, metrics.Timestamp.Truncate(time.Microsecond))
	params.DeviceIdentifiers = append(params.DeviceIdentifiers, metrics.DeviceIdentifier)
	params.Health = append(params.Health, metrics.Health.String())

	value, kind := metricColumns(metrics.HashrateHS)
	params.HashRateHs = append(params.HashRateHs, value)
	params.HashRateHsKinds = append(params.HashRateHsKinds, kind)

	value, kind = metricColumns(metrics.TempC)
	params.TempC = append(params.TempC, value)
	params.TempCKinds = append(params.TempCKinds, kind)

	value, kind = metricColumns(metrics.FanRPM)
	params.FanRpm = append(params.FanRpm, value)
	params.FanRpmKinds = append(params.FanRpmKinds, kind)

	value, kind = metricColumns(metrics.PowerW)
	params.PowerW = append(params.PowerW, value)
	params.PowerWKinds = append(params.PowerWKinds, kind)

	value, kind = metricColumns(metrics.EfficiencyJH)
	params.EfficiencyJh = append(params.EfficiencyJh, value)
	params.EfficiencyJhKinds = append(params.EfficiencyJhKinds, kind)
}

func newDeviceMetricsBatchParams(capacity int) sqlc.InsertDeviceMetricsBatchParams {
	return sqlc.InsertDeviceMetricsBatchParams{
		Times:             make([]time.Time, 0, capacity),
		DeviceIdentifiers: make([]string, 0, capacity),
		HashRateHs:        make([]float64, 0, capacity),
		HashRateHsKinds:   make([]string, 0, capacity),
		TempC:             make([]float64, 0, capacity),
		TempCKinds:        make([]string, 0, capacity),
		FanRpm:            make([]float64, 0, capacity),
		FanRpmKinds:       make([]string, 0, capacity),
		PowerW:            make([]float64, 0, capacity),
		PowerWKinds:       make([]string, 0, capacity),
		EfficiencyJh:      make([]float64, 0, capacity),
		EfficiencyJhKinds: make([]string, 0, capacity),
		Health:            make([]string, 0, capacity),
	}
}

func sqlcMetricsToDeviceMetrics(row sqlc.DeviceMetric) modelsV2.DeviceMetrics {
	m := modelsV2.DeviceMetrics{
		DeviceIdentifier: row.DeviceIdentifier,
		Timestamp:        row.Time,
	}

	if row.Health.Valid {
		health, err := modelsV2.ParseHealthStatus(row.Health.String)
		if err == nil {
			m.Health = health
		}
	}

	if row.HashRateHs.Valid {
		kind := parseMetricKindOrDefault(row.HashRateHsKind.String)
		m.HashrateHS = &modelsV2.MetricValue{
			Value: row.HashRateHs.Float64,
			Kind:  kind,
		}
	}
	if row.TempC.Valid {
		kind := parseMetricKindOrDefault(row.TempCKind.String)
		m.TempC = &modelsV2.MetricValue{
			Value: row.TempC.Float64,
			Kind:  kind,
		}
	}
	if row.FanRpm.Valid {
		kind := parseMetricKindOrDefault(row.FanRpmKind.String)
		m.FanRPM = &modelsV2.MetricValue{
			Value: row.FanRpm.Float64,
			Kind:  kind,
		}
	}
	if row.PowerW.Valid {
		kind := parseMetricKindOrDefault(row.PowerWKind.String)
		m.PowerW = &modelsV2.MetricValue{
			Value: row.PowerW.Float64,
			Kind:  kind,
		}
	}
	if row.EfficiencyJh.Valid {
		kind := parseMetricKindOrDefault(row.EfficiencyJhKind.String)
		m.EfficiencyJH = &modelsV2.MetricValue{
			Value: row.EfficiencyJh.Float64,
			Kind:  kind,
		}
	}

	return m
}

func parseMetricKindOrDefault(s string) modelsV2.MetricKind {
	kind, err := modelsV2.ParseMetricKind(s)
	if err != nil {
		return modelsV2.MetricKindGauge
	}
	return kind
}

// safeIntToInt32 converts an int to int32, clamping to math.MaxInt32 if needed.
func safeIntToInt32(n int) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(n) // #nosec G115 -- bounds checked above
}

func safeInt64ToInt32(n int64) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(n) // #nosec G115 -- bounds checked above
}

// isCumulativeMetric returns true if the metric type represents a value that should be
// summed across devices for fleet totals (hashrate, power, current).
// Non-cumulative metrics (temperature, efficiency, fan speed) are averaged.
func isCumulativeMetric(measurementType models.MeasurementType) bool {
	switch measurementType {
	case models.MeasurementTypeHashrate,
		models.MeasurementTypePower,
		models.MeasurementTypeCurrent:
		return true
	case models.MeasurementTypeUnknown,
		models.MeasurementTypeTemperature,
		models.MeasurementTypeEfficiency,
		models.MeasurementTypeFanSpeed,
		models.MeasurementTypeVoltage,
		models.MeasurementTypeUptime,
		models.MeasurementTypeErrorRate:
		return false
	}
	return false
}
