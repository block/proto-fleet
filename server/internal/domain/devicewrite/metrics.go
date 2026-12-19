package devicewrite

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/infrastructure/runtimemetrics"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
)

// Admission layers name the durable record that refused a write. Each layer has
// its own release condition; see docs/development/device-write-recovery.md.
const (
	layerFence                   = "fence"
	layerUnresolvedAttempt       = "unresolved_attempt"
	layerUnfinishedCommand       = "unfinished_command"
	layerPoolRemoval             = "pool_removal"
	layerContainerHandoff        = "container_handoff"
	layerActivationHandoff       = "activation_handoff"
	layerActivationTarget        = "activation_target"
	layerMiningGroupDeactivation = "mining_group_deactivation"
	layerMiningGroupActivation   = "mining_group_activation"
	layerFanReversal             = "fan_reversal"
	layerReservation             = "reservation"
)

// Metrics receives bounded fencing measurements. Implementations must not
// block; admission calls them while holding the device fence lock.
type Metrics interface {
	AdmissionDenied(ctx context.Context, layer, blockingCommand string)
	AttemptFinished(ctx context.Context, command, status, outcome string)
	Recovered(ctx context.Context, path, command, priorStatus string)
}

type noMetrics struct{}

func (noMetrics) AdmissionDenied(context.Context, string, string)         {}
func (noMetrics) AttemptFinished(context.Context, string, string, string) {}
func (noMetrics) Recovered(context.Context, string, string, string)       {}

var installedMetrics atomic.Pointer[Metrics]

// SetMetrics installs process-wide measurements before workers start. Services
// and free admission checks are constructed throughout the server, so they
// share one sink instead of each carrying a copy.
func SetMetrics(m Metrics) {
	if m == nil {
		m = noMetrics{}
	}
	installedMetrics.Store(&m)
}

func metrics() Metrics {
	if m := installedMetrics.Load(); m != nil {
		return *m
	}
	return noMetrics{}
}

// deny records the refusing layer and returns err unchanged. blocker names the
// blocking command type, or the fence state for the fence layer.
func deny(ctx context.Context, layer, blocker string, err error) error {
	if layer != layerFence {
		blocker = metricCommand(blocker)
	}
	metrics().AdmissionDenied(ctx, layer, blocker)
	return err
}

// metricCommand bounds label cardinality. Persisted command types include
// legacy and unclassified values; only known names pass through.
func metricCommand(command string) string {
	switch command {
	case "":
		return "none"
	case "MiningGroups":
		return command
	}
	if _, err := commandtype.FromString(command); err != nil {
		return "unclassified"
	}
	return command
}

// metricOutcome labels a finished attempt by its persisted SDK evidence.
// Dispatched ordered writes retired by firmware ordering carry no receipt.
func metricOutcome(dispatched bool, evidence *errdetails.ErrorInfo) string {
	switch {
	case !dispatched:
		return "not_dispatched"
	case evidence == nil:
		return "no_receipt"
	}
	switch evidence.GetReason() {
	case sdk.WriteNotDispatched, sdk.WriteCompleted, sdk.WriteRejected, sdk.WriteUnknown:
		return evidence.GetReason()
	}
	return "unrecognized"
}

// BlockingSampler caches a periodic summary of durable blocking records so
// metric scrapes never execute SQL.
type BlockingSampler struct {
	queries  sqlc.Querier
	mu       sync.Mutex
	snapshot []runtimemetrics.DeviceWriteBlockingRecord
}

func NewBlockingSampler(q sqlc.Querier) *BlockingSampler {
	return &BlockingSampler{queries: q}
}

func (s *BlockingSampler) Snapshot() []runtimemetrics.DeviceWriteBlockingRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot
}

// Run refreshes the snapshot until ctx ends. A failed refresh keeps the
// previous snapshot rather than reporting zero blocking records.
func (s *BlockingSampler) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("device write blocking metrics refresh failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *BlockingSampler) Refresh(ctx context.Context) error {
	rows, err := s.queries.SummarizeBlockingDeviceWrites(ctx)
	if err != nil {
		return err
	}
	snapshot := make([]runtimemetrics.DeviceWriteBlockingRecord, 0, len(rows))
	index := make(map[[3]string]int, len(rows))
	for _, r := range rows {
		command := r.Command
		if r.Layer == "attempt" {
			command = metricCommand(command)
		}
		// Normalization can merge raw command types into one label set.
		key := [3]string{r.Layer, r.State, command}
		if i, ok := index[key]; ok {
			snapshot[i].Count += r.Records
			snapshot[i].OldestAgeSeconds = max(snapshot[i].OldestAgeSeconds, r.OldestAgeSeconds)
			continue
		}
		index[key] = len(snapshot)
		snapshot = append(snapshot, runtimemetrics.DeviceWriteBlockingRecord{Layer: r.Layer, State: r.State, Command: command, Count: r.Records, OldestAgeSeconds: r.OldestAgeSeconds})
	}
	s.mu.Lock()
	s.snapshot = snapshot
	s.mu.Unlock()
	return nil
}
