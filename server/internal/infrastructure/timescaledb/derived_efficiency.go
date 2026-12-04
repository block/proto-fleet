package timescaledb

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
)

// efficiencyInputTypes returns the measurement types to read so that the
// efficiency series of the request can be derived. When the request selects
// efficiency but not power or hashrate, the missing inputs are added. The
// second result lists the added types; the caller removes them from the
// response, because measurement types select the output series.
func efficiencyInputTypes(requested []models.MeasurementType, aggregationTypes []models.AggregationType) (read, added []models.MeasurementType) {
	if len(requested) == 0 || !slices.Contains(requested, models.MeasurementTypeEfficiency) || !wantsAverage(aggregationTypes) {
		return requested, nil
	}
	read = slices.Clone(requested)
	for _, input := range []models.MeasurementType{models.MeasurementTypeHashrate, models.MeasurementTypePower} {
		if !slices.Contains(read, input) {
			read = append(read, input)
			added = append(added, input)
		}
	}
	return read, added
}

func wantsAverage(aggregationTypes []models.AggregationType) bool {
	return len(aggregationTypes) == 0 || slices.Contains(aggregationTypes, models.AggregationTypeAverage)
}

func withoutMeasurementTypes(metrics []models.Metric, removed []models.MeasurementType) []models.Metric {
	if len(removed) == 0 {
		return metrics
	}
	return slices.DeleteFunc(metrics, func(m models.Metric) bool { return slices.Contains(removed, m.MeasurementType) })
}

// deriveMissingEfficiency gives the efficiency series a value for each bucket
// that has total power and total hashrate but no stored efficiency. Stored
// efficiency exists only for a device that reported it, and a container stores
// it only when its board coverage is complete, so a bucket can have power and
// hashrate while the efficiency chart is empty.
//
// A derived value is total power divided by total hashrate (J/H) for the same
// bucket, and has Derived=true. A stored value is never replaced. Only the
// average is derived: the minimum and maximum of a ratio cannot be calculated
// from the bucket totals.
//
// The two totals must have the same number of contributing devices. The
// totals are aggregated independently, so different counts show that power
// and hashrate come from different sets of devices, and their ratio is not
// an efficiency. Such a bucket stays empty.
func deriveMissingEfficiency(metrics []models.Metric, measurementTypes []models.MeasurementType, aggregationTypes []models.AggregationType) []models.Metric {
	if len(measurementTypes) == 0 {
		measurementTypes = modelsV2.DefaultMeasurementTypes
	}
	for _, required := range []models.MeasurementType{models.MeasurementTypeEfficiency, models.MeasurementTypeHashrate, models.MeasurementTypePower} {
		if !slices.Contains(measurementTypes, required) {
			return metrics
		}
	}
	if !wantsAverage(aggregationTypes) {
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
		if b.hashrateCount <= 0 || b.hashrateCount != b.powerCount {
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
		if b.hasEfficiencyMetric {
			m := &metrics[b.efficiencyIndex]
			m.AggregatedValues = values
			m.DeviceCount = b.hashrateCount
			m.Derived = true
			continue
		}
		metrics = append(metrics, models.Metric{
			MeasurementType:  models.MeasurementTypeEfficiency,
			AggregatedValues: values,
			OpenTime:         b.openTime,
			DeviceCount:      b.hashrateCount,
			Derived:          true,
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
