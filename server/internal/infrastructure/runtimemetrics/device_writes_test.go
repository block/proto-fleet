package runtimemetrics

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDeviceWriteMetricsWithoutDatabase(t *testing.T) {
	p, err := Start(Config{Enabled: true, Address: "127.0.0.1:0"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, p.Shutdown(context.Background())) })
	m, err := p.NewDeviceWriteMetrics()
	require.NoError(t, err)
	m.AdmissionDenied(t.Context(), "unresolved_attempt", "Reboot")
	m.AttemptFinished(t.Context(), "UpdateMiningPools", "unknown", "DEVICE_WRITE_UNKNOWN")
	m.Recovered(t.Context(), "live_override", "Reboot", "unknown")
	require.NoError(t, m.ObserveBlocking(func() []DeviceWriteBlockingRecord {
		return []DeviceWriteBlockingRecord{{Layer: "pool_removal", State: "uncertain", Command: "clear", Count: 2, OldestAgeSeconds: 30}}
	}))
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Get("http://" + p.address + "/metrics")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	for _, line := range []string{
		`fleet_device_write_admission_denials_total{blocking_command="Reboot",layer="unresolved_attempt"} 1`,
		`fleet_device_write_attempts_finished_total{command="UpdateMiningPools",outcome="DEVICE_WRITE_UNKNOWN",status="unknown"} 1`,
		`fleet_device_write_recoveries_total{command="Reboot",path="live_override",prior_status="unknown"} 1`,
		`fleet_device_write_blocking_records{command="clear",layer="pool_removal",state="uncertain"} 2`,
		`fleet_device_write_blocking_oldest_age_seconds{command="clear",layer="pool_removal",state="uncertain"} 30`,
	} {
		require.Contains(t, string(body), line)
	}
}

func TestNilDeviceWriteMetricsAreNoops(t *testing.T) {
	var m *DeviceWriteMetrics
	m.AdmissionDenied(t.Context(), "fence", "reserved")
	m.AttemptFinished(t.Context(), "Reboot", "unknown", "DEVICE_WRITE_UNKNOWN")
	m.Recovered(t.Context(), "live_override", "Reboot", "unknown")
	require.NoError(t, m.ObserveBlocking(nil))
}
