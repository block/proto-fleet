package timescaledb_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const meterStatusDown = "current/001118_shared_container_meter_capture_status.down.sql"

type meterStatus struct {
	HasReading                                   bool
	LastReadingHour, LastClosedHour, CheckedFrom sql.NullTime
	LastReading                                  sql.NullFloat64
	LastClosedReadings                           sql.NullInt32
	Missing, WithoutReading, WithDecrease, Gap   int
	LagSeconds                                   float64
}

func (f *meterHourFixture) status() []meterStatus {
	f.t.Helper()
	rows, err := f.db.QueryContext(f.t.Context(), `SELECT has_reading,last_reading_bucket,last_closed_bucket,checked_from,
		last_reading_kwh,last_closed_reading_count,missing_hours,hours_without_reading,hours_with_decrease,gap_hours,closer_lag_seconds
		FROM container_meter_reporting_capture_status
		WHERE organization_id=$1 AND device_id=$2 AND device_identifier=$3`, f.orgID, f.deviceID, f.device)
	require.NoError(f.t, err)
	defer rows.Close()
	var out []meterStatus
	for rows.Next() {
		var s meterStatus
		require.NoError(f.t, rows.Scan(&s.HasReading, &s.LastReadingHour, &s.LastClosedHour, &s.CheckedFrom,
			&s.LastReading, &s.LastClosedReadings, &s.Missing, &s.WithoutReading, &s.WithDecrease, &s.Gap, &s.LagSeconds))
		s.LastReadingHour.Time, s.LastClosedHour.Time, s.CheckedFrom.Time = s.LastReadingHour.Time.UTC(), s.LastClosedHour.Time.UTC(), s.CheckedFrom.Time.UTC()
		out = append(out, s)
	}
	require.NoError(f.t, rows.Err())
	return out
}

func TestContainerMeterCaptureStatusShowsEachContainer(t *testing.T) {
	f := newMeterHourFixture(t)

	// A container that sent no plant sample is listed.
	f.close()
	status := f.status()
	require.Len(t, status, 1)
	require.False(t, status[0].HasReading)
	require.False(t, status[0].LastClosedHour.Valid)
	require.False(t, status[0].CheckedFrom.Valid)
	require.Zero(t, status[0].Missing, "no hour is checked before the first row of the meter")
	require.GreaterOrEqual(t, status[0].LagSeconds, 0.0)
	require.Less(t, status[0].LagSeconds, time.Hour.Seconds(), "each ended hour is closed")

	// A second container: the facility counter rises in the first hour and
	// is lower in the next hour.
	f = newMeterHourFixture(t)
	at := func(minutes int) time.Time { return f.hour.Add(time.Duration(minutes) * time.Minute) }
	f.sample(at(5), new(100.0))
	f.sample(at(50), new(110.0))
	f.sample(at(70), new(50.0))
	f.closeAt(f.hour.Add(2 * time.Hour))

	next := f.hour.Add(time.Hour)
	hour := func(at time.Time) sql.NullTime { return sql.NullTime{Time: at, Valid: true} }
	status = f.status()
	for i := range status {
		status[i].LagSeconds = 0
	}
	require.Equal(t, []meterStatus{
		{HasReading: true, LastReadingHour: hour(next), LastClosedHour: hour(next), CheckedFrom: hour(f.hour),
			LastReading: reading(50), LastClosedReadings: sql.NullInt32{Int32: 1, Valid: true}, WithDecrease: 1},
	}, status)

	// A deleted container is not listed. Its evidence stays.
	_, err := f.db.ExecContext(t.Context(), "UPDATE device SET deleted_at=now() WHERE id=$1", f.deviceID)
	require.NoError(t, err)
	require.Empty(t, f.status())
	require.Len(t, f.rows(), 2)
}

func TestContainerMeterCaptureStatusCountsHoursWithoutReadingAndDecreases(t *testing.T) {
	f := newMeterHourFixture(t)
	start := f.hour.Add(-time.Hour)
	f.startHoldAt(start)

	// Hour A: the counter decreases in the hour. Hour B: no reading.
	// Hour C: the first reading is lower than the last reading of hour A.
	f.sample(start.Add(5*time.Minute), new(100.0))
	f.sample(start.Add(50*time.Minute), new(90.0))
	f.sample(f.hour.Add(10*time.Minute), nil)
	f.sample(f.hour.Add(70*time.Minute), new(80.0))
	f.closeAt(f.hour.Add(2 * time.Hour))

	status := f.status()
	require.Len(t, status, 1)
	require.True(t, status[0].HasReading)
	require.Equal(t, reading(80), status[0].LastReading)
	require.Zero(t, status[0].Missing)
	require.Equal(t, 1, status[0].WithoutReading)
	require.Equal(t, 2, status[0].WithDecrease, "hour C is compared with hour A, the last hour that has a reading")

	// A container whose samples have no reading has rows but no reading.
	f = newMeterHourFixture(t)
	f.sample(f.hour.Add(5*time.Minute), nil)
	f.closeAt(f.hour.Add(2 * time.Hour))
	status = f.status()
	require.Len(t, status, 1)
	require.False(t, status[0].HasReading)
	require.True(t, status[0].LastClosedHour.Time.Equal(f.hour))
	require.Equal(t, sql.NullInt32{Int32: 0, Valid: true}, status[0].LastClosedReadings)
	require.Equal(t, 1, status[0].WithoutReading)
	require.Equal(t, 1, status[0].Missing)
	require.Zero(t, status[0].WithDecrease)
}

func TestContainerMeterCaptureStatusCountsMissingHoursAndGaps(t *testing.T) {
	f := newMeterHourFixture(t)
	start := f.hour.Add(-3 * time.Hour)
	f.startHoldAt(start)

	// Five hours close. The container sends a sample in the first and the last.
	f.sample(start.Add(time.Minute), new(1.0))
	f.sample(f.hour.Add(time.Hour+time.Minute), new(2.0))
	f.closeAt(f.hour.Add(2 * time.Hour))

	status := f.status()
	require.Len(t, status, 1)
	require.Equal(t, 3, status[0].Missing)
	require.Zero(t, status[0].Gap)
	require.Zero(t, status[0].WithDecrease)
	require.True(t, status[0].CheckedFrom.Time.Equal(start))

	// An hour in a gap is not a missing hour.
	_, err := f.db.ExecContext(t.Context(), "INSERT INTO container_meter_reporting_hour_gap(from_bucket,to_bucket,reason) VALUES($1,$2,'test')",
		start.Add(time.Hour), start.Add(2*time.Hour))
	require.NoError(t, err)
	status = f.status()
	require.Equal(t, 2, status[0].Missing)
	require.Equal(t, 1, status[0].Gap)
}
