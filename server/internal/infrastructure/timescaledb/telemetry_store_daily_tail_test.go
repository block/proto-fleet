package timescaledb

import (
	"database/sql"
	"regexp"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyTailCoverage(t *testing.T) {
	// end_offset 24h + cadence 6h, rounded up to whole days
	assert.Equal(t, 48*time.Hour, dailyTailCoverage)
}

func TestRoundUpDuration(t *testing.T) {
	assert.Equal(t, time.Hour, roundUpDuration(time.Hour, time.Hour))
	assert.Equal(t, 2*time.Hour, roundUpDuration(time.Hour+time.Nanosecond, time.Hour))
	assert.Equal(t, 48*time.Hour, roundUpDuration(30*time.Hour, 24*time.Hour))
}

func TestDailySummaryEndOffsetMatchesWorker(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	// Arrange
	db := testutil.GetTestDB(t)

	// Act
	var seconds int64
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT extract(epoch FROM end_offset)::bigint FROM telemetry_summary_progress WHERE aggregate_name = 'device_metrics_daily'`,
	).Scan(&seconds))

	// Assert
	assert.Equal(t, dailySummaryEndOffset, time.Duration(seconds)*time.Second,
		"dailySummaryEndOffset must track the daily summary worker end_offset")
}

// dailyCadencePattern finds the cadence assignment in telemetry_summary_step.
// Only the hourly tier has its own branch, so the ELSE interval is the daily
// cadence.
var dailyCadencePattern = regexp.MustCompile(`(?is)cadence\s*:=\s*CASE\s+WHEN\s+progress\.bucket_width\s*=\s*INTERVAL\s*'1 hour'\s+THEN\s+INTERVAL\s*'[^']*'\s+ELSE\s+INTERVAL\s*'([^']+)'\s+END`)

func TestDailySummaryCadenceMatchesWorker(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	// Arrange: the cadence is a literal in the deployed procedure body, so
	// read it from the catalog instead of the migration file
	db := testutil.GetTestDB(t)
	var source string
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT prosrc FROM pg_proc WHERE oid = 'telemetry_summary_step(text)'::regprocedure`,
	).Scan(&source))
	match := dailyCadencePattern.FindStringSubmatch(source)
	require.NotNil(t, match, "telemetry_summary_step must keep one cadence for the hourly tier and one for the others")

	// Act
	var seconds int64
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT extract(epoch FROM $1::interval)::bigint`, match[1],
	).Scan(&seconds))

	// Assert
	assert.Equal(t, dailySummaryCadence, time.Duration(seconds)*time.Second,
		"dailySummaryCadence must track the daily cadence in telemetry_summary_step")
}

func TestDailyTailBucketDuration(t *testing.T) {
	duration := func(d time.Duration) *time.Duration { return &d }

	assert.Equal(t, 24*time.Hour, dailyTailBucketDuration(nil), "no slide interval keeps the daily shape")
	assert.Equal(t, 24*time.Hour, dailyTailBucketDuration(duration(0)), "zero slide interval keeps the daily shape")
	assert.Equal(t, 24*time.Hour, dailyTailBucketDuration(duration(-time.Hour)))
	assert.Equal(t, time.Hour, dailyTailBucketDuration(duration(time.Second)))
	assert.Equal(t, time.Hour, dailyTailBucketDuration(duration(45*time.Minute)), "30d granularity")
	assert.Equal(t, time.Hour, dailyTailBucketDuration(duration(time.Hour)))
	assert.Equal(t, 3*time.Hour, dailyTailBucketDuration(duration(8100*time.Second)), "90d granularity")
	assert.Equal(t, 10*time.Hour, dailyTailBucketDuration(duration(32850*time.Second)), "1y granularity")
	assert.Equal(t, 24*time.Hour, dailyTailBucketDuration(duration(7*24*time.Hour)), "never coarser than the daily body")
}

func TestMergeHourlyMetricRows(t *testing.T) {
	origin := time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)
	valid := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: true} }
	rows := []sqlc.DeviceMetricsHourly{
		{
			Bucket: origin, DeviceIdentifier: "a", DataPoints: 2,
			AvgHashRate: 100, MinHashRate: valid(90), MaxHashRate: valid(110),
			AvgTemp: 60, MinTemp: valid(55), MaxTemp: valid(65),
			AvgPower: 1000, TotalPower: valid(2000),
		},
		// An hour without hashrate or power readings must not dilute their averages
		{
			Bucket: origin.Add(time.Hour), DeviceIdentifier: "a", DataPoints: 1,
			AvgTemp: 90, MinTemp: valid(90), MaxTemp: valid(90),
		},
		{
			Bucket: origin.Add(2 * time.Hour), DeviceIdentifier: "a", DataPoints: 1,
			AvgHashRate: 400, MinHashRate: valid(400), MaxHashRate: valid(400),
			AvgTemp: 30, MinTemp: valid(30), MaxTemp: valid(30),
			AvgPower: 2000, TotalPower: valid(2000),
		},
		{Bucket: origin.Add(time.Hour), DeviceIdentifier: "b", DataPoints: 1, AvgHashRate: 50},
		{Bucket: origin.Add(3 * time.Hour), DeviceIdentifier: "a", DataPoints: 1, AvgHashRate: 700},
	}

	t.Run("hour width keeps rows unchanged", func(t *testing.T) {
		assert.Equal(t, rows, mergeHourlyMetricRows(rows, origin, time.Hour))
	})

	t.Run("merges each device's hours like the daily aggregate", func(t *testing.T) {
		// Act
		merged := mergeHourlyMetricRows(rows, origin, 3*time.Hour)

		// Assert
		require.Len(t, merged, 3)
		first := merged[0]
		assert.Equal(t, origin, first.Bucket)
		assert.Equal(t, "a", first.DeviceIdentifier)
		assert.Equal(t, int64(4), first.DataPoints)
		assert.InDelta(t, 200, first.AvgHashRate, 1e-9)
		assert.Equal(t, valid(90), first.MinHashRate)
		assert.Equal(t, valid(400), first.MaxHashRate)
		assert.InDelta(t, 60, first.AvgTemp, 1e-9)
		assert.Equal(t, valid(30), first.MinTemp)
		assert.Equal(t, valid(90), first.MaxTemp)
		assert.InDelta(t, 4000.0/3, first.AvgPower, 1e-9)

		assert.Equal(t, origin, merged[1].Bucket)
		assert.Equal(t, "b", merged[1].DeviceIdentifier)
		assert.InDelta(t, 50, merged[1].AvgHashRate, 1e-9)
		assert.False(t, merged[1].MinHashRate.Valid, "min/max stay unset without real values")

		assert.Equal(t, origin.Add(3*time.Hour), merged[2].Bucket)
		assert.InDelta(t, 700, merged[2].AvgHashRate, 1e-9)
	})

	t.Run("fleet aggregation matches daily semantics", func(t *testing.T) {
		// Arrange
		store := &TimescaleTelemetryStore{}

		// Act
		metrics := store.aggregateHourlyRows(mergeHourlyMetricRows(rows, origin, 3*time.Hour),
			[]models.MeasurementType{models.MeasurementTypeHashrate},
			[]models.AggregationType{models.AggregationTypeAverage})

		// Assert: hashrate sums the per-device averages
		require.Len(t, metrics, 2)
		assert.Equal(t, origin, metrics[0].OpenTime)
		assert.Equal(t, int32(2), metrics[0].DeviceCount)
		assert.InDelta(t, 250, metrics[0].AggregatedValues[0].Value, 1e-9)
	})
}

func TestHourlySampleWeight(t *testing.T) {
	valid := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: true} }

	// Power derives its reading count from SUM/AVG
	assert.Equal(t, int64(1), hourlySampleWeight(sqlc.DeviceMetricsHourly{DataPoints: 60, AvgPower: 1000, TotalPower: valid(1000)}, models.MeasurementTypePower))
	assert.Equal(t, int64(60), hourlySampleWeight(sqlc.DeviceMetricsHourly{DataPoints: 60, AvgPower: 2000, TotalPower: valid(120_000)}, models.MeasurementTypePower))
	// Without a usable SUM/AVG, and for other measurements, use COUNT(*)
	assert.Equal(t, int64(60), hourlySampleWeight(sqlc.DeviceMetricsHourly{DataPoints: 60, AvgPower: 1000}, models.MeasurementTypePower))
	assert.Equal(t, int64(60), hourlySampleWeight(sqlc.DeviceMetricsHourly{DataPoints: 60, TotalPower: valid(0)}, models.MeasurementTypePower))
	assert.Equal(t, int64(60), hourlySampleWeight(sqlc.DeviceMetricsHourly{DataPoints: 60, AvgTemp: 60}, models.MeasurementTypeTemperature))
}

func TestMergeHourlyMetricRowsWithMissingReadings(t *testing.T) {
	origin := time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)
	valid := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: true} }
	// Each hour has 60 samples. The first hour has one power and one
	// temperature reading, the second has sixty of each.
	rows := []sqlc.DeviceMetricsHourly{
		{
			Bucket: origin, DeviceIdentifier: "a", DataPoints: 60,
			AvgPower: 1000, TotalPower: valid(1000),
			AvgTemp: 60, MinTemp: valid(60), MaxTemp: valid(60),
		},
		{
			Bucket: origin.Add(time.Hour), DeviceIdentifier: "a", DataPoints: 60,
			AvgPower: 2000, TotalPower: valid(120_000),
			AvgTemp: 90, MinTemp: valid(90), MaxTemp: valid(90),
		},
	}

	// Act
	merged := mergeHourlyMetricRows(rows, origin, 3*time.Hour)

	// Assert
	require.Len(t, merged, 1)
	assert.InDelta(t, 121_000.0/61, merged[0].AvgPower, 1e-9, "power weights hours by readings")
	// Known limitation: the hourly aggregate has no temperature reading
	// count, so hours weigh by all samples. The exact value is 89.5.
	assert.InDelta(t, 75, merged[0].AvgTemp, 1e-9)
}

func TestMergeHourlyMetricRowsKeepsZeroWattHours(t *testing.T) {
	origin := time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)
	valid := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: true} }
	rows := []sqlc.DeviceMetricsHourly{
		{Bucket: origin, DeviceIdentifier: "a", DataPoints: 60, AvgPower: 0, TotalPower: valid(0)},
		{Bucket: origin.Add(time.Hour), DeviceIdentifier: "a", DataPoints: 60, AvgPower: 1000, TotalPower: valid(60_000)},
		// No power reading at all: SUM is NULL
		{Bucket: origin.Add(2 * time.Hour), DeviceIdentifier: "a", DataPoints: 60, AvgTemp: 60},
	}

	// Act
	merged := mergeHourlyMetricRows(rows, origin, 3*time.Hour)

	// Assert: like AVG(power_w), zero-watt readings count and missing ones do not
	require.Len(t, merged, 1)
	assert.InDelta(t, 500, merged[0].AvgPower, 1e-9)
}

func TestMergeHourlyStatusRows(t *testing.T) {
	origin := time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)
	rows := []sqlc.DeviceStatusHourly{
		{Bucket: origin, DeviceIdentifier: "a", Temp6070: 1, Temp90100: 1},
		{Bucket: origin.Add(time.Hour), DeviceIdentifier: "a", Temp90100: 1},
		{Bucket: origin.Add(2 * time.Hour), DeviceIdentifier: "b", Temp3040: 2},
	}

	// Act
	counts := aggregateStatusRows(mergeHourlyStatusRows(rows, origin, 3*time.Hour))

	// Assert: each device counts once, in the category dominant across its hours
	require.Len(t, counts, 1)
	assert.Equal(t, origin, counts[0].Timestamp)
	assert.Equal(t, int32(1), counts[0].OkCount)
	assert.Equal(t, int32(1), counts[0].CriticalCount)
}
