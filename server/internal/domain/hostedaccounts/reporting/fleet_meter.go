package reporting

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// FleetMeterSourcePrefix starts the source ID of the facility meter that the
// controller of a container reports. A meter source with the ID
// "fleet_facility_meter:<container device ID>" in the configuration declares
// that the account takes all the energy of that meter. Fleet derives meter
// intervals for a container only with that declaration, because the hold
// cannot tell a container with empty positions from a shared container.
const FleetMeterSourcePrefix = "fleet_facility_meter:"

// ContainerMeterHour is one closed hour of the facility meter hold. First and
// Last are cumulative counter readings, and are nil when the hour has none.
type ContainerMeterHour struct {
	ContainerID int64
	Hour        time.Time
	Decreases   int32
	First, Last *float64
}

// FleetMeterContainers returns the containers whose facility meter the
// configuration declares for the account.
func FleetMeterContainers(c Configuration) []int64 {
	out := []int64{}
	for _, s := range c.Sources {
		text, ok := strings.CutPrefix(s.ID, FleetMeterSourcePrefix)
		if !ok || s.Metric != "meter" {
			continue
		}
		if id, err := strconv.ParseInt(text, 10, 64); err == nil && id > 0 && strconv.FormatInt(id, 10) == text && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// FleetMeterIntervals derives one meter interval for each full local day of
// one declared container in [start, end) from the facility meter hold.
//
// A day has an interval only when the hold has a row in that day, one order
// covers the container for the full day, and no imported interval of the
// container overlaps the day. An imported interval thus replaces the Fleet
// figure for the days that it touches.
//
// The interval is measured when each hour of the day has a reading and the
// counter did not go down. Its energy is the counter at the end of the day
// less the counter at the start. The interval is reset when the counter went
// down, and missing when an hour has no reading or when local midnight is not
// on a UTC hour. A counter that went down
// between the last reading of a day and the first reading of the next day
// makes the earlier day reset.
func FleetMeterIntervals(c Configuration, container int64, start, end time.Time, coverage []CoverageSegment, imported []MeterInterval, hours []ContainerMeterHour) ([]MeterInterval, error) {
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return nil, fmt.Errorf("fleet meter timezone: %w", err)
	}
	held := make(map[int64]ContainerMeterHour, len(hours))
	for _, h := range hours {
		if h.ContainerID == container {
			held[h.Hour.Unix()] = h
		}
	}
	out := []MeterInterval{}
	for a := start; a.Before(end); {
		local := a.In(loc)
		b := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, loc)
		// Where a clock change skips midnight, time.Date can give a time
		// that is still in the same local day. The next day then starts
		// at the first hour that exists.
		for next := b.In(loc); !b.After(a) || (next.Year() == local.Year() && next.YearDay() == local.YearDay()); next = b.In(loc) {
			b = b.Add(time.Hour)
		}
		// Only a full local day gives an interval. A part of a day at the
		// start or the end of the range needs an imported interval.
		full := a.Equal(localDayStart(local)) && !b.After(end)
		if b.After(end) {
			b = end
		}
		day := window{a.UTC(), b.UTC()}
		a = b
		if !full {
			continue
		}
		site, order, ok := fleetMeterOrder(coverage, container, day)
		if !ok || slices.ContainsFunc(imported, func(m MeterInterval) bool {
			return m.ContainerID == container && overlaps(day.start, day.end, m.Start, m.End)
		}) {
			continue
		}
		// The hold keeps whole UTC hours. Where local midnight is not on a UTC
		// hour, as in Asia/Kolkata, no hour gives the counter at the ends of
		// the day, so the day is missing.
		aligned := day.start.Equal(day.start.Truncate(time.Hour)) && day.end.Equal(day.end.Truncate(time.Hour))
		var rows []ContainerMeterHour
		present, complete := false, aligned
		for h := day.start.Truncate(time.Hour); h.Before(day.end); h = h.Add(time.Hour) {
			row, ok := held[h.Unix()]
			present = present || ok
			complete = complete && ok && row.First != nil && row.Last != nil
			rows = append(rows, row)
		}
		if !present {
			continue
		}
		interval := MeterInterval{
			ID:          fmt.Sprintf("fleet-meter:%d:%s", container, day.start.Format(time.RFC3339)),
			MeterID:     fmt.Sprintf("fleet-facility-meter:%d", container),
			SourceID:    FleetMeterSourcePrefix + strconv.FormatInt(container, 10),
			SiteID:      site,
			ContainerID: container,
			OrderID:     order,
			Start:       day.start,
			End:         day.end,
			Quality:     "missing",
			SourceRef:   fmt.Sprintf("container_meter_reporting_hour device %d %s/%s", container, day.start.Format(time.RFC3339), day.end.Format(time.RFC3339)),
		}
		if !aligned {
			interval.SourceRef += "; local midnight is not on a UTC hour"
		}
		if complete {
			last := *rows[len(rows)-1].Last
			// The first reading of the next hour is nearer to the end of
			// the day than the last reading of the day.
			next, ok := held[day.end.Unix()]
			after := ok && next.First != nil
			if after && *next.First >= last {
				last = *next.First
			}
			interval.Quality = meterQualityMeasured
			interval.KWh = strconv.FormatFloat(last-*rows[0].First, 'f', 3, 64)
			// A counter that is lower at the start of the next day went
			// down at the end of this day.
			if after && *next.First < *rows[len(rows)-1].Last {
				interval.Quality, interval.KWh = "reset", ""
			}
			for i, row := range rows {
				if row.Decreases > 0 || *row.Last < *row.First || (i > 0 && *row.First < *rows[i-1].Last) {
					interval.Quality, interval.KWh = "reset", ""
					break
				}
			}
		}
		out = append(out, interval)
	}
	return out, nil
}

// localDayStart returns the first time of the local day of t. Where a clock
// change skips midnight, that is the first hour that exists.
func localDayStart(t time.Time) time.Time {
	s := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	for s.Year() != t.Year() || s.YearDay() != t.YearDay() {
		s = s.Add(time.Hour)
	}
	return s
}

// fleetMeterOrder returns the one site and order whose coverage of the
// container includes the full day.
func fleetMeterOrder(coverage []CoverageSegment, container int64, day window) (int64, string, bool) {
	type attribution struct {
		site  int64
		order string
	}
	windows := map[attribution][]window{}
	for _, c := range coverage {
		if c.ContainerID == container && overlaps(day.start, day.end, c.Start, c.End) {
			key := attribution{c.SiteID, c.OrderID}
			windows[key] = append(windows[key], window{c.Start, boundedEnd(c.End, day.end)})
		}
	}
	if len(windows) != 1 {
		return 0, "", false
	}
	for key, ws := range windows {
		if covers(union(ws), day) {
			return key.site, key.order, true
		}
	}
	return 0, "", false
}
