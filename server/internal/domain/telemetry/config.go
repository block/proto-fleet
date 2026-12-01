package telemetry

import (
	"time"
)

const defaultMetricTimeout = 8 * time.Second

type Config struct {
	StalenessThreshold       time.Duration `help:"Time between regular telemetry polls for a device. The minimum time after an update is STALENESS_THRESHOLD minus FETCH_INTERVAL. Must be greater than FETCH_INTERVAL." default:"20s" env:"STALENESS_THRESHOLD"`
	FetchInterval            time.Duration `help:"Delay before the telemetry scheduler retries a device. Also determines the minimum time after an update. Must be less than STALENESS_THRESHOLD." default:"5s" env:"FETCH_INTERVAL"`
	ConcurrencyLimit         int           `help:"Maximum number of concurrent telemetry fetch operations." default:"1500" env:"CONCURRENCY_LIMIT"`
	MetricTimeout            time.Duration `help:"Timeout for telemetry measurements from miners." default:"8s" env:"METRIC_TIMEOUT"`
	DevicePollInterval       time.Duration `help:"Interval at which to poll for new paired devices." default:"10m" env:"DEVICE_POLL_INTERVAL"`
	NewDeviceLookback        time.Duration `help:"Lookback period for new devices to consider for telemetry." default:"10m" env:"NEW_DEVICE_LOOKBACK"`
	DeviceStatusPollInterval time.Duration `help:"Interval at which to poll for device status updates." default:"10s" env:"DEVICE_STATUS_POLL_INTERVAL"`
	StatusFlushInterval      time.Duration `help:"Interval at which to flush accumulated status updates to DB. Longer intervals batch more updates together." default:"1s" env:"STATUS_FLUSH_INTERVAL"`
	StateSnapshotInterval    time.Duration `help:"Interval at which to write per-device miner state snapshots powering the uptime chart." default:"60s" env:"STATE_SNAPSHOT_INTERVAL"`
}
