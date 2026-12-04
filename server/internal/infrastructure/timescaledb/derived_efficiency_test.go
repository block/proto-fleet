package timescaledb

import (
	"testing"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestDeriveMissingEfficiency(t *testing.T) {
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	second := first.Add(time.Minute)
	metric := func(kind models.MeasurementType, at time.Time, average float64) models.Metric {
		return models.Metric{MeasurementType: kind, OpenTime: at, DeviceCount: 2, AggregatedValues: []models.AggregatedValue{{Type: models.AggregationTypeAverage, Value: average}}}
	}
	efficiencyAt := func(metrics []models.Metric, at time.Time) *models.Metric {
		for i := range metrics {
			if metrics[i].MeasurementType == models.MeasurementTypeEfficiency && metrics[i].OpenTime.Equal(at) {
				return &metrics[i]
			}
		}
		return nil
	}

	t.Run("adds efficiency after the stored metrics of its bucket", func(t *testing.T) {
		got := deriveMissingEfficiency([]models.Metric{
			metric(models.MeasurementTypeHashrate, first, 100e12),
			metric(models.MeasurementTypePower, first, 3000),
			metric(models.MeasurementTypeHashrate, second, 200e12),
			metric(models.MeasurementTypePower, second, 5000),
		}, nil, nil)

		require.Len(t, got, 6)
		require.Equal(t, models.MeasurementTypeEfficiency, got[2].MeasurementType)
		require.Equal(t, first, got[2].OpenTime)
		require.InDelta(t, 3000/100e12, got[2].AggregatedValues[0].Value, 1e-20)
		require.False(t, *got[2].CoverageComplete)
		require.Equal(t, int32(2), got[2].DeviceCount)
		require.Equal(t, models.MeasurementTypeEfficiency, got[5].MeasurementType)
		require.InDelta(t, 5000/200e12, got[5].AggregatedValues[0].Value, 1e-20)
	})

	t.Run("fills an efficiency metric that has no values", func(t *testing.T) {
		got := deriveMissingEfficiency([]models.Metric{
			metric(models.MeasurementTypeHashrate, first, 100e12),
			metric(models.MeasurementTypePower, first, 3000),
			{MeasurementType: models.MeasurementTypeEfficiency, OpenTime: first, ReportingCount: new(int32(1)), ExpectedCount: new(int32(2)), CoverageComplete: new(false)},
		}, nil, nil)

		require.Len(t, got, 3)
		require.InDelta(t, 3000/100e12, got[2].AggregatedValues[0].Value, 1e-20)
		require.False(t, *got[2].CoverageComplete)
		require.Equal(t, int32(1), *got[2].ReportingCount)
	})

	t.Run("keeps a stored efficiency value", func(t *testing.T) {
		stored := metric(models.MeasurementTypeEfficiency, first, 42)
		got := deriveMissingEfficiency([]models.Metric{
			metric(models.MeasurementTypeHashrate, first, 100e12),
			metric(models.MeasurementTypePower, first, 3000),
			stored,
		}, nil, nil)

		require.Len(t, got, 3)
		require.Equal(t, stored, got[2])
	})

	t.Run("needs power and usable hashrate in the same bucket", func(t *testing.T) {
		got := deriveMissingEfficiency([]models.Metric{
			metric(models.MeasurementTypeHashrate, first, 100e12),
			metric(models.MeasurementTypePower, second, 3000),
			metric(models.MeasurementTypeHashrate, second, 0),
		}, nil, nil)

		require.Nil(t, efficiencyAt(got, first))
		require.Nil(t, efficiencyAt(got, second))
	})

	t.Run("does nothing when the request cannot supply the average ratio", func(t *testing.T) {
		input := []models.Metric{
			metric(models.MeasurementTypeHashrate, first, 100e12),
			metric(models.MeasurementTypePower, first, 3000),
		}

		require.Len(t, deriveMissingEfficiency(input, []models.MeasurementType{models.MeasurementTypeHashrate, models.MeasurementTypePower}, nil), 2)
		require.Len(t, deriveMissingEfficiency(input, nil, []models.AggregationType{models.AggregationTypeMax}), 2)
	})
}

// A container with incomplete board coverage stores no efficiency. Its chart
// must still show efficiency for a bucket that has power and hashrate.
func TestStoredContainerHistoryDerivesEfficiencyWithIncompleteCoverage(t *testing.T) {
	r := newContainerRollupRig(t)
	snapshot := r.snapshot(0, false, 100e12, 200e12)
	snapshot.Tanks[0].Modules[0].Hashboards[1].Occupancy = "unknown"
	sdk.CalculateContainerRollups(snapshot)
	require.Nil(t, snapshot.Metrics.EfficiencyJH)
	r.store(t, snapshot)

	start, end := r.base.Add(-time.Minute), r.base.Add(time.Minute)
	result, err := r.telemetry.GetCombinedMetrics(t.Context(), models.CombinedMetricsQuery{DeviceIDs: []models.DeviceIdentifier{models.DeviceIdentifier(r.deviceID)}, TimeRange: models.TimeRange{StartTime: &start, EndTime: &end}, SlideInterval: new(time.Minute)})
	require.NoError(t, err)

	var efficiency *models.Metric
	for i := range result.Metrics {
		if result.Metrics[i].MeasurementType == models.MeasurementTypeEfficiency {
			efficiency = &result.Metrics[i]
		}
	}
	require.NotNil(t, efficiency)
	require.Len(t, efficiency.AggregatedValues, 1)
	require.InDelta(t, 4000/300e12, efficiency.AggregatedValues[0].Value, 1e-20)
	require.False(t, *efficiency.CoverageComplete)
}
