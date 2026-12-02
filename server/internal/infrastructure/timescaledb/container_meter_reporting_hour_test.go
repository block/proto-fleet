package timescaledb_test

import (
	"database/sql"
	"testing"
	"time"

	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/migrations"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

const meterHourDown = "current/001117_shared_container_meter_reporting_hours.down.sql"

type meterHour struct {
	Hour                     time.Time
	Samples, Readings, Drops int
	First, Last, Min, Max    sql.NullFloat64
	FirstAt, LastAt          sql.NullTime
}

// meterHourFixture stores plant samples through the telemetry store, so the
// closer reads the same JSON that production writes.
type meterHourFixture struct {
	t        *testing.T
	db       *sql.DB
	store    *timescaledb.TimescaleTelemetryStore
	deviceID int64
	device   string
	orgID    int64
	hour     time.Time
}

func newMeterHourFixture(t *testing.T) *meterHourFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	dbSvc := testutil.NewDatabaseService(t, nil)
	store, err := timescaledb.NewTelemetryStore(dbSvc.DB, timescaledb.DefaultConfig())
	require.NoError(t, err)
	user := dbSvc.CreateSuperAdminUser()
	device := dbSvc.CreateDevice(user.OrganizationID, "proto")
	_, err = dbSvc.DB.ExecContext(t.Context(), "UPDATE discovered_device SET device_class=2 WHERE id=(SELECT discovered_device_id FROM device WHERE id=$1)", device.DatabaseID)
	require.NoError(t, err)
	// The scheduled job must not close hours while a test stores samples.
	_, err = dbSvc.DB.ExecContext(t.Context(), "SELECT alter_job(job_id,scheduled=>false) FROM timescaledb_information.jobs WHERE proc_name='container_meter_reporting_hour_job'")
	require.NoError(t, err)
	f := &meterHourFixture{t: t, db: dbSvc.DB, store: store, deviceID: device.DatabaseID, device: device.ID, orgID: user.OrganizationID,
		hour: time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)}
	f.startHoldAt(f.hour)
	return f
}

// A new database starts its hold at the next full hour. Tests move the start
// back so that hours with samples are inside the hold.
func (f *meterHourFixture) startHoldAt(at time.Time) {
	f.t.Helper()
	_, err := f.db.ExecContext(f.t.Context(), "UPDATE container_meter_reporting_hour_control SET hold_started_at=$1,closed_through=$1", at)
	require.NoError(f.t, err)
}

func (f *meterHourFixture) sample(at time.Time, plant *float64, pdus ...sdk.ContainerPowerDistribution) {
	f.t.Helper()
	f.sampleInSnapshot(at, at, plant, pdus...)
}

// sampleInSnapshot stores a plant sample whose meter time is not the snapshot
// time. The store accepts a snapshot only when it is newer than the last one,
// so a late plant sample must arrive in a new snapshot.
func (f *meterHourFixture) sampleInSnapshot(snapshotAt, plantAt time.Time, plant *float64, pdus ...sdk.ContainerPowerDistribution) {
	f.t.Helper()
	require.NoError(f.t, f.store.StoreDeviceMetrics(f.t.Context(), modelsV2.DeviceMetrics{
		DeviceIdentifier: f.device,
		Timestamp:        snapshotAt,
		Health:           modelsV2.HealthHealthyActive,
		Container:        &sdk.ContainerSnapshot{ObservedAt: snapshotAt, Plant: &sdk.ContainerPlant{ObservedAt: plantAt, ActiveEnergyKWh: plant, PowerDistributions: pdus}},
	}))
	var stored int
	require.NoError(f.t, f.db.QueryRowContext(f.t.Context(), "SELECT count(*) FROM container_plant_metrics WHERE device_id=$1 AND time=$2", f.deviceID, plantAt).Scan(&stored))
	require.Equal(f.t, 1, stored, "the store keeps the plant sample")
}

// close runs the closer without a grace period, so each hour that has ended is closed.
func (f *meterHourFixture) close() int {
	f.t.Helper()
	var written int
	require.NoError(f.t, f.db.QueryRowContext(f.t.Context(), "SELECT container_meter_reporting_hour_close(clock_timestamp(),INTERVAL '0')").Scan(&written))
	return written
}

// closeAt closes the hours that ended at or before asOf, so the result does not
// depend on the time of the call.
func (f *meterHourFixture) closeAt(asOf time.Time) {
	f.t.Helper()
	_, err := f.db.ExecContext(f.t.Context(), "SELECT container_meter_reporting_hour_close($1,INTERVAL '0')", asOf)
	require.NoError(f.t, err)
}

func (f *meterHourFixture) rows() []meterHour {
	f.t.Helper()
	rows, err := f.db.QueryContext(f.t.Context(), `SELECT bucket,sample_count,reading_count,decrease_count,
		first_reading_kwh,last_reading_kwh,min_reading_kwh,max_reading_kwh,first_reading_at,last_reading_at
		FROM container_meter_reporting_hour
		WHERE organization_id=$1 AND device_id=$2 AND device_identifier=$3
		ORDER BY bucket`, f.orgID, f.deviceID, f.device)
	require.NoError(f.t, err)
	defer rows.Close()
	var out []meterHour
	for rows.Next() {
		var r meterHour
		require.NoError(f.t, rows.Scan(&r.Hour, &r.Samples, &r.Readings, &r.Drops, &r.First, &r.Last, &r.Min, &r.Max, &r.FirstAt, &r.LastAt))
		r.Hour, r.FirstAt.Time, r.LastAt.Time = r.Hour.UTC(), r.FirstAt.Time.UTC(), r.LastAt.Time.UTC()
		out = append(out, r)
	}
	require.NoError(f.t, rows.Err())
	return out
}

func reading(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: true} }
func readingAt(at time.Time) sql.NullTime {
	return sql.NullTime{Time: at, Valid: true}
}

func pdu(id string, energy *float64) sdk.ContainerPowerDistribution {
	return sdk.ContainerPowerDistribution{ComponentID: id, ActiveEnergyKWh: energy}
}

func TestContainerMeterHoursKeepCounterReadingsForEachClosedHour(t *testing.T) {
	f := newMeterHourFixture(t)
	at := func(minutes int) time.Time { return f.hour.Add(time.Duration(minutes) * time.Minute) }

	// The facility counter rises, has one sample without a value, and goes
	// down one time. The hold does not keep the PDU counter.
	f.sample(at(5), new(100.0), pdu("pdu-1", new(10.0)))
	f.sample(at(20), new(110.0), pdu("pdu-1", new(12.0)))
	f.sample(at(30), nil)
	f.sample(at(40), new(90.0))
	f.sample(at(55), new(120.0))
	// In the next hour the facility counter is zero, which is a reading.
	f.sample(at(70), new(0.0))

	require.Equal(t, 2, f.close())
	next := f.hour.Add(time.Hour)
	require.Equal(t, []meterHour{
		{Hour: f.hour, Samples: 5, Readings: 4, Drops: 1,
			First: reading(100), Last: reading(120), Min: reading(90), Max: reading(120), FirstAt: readingAt(at(5)), LastAt: readingAt(at(55))},
		{Hour: next, Samples: 1, Readings: 1,
			First: reading(0), Last: reading(0), Min: reading(0), Max: reading(0), FirstAt: readingAt(at(70)), LastAt: readingAt(at(70))},
	}, f.rows())
	closed := f.rows()

	var closedThrough time.Time
	var succeeded sql.NullTime
	require.NoError(t, f.db.QueryRowContext(t.Context(), "SELECT closed_through,last_success_at FROM container_meter_reporting_hour_control").Scan(&closedThrough, &succeeded))
	require.False(t, closedThrough.Before(f.hour.Add(2*time.Hour)), "the closer closes each hour that has ended")
	require.True(t, succeeded.Valid)

	// A second run has no new hour, and a late sample does not change a closed hour.
	f.sampleInSnapshot(at(75), at(30).Add(time.Second), new(105.0))
	require.Zero(t, f.close())
	require.Equal(t, closed, f.rows())
}

func TestContainerMeterHoursAreAppendOnly(t *testing.T) {
	f := newMeterHourFixture(t)
	f.sample(f.hour.Add(time.Minute), new(1.0))
	require.Equal(t, 1, f.close())
	for _, statement := range []string{
		"UPDATE container_meter_reporting_hour SET sample_count=2",
		"DELETE FROM container_meter_reporting_hour",
		"TRUNCATE container_meter_reporting_hour",
		"DELETE FROM container_meter_reporting_hour_gap",
	} {
		_, err := f.db.ExecContext(t.Context(), statement)
		require.ErrorContains(t, err, "container meter reporting evidence is append-only", statement)
	}

	// Evidence stays when the device and its plant samples are removed.
	_, err := f.db.ExecContext(t.Context(), "DELETE FROM container_plant_metrics WHERE device_id=$1", f.deviceID)
	require.NoError(t, err)
	require.Len(t, f.rows(), 1)

	down, err := migrations.Current.ReadFile(meterHourDown)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), string(down))
	require.ErrorContains(t, err, "container meter reporting evidence exists")
}

func TestContainerMeterHourCloserRecordsAGapWhenSamplesHaveExpired(t *testing.T) {
	f := newMeterHourFixture(t)
	f.startHoldAt(f.hour.Add(-40 * 24 * time.Hour))
	f.sample(f.hour.Add(time.Minute), new(1.0))

	// One run closes at most 24 hours after the gap, so the recent sample is not reached yet.
	require.Zero(t, f.close())
	var from, to, closedThrough time.Time
	var reason string
	require.NoError(t, f.db.QueryRowContext(t.Context(), "SELECT from_bucket,to_bucket,reason FROM container_meter_reporting_hour_gap").Scan(&from, &to, &reason))
	require.NoError(t, f.db.QueryRowContext(t.Context(), "SELECT closed_through FROM container_meter_reporting_hour_control").Scan(&closedThrough))
	require.True(t, from.Equal(f.hour.Add(-40*24*time.Hour)))
	require.WithinDuration(t, f.hour.Add(2*time.Hour-28*24*time.Hour), to, time.Hour)
	require.Equal(t, "closer fell behind past the lookback", reason)
	require.True(t, closedThrough.Equal(to.Add(24*time.Hour)))

	for _, call := range []string{
		"SELECT container_meter_reporting_hour_close(clock_timestamp(),INTERVAL '-1 minute')",
		"SELECT container_meter_reporting_hour_close(clock_timestamp(),INTERVAL '0',INTERVAL '29 days')",
		"SELECT container_meter_reporting_hour_close(clock_timestamp(),INTERVAL '0',INTERVAL '28 days',0)",
		// A lookback that is not an hour longer than the grace would record
		// an hour as a gap before the hour can close.
		"SELECT container_meter_reporting_hour_close(clock_timestamp(),INTERVAL '30 minutes',INTERVAL '15 minutes')",
		"SELECT container_meter_reporting_hour_close(clock_timestamp(),INTERVAL '30 minutes',INTERVAL '89 minutes')",
	} {
		_, err := f.db.ExecContext(t.Context(), call)
		require.Error(t, err, call)
	}
	var gaps int
	require.NoError(t, f.db.QueryRowContext(t.Context(), "SELECT count(*) FROM container_meter_reporting_hour_gap").Scan(&gaps))
	require.Equal(t, 1, gaps, "a rejected call records no gap")
	_, err := f.db.ExecContext(t.Context(), "SELECT container_meter_reporting_hour_close(clock_timestamp(),INTERVAL '30 minutes',INTERVAL '90 minutes')")
	require.NoError(t, err)
}

// The closer writes the gap table and then the hour table. A rollback that
// locks the hour table first can deadlock with a closer that is between the
// two. The rollback must wait for the closer.
func TestContainerMeterHourRollbackWaitsForARunningCloser(t *testing.T) {
	f := newMeterHourFixture(t)
	down, err := migrations.Current.ReadFile(meterHourDown)
	require.NoError(t, err)

	// This transaction does the steps of a closer that is behind: it locks
	// the control row, writes a gap, and then writes an hour.
	closer, err := f.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = closer.Rollback() }()
	_, err = closer.ExecContext(t.Context(), "SELECT 1 FROM container_meter_reporting_hour_control WHERE singleton FOR UPDATE")
	require.NoError(t, err)
	_, err = closer.ExecContext(t.Context(), "INSERT INTO container_meter_reporting_hour_gap(from_bucket,to_bucket,reason) VALUES($1,$2,'test')", f.hour.Add(-time.Hour), f.hour)
	require.NoError(t, err)

	rollback := make(chan error, 1)
	go func() {
		_, err := f.db.ExecContext(t.Context(), string(down))
		rollback <- err
	}()
	require.Eventually(t, func() bool {
		var waiting int
		err := f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid=l.relation
			WHERE NOT l.granted AND c.relname LIKE 'container_meter_reporting_hour%'`).Scan(&waiting)
		return err == nil && waiting > 0
	}, 10*time.Second, 20*time.Millisecond, "the rollback waits for a lock")

	_, err = closer.ExecContext(t.Context(), `INSERT INTO container_meter_reporting_hour(organization_id,device_id,device_identifier,
		bucket,sample_count,reading_count,decrease_count) VALUES($1,$2,$3,$4,1,0,0)`, f.orgID, f.deviceID, f.device, f.hour)
	require.NoError(t, err, "the closer completes while the rollback waits")
	require.NoError(t, closer.Commit())
	require.ErrorContains(t, <-rollback, "container meter reporting evidence exists")
}

func TestContainerMeterHourStaysOpenForTheDefaultGrace(t *testing.T) {
	f := newMeterHourFixture(t)
	closeAt := func(asOf time.Time) int {
		t.Helper()
		var written int
		require.NoError(t, f.db.QueryRowContext(t.Context(), "SELECT container_meter_reporting_hour_close($1)", asOf).Scan(&written))
		return written
	}
	f.sample(f.hour.Add(5*time.Minute), new(100.0))

	// Ten minutes after the end of the hour, the hour is not closed.
	require.Zero(t, closeAt(f.hour.Add(70*time.Minute)))
	require.Empty(t, f.rows())

	// A sample for the hour arrives late. After 30 minutes the hour closes with it.
	f.sampleInSnapshot(f.hour.Add(75*time.Minute), f.hour.Add(55*time.Minute), new(130.0))
	require.Zero(t, closeAt(f.hour.Add(89*time.Minute)))
	require.Equal(t, 1, closeAt(f.hour.Add(91*time.Minute)))
	rows := f.rows()
	require.Len(t, rows, 1)
	require.Equal(t, 2, rows[0].Readings)
	require.Equal(t, reading(130), rows[0].Last)
}

func TestContainerMeterHourJobIsScheduledAndCanBeDisabled(t *testing.T) {
	f := newMeterHourFixture(t)
	var enabled bool
	var schedule string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT (config->>'enabled')::boolean,schedule_interval::text
		FROM timescaledb_information.jobs WHERE proc_name='container_meter_reporting_hour_job'`).Scan(&enabled, &schedule))
	require.True(t, enabled)
	require.Equal(t, "00:15:00", schedule)

	f.sample(f.hour.Add(time.Minute), new(1.0))
	_, err := f.db.ExecContext(t.Context(), `CALL container_meter_reporting_hour_job(0,'{"enabled":false,"grace":"0"}')`)
	require.NoError(t, err)
	require.Empty(t, f.rows())
	// A config with no grace uses the default. The hour ended more than one hour ago.
	_, err = f.db.ExecContext(t.Context(), `CALL container_meter_reporting_hour_job(0,'{"enabled":true}')`)
	require.NoError(t, err)
	require.Len(t, f.rows(), 1)

	// An empty hold can be rolled back. The status view goes first, as in
	// the migration sequence.
	empty := newMeterHourFixture(t)
	for _, file := range []string{meterStatusDown, meterHourDown} {
		down, err := migrations.Current.ReadFile(file)
		require.NoError(t, err)
		_, err = empty.db.ExecContext(t.Context(), string(down))
		require.NoError(t, err, file)
	}
	var remains bool
	require.NoError(t, empty.db.QueryRowContext(t.Context(), "SELECT to_regclass('container_meter_reporting_hour') IS NOT NULL").Scan(&remains))
	require.False(t, remains)
}
