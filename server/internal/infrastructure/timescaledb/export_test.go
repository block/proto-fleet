package timescaledb

import "time"

// SetNowForTest pins the wall time that places the daily tail boundary.
func (s *TimescaleTelemetryStore) SetNowForTest(now time.Time) {
	s.now = func() time.Time { return now }
}
