package telemetry_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/domain/telemetry"
	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil/dbtest"
)

const (
	ownMiner        models.DeviceIdentifier = "own-miner"
	foreignMiner    models.DeviceIdentifier = "foreign-miner"
	unknownMiner    models.DeviceIdentifier = "unknown-miner"
	ownHashRate                             = 100.0
	foreignHashRate                         = 900.0
)

func newOrgScopeService(t *testing.T) (*telemetry.TelemetryService, *sql.DB) {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	conn := dbtest.GetTestDB(t)
	_, err := conn.ExecContext(t.Context(), `
		INSERT INTO organization (id, org_id, name) VALUES
			(1, 'telemetry-org-1', 'Telemetry org 1'),
			(2, 'telemetry-org-2', 'Telemetry org 2');
		INSERT INTO discovered_device (id, org_id, device_identifier, driver_name, ip_address, port, url_scheme, is_active) VALUES
			(1, 1, 'discovered-own-miner', 'proto', '192.0.2.10', '8080', 'http', TRUE),
			(2, 2, 'discovered-foreign-miner', 'proto', '192.0.2.20', '8080', 'http', TRUE);
		INSERT INTO device (id, org_id, discovered_device_id, device_identifier, mac_address) VALUES
			(1, 1, 1, 'own-miner', '02:00:00:00:00:10'),
			(2, 2, 2, 'foreign-miner', '02:00:00:00:00:20');
		INSERT INTO device_pairing (device_id, pairing_status, paired_at) VALUES
			(1, 'PAIRED', now() - interval '1 day'),
			(2, 'PAIRED', now() - interval '1 day');
	`)
	require.NoError(t, err)

	dataStore, err := timescaledb.NewTelemetryStore(conn, timescaledb.DefaultConfig())
	require.NoError(t, err)
	service := telemetry.NewTelemetryService(
		telemetry.Config{StalenessThreshold: time.Minute, FetchInterval: 10 * time.Second, ConcurrencyLimit: 1},
		dataStore, nil, nil, sqlstores.NewSQLDeviceStore(conn), nil,
	)
	return service, conn
}

func insertHashRate(t *testing.T, conn *sql.DB, device models.DeviceIdentifier, at time.Time, hashRate float64) {
	t.Helper()
	_, err := conn.ExecContext(t.Context(),
		`INSERT INTO device_metrics (time, device_identifier, hash_rate_hs) VALUES ($1, $2, $3)`,
		at, string(device), hashRate)
	require.NoError(t, err)
}

// hashRateSum returns the device count and the hash rate sum of a result. It
// returns zeros when the result has no hash rate metric.
func hashRateSum(result models.CombinedMetric) (int32, float64) {
	for _, metric := range result.Metrics {
		if metric.MeasurementType != models.MeasurementTypeHashrate {
			continue
		}
		for _, value := range metric.AggregatedValues {
			if value.Type == models.AggregationTypeSum {
				return metric.DeviceCount, value.Value
			}
		}
	}
	return 0, 0
}

func TestGetCombinedMetricsReadsOnlyDevicesOfTheCallerOrg(t *testing.T) {
	service, conn := newOrgScopeService(t)
	bucket := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
	insertHashRate(t, conn, ownMiner, bucket.Add(10*time.Second), ownHashRate)
	insertHashRate(t, conn, foreignMiner, bucket.Add(20*time.Second), foreignHashRate)

	read := func(t *testing.T, orgID int64, devices ...models.DeviceIdentifier) models.CombinedMetric {
		t.Helper()
		// The service rounds the end of the window down, so use a whole minute.
		start, end, slide := bucket, bucket.Add(time.Minute), time.Minute
		result, err := service.GetCombinedMetrics(t.Context(), models.CombinedMetricsQuery{
			OrganizationID:   orgID,
			DeviceIDs:        devices,
			MeasurementTypes: []models.MeasurementType{models.MeasurementTypeHashrate},
			AggregationTypes: []models.AggregationType{models.AggregationTypeSum},
			TimeRange:        models.TimeRange{StartTime: &start, EndTime: &end},
			SlideInterval:    &slide,
		})
		require.NoError(t, err)
		return result
	}

	t.Run("a device of the caller's org is read", func(t *testing.T) {
		devices, sum := hashRateSum(read(t, 1, ownMiner))

		require.Equal(t, int32(1), devices)
		require.InDelta(t, ownHashRate, sum, 0.001)
	})

	t.Run("a mixed list reads only the caller's device", func(t *testing.T) {
		devices, sum := hashRateSum(read(t, 1, foreignMiner, ownMiner))

		require.Equal(t, int32(1), devices)
		require.InDelta(t, ownHashRate, sum, 0.001)
	})

	t.Run("another org's device reads the same as an unknown device", func(t *testing.T) {
		foreign := read(t, 1, foreignMiner)
		unknown := read(t, 1, unknownMiner)

		require.Empty(t, foreign.Metrics)
		require.Equal(t, unknown, foreign)
	})

	t.Run("the owning org still reads its device", func(t *testing.T) {
		devices, sum := hashRateSum(read(t, 2, foreignMiner))

		require.Equal(t, int32(1), devices)
		require.InDelta(t, foreignHashRate, sum, 0.001)
	})
}

func TestStreamCombinedMetricsReadsOnlyDevicesOfTheCallerOrg(t *testing.T) {
	service, conn := newOrgScopeService(t)
	// The first update reads the last complete minute. Seed that minute and the
	// current one, so that the data is in the window if the minute changes
	// between the seed and the read.
	minute := time.Now().UTC().Truncate(time.Minute)
	for _, at := range []time.Time{minute.Add(-30 * time.Second), minute.Add(30 * time.Second)} {
		insertHashRate(t, conn, ownMiner, at, ownHashRate)
		insertHashRate(t, conn, foreignMiner, at.Add(time.Second), foreignHashRate)
	}

	firstUpdate := func(t *testing.T, devices ...models.DeviceIdentifier) models.CombinedMetric {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		updates, err := service.StreamCombinedMetrics(ctx, models.StreamCombinedMetricsQuery{
			OrganizationID:   1,
			DeviceIDs:        devices,
			MeasurementTypes: []models.MeasurementType{models.MeasurementTypeHashrate},
			AggregationTypes: []models.AggregationType{models.AggregationTypeSum},
			Granularity:      time.Minute,
			UpdateInterval:   time.Hour,
		})
		require.NoError(t, err)
		update, ok := <-updates
		require.True(t, ok, "the stream closed before the first update")
		return update
	}

	t.Run("a mixed list reads only the caller's device", func(t *testing.T) {
		devices, sum := hashRateSum(firstUpdate(t, foreignMiner, ownMiner))

		require.Equal(t, int32(1), devices)
		require.InDelta(t, ownHashRate, sum, 0.001)
	})

	t.Run("another org's device reads the same as an unknown device", func(t *testing.T) {
		foreign := firstUpdate(t, foreignMiner)
		unknown := firstUpdate(t, unknownMiner)

		require.Empty(t, foreign.Metrics)
		require.Equal(t, unknown, foreign)
	})
}
