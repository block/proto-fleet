package timescaledb

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
)

// deriveMissingEfficiency gives the efficiency series a value for each bucket
// that has total power and total hashrate but no stored efficiency. Stored
// efficiency exists only for a device that reported it, and a container stores
// it only when its board coverage is complete, so a bucket can have power and
// hashrate while the efficiency chart is empty.
//
// A derived value is total power divided by total hashrate (J/H) for the same
// bucket. It has CoverageComplete=false, because it does not come from
// complete per-device efficiency. A stored value is never replaced. Only the
// average is derived: the minimum and maximum of a ratio cannot be calculated
// from the bucket totals.
func deriveMissingEfficiency(metrics []models.Metric, measurementTypes []models.MeasurementType, aggregationTypes []models.AggregationType) []models.Metric {
	if len(measurementTypes) == 0 {
		measurementTypes = modelsV2.DefaultMeasurementTypes
	}
	for _, required := range []models.MeasurementType{models.MeasurementTypeEfficiency, models.MeasurementTypeHashrate, models.MeasurementTypePower} {
		if !slices.Contains(measurementTypes, required) {
			return metrics
		}
	}
	if len(aggregationTypes) > 0 && !slices.Contains(aggregationTypes, models.AggregationTypeAverage) {
		return metrics
	}

	type bucketTotals struct {
		openTime                  time.Time
		hashrate, power           float64
		hasHashrate, hasPower     bool
		hashrateCount, powerCount int32
		efficiencyIndex           int
		hasEfficiencyMetric       bool
	}
	buckets := map[time.Time]*bucketTotals{}
	order := []*bucketTotals{}
	for i := range metrics {
		// Equal instants in different locations must share one bucket.
		key := metrics[i].OpenTime.UTC()
		b := buckets[key]
		if b == nil {
			b = &bucketTotals{openTime: metrics[i].OpenTime}
			buckets[key] = b
			order = append(order, b)
		}
		switch metrics[i].MeasurementType {
		case models.MeasurementTypeHashrate:
			b.hashrate, b.hasHashrate = averageValue(metrics[i])
			b.hashrateCount = metrics[i].DeviceCount
		case models.MeasurementTypePower:
			b.power, b.hasPower = averageValue(metrics[i])
			b.powerCount = metrics[i].DeviceCount
		case models.MeasurementTypeEfficiency:
			b.efficiencyIndex, b.hasEfficiencyMetric = i, true
		case models.MeasurementTypeUnknown,
			models.MeasurementTypeTemperature,
			models.MeasurementTypeFanSpeed,
			models.MeasurementTypeVoltage,
			models.MeasurementTypeCurrent,
			models.MeasurementTypeUptime,
			models.MeasurementTypeErrorRate:
		}
	}

	appended := false
	for _, b := range order {
		if !b.hasHashrate || !b.hasPower || b.hashrate <= 0 || b.power < 0 {
			continue
		}
		if b.hasEfficiencyMetric && len(metrics[b.efficiencyIndex].AggregatedValues) > 0 {
			continue
		}
		efficiency := b.power / b.hashrate
		if math.IsNaN(efficiency) || math.IsInf(efficiency, 0) {
			continue
		}
		values := []models.AggregatedValue{{Type: models.AggregationTypeAverage, Value: efficiency}}
		deviceCount := min(b.hashrateCount, b.powerCount)
		if b.hasEfficiencyMetric {
			m := &metrics[b.efficiencyIndex]
			m.AggregatedValues = values
			m.DeviceCount = deviceCount
			m.CoverageComplete = new(false)
			continue
		}
		metrics = append(metrics, models.Metric{
			MeasurementType:  models.MeasurementTypeEfficiency,
			AggregatedValues: values,
			OpenTime:         b.openTime,
			DeviceCount:      deviceCount,
			CoverageComplete: new(false),
		})
		appended = true
	}
	if appended {
		// Stable: keeps the order inside each bucket and puts a new efficiency
		// metric after the stored metrics of its bucket.
		sort.SliceStable(metrics, func(i, j int) bool { return metrics[i].OpenTime.Before(metrics[j].OpenTime) })
	}
	return metrics
}

func averageValue(metric models.Metric) (float64, bool) {
	for _, v := range metric.AggregatedValues {
		if v.Type == models.AggregationTypeAverage {
			return v.Value, true
		}
	}
	return 0, false
}
