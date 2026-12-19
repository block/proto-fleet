package runtimemetrics

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// DeviceWriteMetrics records where write fencing blocks or releases work.
// Callers supply only application-defined layer, command, status and outcome
// values, never device, attempt or organization IDs.
type DeviceWriteMetrics struct {
	meter     metric.Meter
	denials   metric.Int64Counter
	finished  metric.Int64Counter
	recovered metric.Int64Counter
}

func (p *Provider) NewDeviceWriteMetrics() (*DeviceWriteMetrics, error) {
	m := p.Meter()
	denials, e1 := m.Int64Counter("fleet_device_write_admission_denials")
	finished, e2 := m.Int64Counter("fleet_device_write_attempts_finished")
	recovered, e3 := m.Int64Counter("fleet_device_write_recoveries")
	if err := errors.Join(e1, e2, e3); err != nil {
		return nil, err
	}
	return &DeviceWriteMetrics{m, denials, finished, recovered}, nil
}

// AdmissionDenied counts one refused admission check. A single user action
// can be checked more than once, for example at review and at confirmation.
func (m *DeviceWriteMetrics) AdmissionDenied(ctx context.Context, layer, blockingCommand string) {
	if m != nil {
		m.denials.Add(ctx, 1, metric.WithAttributes(attribute.String("layer", layer), attribute.String("blocking_command", blockingCommand)))
	}
}

func (m *DeviceWriteMetrics) AttemptFinished(ctx context.Context, command, status, outcome string) {
	if m != nil {
		m.finished.Add(ctx, 1, metric.WithAttributes(attribute.String("command", command), attribute.String("status", status), attribute.String("outcome", outcome)))
	}
}

func (m *DeviceWriteMetrics) Recovered(ctx context.Context, path, command, priorStatus string) {
	if m != nil {
		m.recovered.Add(ctx, 1, metric.WithAttributes(attribute.String("path", path), attribute.String("command", command), attribute.String("prior_status", priorStatus)))
	}
}

// DeviceWriteBlockingRecord summarizes durable records that can block writes.
type DeviceWriteBlockingRecord struct {
	Layer            string
	State            string
	Command          string
	Count            int64
	OldestAgeSeconds float64
}

// ObserveBlocking reports the most recent snapshot. The callback must return
// cached values; it runs during a scrape and must not execute SQL.
func (m *DeviceWriteMetrics) ObserveBlocking(snapshot func() []DeviceWriteBlockingRecord) error {
	if m == nil {
		return nil
	}
	count, e1 := m.meter.Int64ObservableGauge("fleet_device_write_blocking_records")
	age, e2 := m.meter.Float64ObservableGauge("fleet_device_write_blocking_oldest_age_seconds")
	if err := errors.Join(e1, e2); err != nil {
		return err
	}
	_, err := m.meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		for _, r := range snapshot() {
			labels := metric.WithAttributes(attribute.String("layer", r.Layer), attribute.String("state", r.State), attribute.String("command", r.Command))
			o.ObserveInt64(count, r.Count, labels)
			o.ObserveFloat64(age, r.OldestAgeSeconds, labels)
		}
		return nil
	}, count, age)
	if err != nil {
		return fmt.Errorf("register device write blocking metrics: %w", err)
	}
	return nil
}
