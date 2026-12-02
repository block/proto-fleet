package reporting

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFleetMeterIntervals(t *testing.T) {
	const container = int64(7)
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	config := Configuration{Timezone: "UTC", Sources: []Source{{ID: "fleet_facility_meter:7", Metric: "meter"}}}
	coverage := []CoverageSegment{{ID: "c1", SiteID: 3, ContainerID: container, OrderID: "o1", Start: day.Add(-24 * time.Hour)}}
	// hours gives each hour of a day a counter that rises 10 kWh in the hour.
	hours := func(from time.Time, base float64, count int) []ContainerMeterHour {
		out := []ContainerMeterHour{}
		for i := range count {
			first, last := base+float64(i)*10, base+float64(i)*10+9
			out = append(out, ContainerMeterHour{ContainerID: container, Hour: from.Add(time.Duration(i) * time.Hour), First: &first, Last: &last})
		}
		return out
	}
	derive := func(c Configuration, cs []CoverageSegment, imported []MeterInterval, held []ContainerMeterHour) []MeterInterval {
		out, err := FleetMeterIntervals(c, container, day, day.Add(48*time.Hour), cs, imported, held)
		require.NoError(t, err)
		return out
	}

	t.Run("a complete day is measured from the counter at its two ends", func(t *testing.T) {
		// The second day has no hour after it, so it ends at its last reading.
		out := derive(config, coverage, nil, hours(day, 1000, 48))
		require.Len(t, out, 2)
		require.Equal(t, MeterInterval{ID: "fleet-meter:7:2026-11-01T00:00:00Z", MeterID: "fleet-facility-meter:7", SourceID: "fleet_facility_meter:7",
			SiteID: 3, ContainerID: container, OrderID: "o1", Start: day, End: day.Add(24 * time.Hour), KWh: "240.000", Quality: "measured",
			SourceRef: "container_meter_reporting_hour device 7 2026-11-01T00:00:00Z/2026-11-02T00:00:00Z"}, out[0])
		require.Equal(t, "239.000", out[1].KWh)
		for _, interval := range out {
			require.NoError(t, ValidateFactFields(interval))
		}
	})

	t.Run("only a meter source with a canonical container ID declares a container", func(t *testing.T) {
		for _, sources := range [][]Source{nil, {{ID: "fleet_facility_meter:7", Metric: "hashrate"}}, {{ID: "fleet_facility_meter:07", Metric: "meter"}}} {
			require.Empty(t, FleetMeterContainers(Configuration{Sources: sources}), fmt.Sprint(sources))
		}
		require.Equal(t, []int64{container}, FleetMeterContainers(config))
	})

	t.Run("a part of a day at the start or the end of the range has no interval", func(t *testing.T) {
		out, err := FleetMeterIntervals(config, container, day.Add(12*time.Hour), day.Add(36*time.Hour), coverage, nil, hours(day, 1000, 48))
		require.NoError(t, err)
		require.Empty(t, out)
	})

	t.Run("an hour without a reading makes the day missing", func(t *testing.T) {
		held := hours(day, 1000, 24)
		held[5].First, held[5].Last = nil, nil
		out := derive(config, coverage, nil, held)
		require.Len(t, out, 1, "a day without a row has no interval")
		require.Equal(t, "missing", out[0].Quality)
		require.Empty(t, out[0].KWh)
		out = derive(config, coverage, nil, append(held[:5:5], held[6:]...))
		require.Equal(t, "missing", out[0].Quality)
	})

	t.Run("a counter that goes down makes the day reset", func(t *testing.T) {
		inHour := hours(day, 1000, 24)
		inHour[3].Decreases = 1
		betweenHours := hours(day, 1000, 24)
		low := 5.0
		betweenHours[12].First = &low
		for _, held := range [][]ContainerMeterHour{inHour, betweenHours} {
			out := derive(config, coverage, nil, held)
			require.Len(t, out, 1)
			require.Equal(t, "reset", out[0].Quality)
			require.Empty(t, out[0].KWh)
		}
	})

	t.Run("an imported interval replaces the Fleet figure for the days that it touches", func(t *testing.T) {
		imported := []MeterInterval{{ID: "m1", ContainerID: container, Start: day.Add(6 * time.Hour), End: day.Add(7 * time.Hour)}}
		out := derive(config, coverage, imported, hours(day, 1000, 48))
		require.Len(t, out, 1)
		require.Equal(t, day.Add(24*time.Hour), out[0].Start)
		other := []MeterInterval{{ID: "m2", ContainerID: container + 1, Start: day, End: day.Add(48 * time.Hour)}}
		require.Len(t, derive(config, coverage, other, hours(day, 1000, 48)), 2)
	})

	t.Run("a day needs the coverage of one order for the full day", func(t *testing.T) {
		late := []CoverageSegment{{ID: "c1", SiteID: 3, ContainerID: container, OrderID: "o1", Start: day.Add(time.Hour)}}
		out := derive(config, late, nil, hours(day, 1000, 48))
		require.Len(t, out, 1)
		require.Equal(t, day.Add(24*time.Hour), out[0].Start)
		two := append([]CoverageSegment{{ID: "c2", SiteID: 3, ContainerID: container, OrderID: "o2", Start: day.Add(-time.Hour)}}, coverage...)
		require.Empty(t, derive(config, two, nil, hours(day, 1000, 48)))
		// Two boards of one order cover the day together.
		boards := []CoverageSegment{
			{ID: "c1", SiteID: 3, ContainerID: container, OrderID: "o1", Start: day, End: day.Add(12 * time.Hour)},
			{ID: "c2", SiteID: 3, ContainerID: container, OrderID: "o1", Start: day.Add(12 * time.Hour)},
		}
		require.Len(t, derive(config, boards, nil, hours(day, 1000, 48)), 2)
	})

	t.Run("a counter that goes down between two days makes the earlier day reset", func(t *testing.T) {
		held := append(hours(day, 1000, 24), hours(day.Add(24*time.Hour), 5, 24)...)
		out := derive(config, coverage, nil, held)
		require.Len(t, out, 2)
		require.Equal(t, "reset", out[0].Quality)
		require.Empty(t, out[0].KWh)
		require.Equal(t, "measured", out[1].Quality)
		require.Equal(t, "239.000", out[1].KWh)
	})

	t.Run("a clock change that skips midnight does not stop the days", func(t *testing.T) {
		// In America/Santiago, 2026-09-06 starts at 01:00: the clock goes from 23:59:59 to 01:00.
		santiago := Configuration{Timezone: "America/Santiago", Sources: config.Sources}
		start := time.Date(2026, 9, 5, 4, 0, 0, 0, time.UTC) // Midnight on 2026-09-05.
		early := []CoverageSegment{{ID: "c1", SiteID: 3, ContainerID: container, OrderID: "o1", Start: start}}
		out, err := FleetMeterIntervals(santiago, container, start, start.Add(47*time.Hour), early, nil, hours(start, 1000, 47))
		require.NoError(t, err)
		require.Len(t, out, 2)
		require.Equal(t, start.Add(24*time.Hour), out[0].End)
		require.Equal(t, "240.000", out[0].KWh)
		require.Equal(t, start.Add(47*time.Hour), out[1].End)
		require.Equal(t, "229.000", out[1].KWh)
	})

	t.Run("days follow the reporting timezone", func(t *testing.T) {
		chicago := Configuration{Timezone: "America/Chicago", Sources: config.Sources}
		start := time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC) // Midnight on the day that daylight saving time ends.
		out, err := FleetMeterIntervals(chicago, container, start, start.Add(25*time.Hour), coverage, nil, hours(start, 1000, 26))
		require.NoError(t, err)
		require.Len(t, out, 1)
		require.Equal(t, start.Add(25*time.Hour), out[0].End)
		require.Equal(t, "250.000", out[0].KWh)
		// In Asia/Kolkata, local midnight is at 18:30 UTC. No hour gives the
		// counter at the ends of the day, so each day is missing.
		kolkata := Configuration{Timezone: "Asia/Kolkata", Sources: config.Sources}
		start = time.Date(2026, 10, 31, 18, 30, 0, 0, time.UTC)
		out, err = FleetMeterIntervals(kolkata, container, start, start.Add(48*time.Hour), coverage, nil, hours(start.Truncate(time.Hour), 1000, 50))
		require.NoError(t, err)
		require.Len(t, out, 2)
		for _, interval := range out {
			require.Equal(t, "missing", interval.Quality)
			require.Empty(t, interval.KWh)
			require.Contains(t, interval.SourceRef, "local midnight is not on a UTC hour")
			require.NoError(t, ValidateFactFields(interval))
		}
		require.Equal(t, start, out[0].Start)
		// A window that does not start on an hour has no first interval.
		out, err = FleetMeterIntervals(config, container, day.Add(30*time.Minute), day.Add(48*time.Hour), coverage, nil, hours(day, 1000, 48))
		require.NoError(t, err)
		require.Len(t, out, 1)
		require.Equal(t, day.Add(24*time.Hour), out[0].Start)
	})
}
