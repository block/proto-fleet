/*
Package telemetry collects and stores metrics from mining devices.

# Architecture Overview

The telemetry system uses a producer-consumer pattern with three main components:

	┌─────────────────────┐
	│ gatherMetricsRoutine│ (producer)
	│ - Polls scheduler   │
	│ - Sends to tasks    │
	└─────────┬───────────┘
	          │
	          ▼
	   ┌──────────────┐
	   │ tasks channel│
	   └──────┬───────┘
	          │
	          ▼
	┌─────────────────────┐
	│ workers (N parallel)│ (consumer/producer)
	│ - Fetch from miner  │
	│ - Send to results   │
	└─────────┬───────────┘
	          │
	          ▼
	  ┌───────────────┐
	  │ statusResults │
	  │    channel    │
	  └───────┬───────┘
	          │
	          ▼
	┌─────────────────────┐
	│ statusWriterRoutine │ (consumer)
	│ - Batches updates   │
	│ - Writes to DB      │
	│ - Updates status    │
	└─────────────────────┘

# Component Details

workers: A pool of goroutines (sized by ConcurrencyLimit) that fetch
telemetry and status from individual miners. Each worker pulls a device
from the tasks channel, makes network calls to the miner, stores telemetry
in TimescaleDB, and sends the status result to statusResults. Workers are
simple and stateless - no batching logic.

statusWriterRoutine: A single goroutine that collects status updates from
all workers and batches them for efficient DB writes. It flushes on a
configurable interval (StatusFlushInterval) or when the context is
cancelled. After writing, it updates the in-memory status cache used by
the recovery polling loop.

statusPollingRoutine: A separate routine that periodically checks failed
devices (those removed from the main scheduler after too many failures).
This allows devices to recover and rejoin the telemetry collection when
they come back online.

# Design Rationale

The architecture separates network I/O (inherently per-device) from DB
writes (benefits from batching). This avoids the "too many connections"
problem that occurs when each worker maintains its own DB connection for
individual writes. Instead, all DB writes flow through a single routine
that batches them efficiently.
*/
package telemetry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	fm "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	mm "github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/pairing"
	stores "github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	"github.com/block/proto-fleet/server/internal/runtimejobs"
)

const (
	// Default intervals
	defaultStatusUpdateInterval  = 1 * time.Second
	defaultFetchInterval         = 5 * time.Second
	pollDispatchInterval         = 250 * time.Millisecond
	defaultDevicePollInterval    = 10 * time.Minute
	defaultHeartbeatInterval     = 30 * time.Second
	defaultStatusPollingInterval = 10 * time.Second

	// resultsChannelBuffer: status results from workers before batch DB writes.
	// All workers (ConcurrencyLimit) write here concurrently, so it needs headroom
	// to avoid blocking workers while statusWriterRoutine flushes to DB.
	resultsChannelBuffer = 5000

	// Batch limits
	maxStatusBatchSize  = 500
	maxMetricsBatchSize = 2000
	// Bound overdue work while leaving headroom for 50,000 devices polled every 20 seconds.
	maxPollCheckoutSize = 1500

	// Default status flush interval if not configured.
	defaultStatusFlushInterval = 1 * time.Second

	// Default metrics flush interval if not configured.
	defaultMetricsFlushInterval = 1 * time.Second

	defaultStateSnapshotInterval = 60 * time.Second
	fleetRollupInterval          = 30 * time.Second
	fleetRollupMaxBucketsPerTick = 40
	fleetRollupBackfillFloor     = 6 * time.Hour
	fleetRollupRewriteBuckets    = models.FleetMetricRollupRawTailBuckets

	// Context timeouts
	shutdownFlushTimeout = 5 * time.Second
)

var errTelemetryServiceInactive = errors.New("telemetry service is inactive or stopping")

const (
	defaultUpdateInterval = 1 * time.Minute

	// Page size for combined metrics query
	defaultCombinedMetricsPageSize = 100

	// combinedMetricsQuantum aligns combined-metrics time bounds before
	// singleflight keying: EndTime rounds down to this quantum and StartTime
	// shifts by the same delta. Clients stamp bounds from Date.now(), so raw
	// bounds never collide across viewers; quantized ones do. Worst case a
	// follower sees data under 15s stale, invisible at dashboard granularity.
	combinedMetricsQuantum = 15 * time.Second

	// combinedMetricsQuantizeMinInterval gates quantization: only queries whose
	// SlideInterval (bucket size) is at least this get coarsened, keeping the
	// sub-quantum shift confined to partial edge buckets. Finer queries keep
	// their exact bounds and coalesce only when identical. The dashboard's
	// smallest granularity is 90s, so its queries always quantize.
	combinedMetricsQuantizeMinInterval = time.Minute

	// combinedMetricsFlightTimeout bounds the shared singleflight query, which
	// runs detached from any individual caller's context. The store already
	// caps each query at its QueryTimeout but that config is not visible at
	// this layer, so mirror the largest configured value (90s in the Pi-class
	// host profiles) plus headroom; this exists only to avoid leaking the
	// flight goroutine if a connection wedges.
	combinedMetricsFlightTimeout = 95 * time.Second
)

//go:generate go run go.uber.org/mock/mockgen -source=service.go -destination=mocks/mock_service.go -package=mock UpdateScheduler,TelemetryDataStore,MinerGetter,CachedMinerGetter
type UpdateScheduler interface {
	AddNewDevices(ctx context.Context, deviceID ...models.DeviceIdentifier) error
	AddDevices(ctx context.Context, devices ...models.Device) error
	RequeueDevices(ctx context.Context, devices ...models.Device) error
	RestoreDevices(ctx context.Context, devices ...models.Device) error
	DeferDevices(ctx context.Context, devices ...models.Device) error
	AddFailedDevices(ctx context.Context, devices ...models.Device) error
	FetchDue(ctx context.Context, now time.Time, limit int) ([]models.Device, error)
	RemoveDevices(ctx context.Context, deviceID ...models.DeviceIdentifier) error
	IsFailedDevice(ctx context.Context, deviceID models.DeviceIdentifier) (bool, time.Time, error)
}

type TelemetryDataStore interface {
	StoreDeviceMetrics(ctx context.Context, data ...modelsV2.DeviceMetrics) error
	GetLatestDeviceMetricsBatch(ctx context.Context, deviceIDs []models.DeviceIdentifier) (map[models.DeviceIdentifier]modelsV2.DeviceMetrics, error)
	GetTimeSeriesTelemetry(ctx context.Context, query models.TimeSeriesTelemetryQuery) ([]modelsV2.DeviceMetrics, error)
	StreamTelemetryUpdates(ctx context.Context, query models.StreamQuery) (<-chan models.TelemetryUpdate, error)
	GetCombinedMetrics(ctx context.Context, query models.CombinedMetricsQuery) (models.CombinedMetric, error)
	InsertMinerStateSnapshot(ctx context.Context, at time.Time) error
	UpsertFleetMetricRollups(ctx context.Context, startTime, endTime time.Time) error
	GetLatestFleetMetricRollupBucket(ctx context.Context) (time.Time, error)
	Ping(ctx context.Context) error
}

type MinerGetter interface {
	GetMinerFromDeviceIdentifier(ctx context.Context, deviceIdentifier models.DeviceIdentifier) (interfaces.Miner, error)
}

// CachedMinerGetter extends MinerGetter with cache invalidation. Services that
// both fetch miners and need to evict stale handles should use this interface.
type CachedMinerGetter interface {
	MinerGetter
	// InvalidateMiner removes the cached miner handle for the given device identifier.
	// Call this when an auth error occurs so the next lookup fetches fresh credentials.
	InvalidateMiner(deviceIdentifier models.DeviceIdentifier)
}

type deviceResult struct {
	device     models.Device
	metrics    modelsV2.DeviceMetrics
	metricsErr error
	// status and hasStatus are set when metricsErr == nil.
	// hasStatus is false for HealthHealthyInactive; see healthStatusToMinerStatus.
	status     mm.MinerStatus
	hasStatus  bool
	orgID      int64
	siteID     int64
	driverName string
}

// statusResult represents a status update result from a worker.
type statusResult struct {
	deviceIdentifier models.DeviceIdentifier
	status           mm.MinerStatus
	offlineConfirmed bool
	orgID            int64
	siteID           int64
	driverName       string
}

type flushRequest struct {
	deviceID *models.DeviceIdentifier
	done     chan error
}

type statusFlushResult struct {
	err     error
	devices map[models.DeviceIdentifier]bool
}

func (r statusFlushResult) errorForDevice(deviceID *models.DeviceIdentifier) error {
	if deviceID == nil {
		return r.err
	}
	if r.devices[*deviceID] {
		return r.err
	}
	return nil
}

func mergeStatusFlushResults(results ...statusFlushResult) statusFlushResult {
	merged := statusFlushResult{devices: make(map[models.DeviceIdentifier]bool)}
	for _, result := range results {
		merged.err = errors.Join(merged.err, result.err)
		for deviceID := range result.devices {
			merged.devices[deviceID] = true
		}
	}
	if len(merged.devices) == 0 {
		merged.devices = nil
	}
	return merged
}

type metricsFlushResult struct {
	err          error
	deviceErrors map[models.DeviceIdentifier]error
}

func (r metricsFlushResult) errorForDevice(deviceID *models.DeviceIdentifier) error {
	if deviceID == nil {
		return r.err
	}
	return r.deviceErrors[*deviceID]
}

func recordMetricsFailure(r *metricsFlushResult, batch []modelsV2.DeviceMetrics, err error) {
	r.err = errors.Join(r.err, err)
	for _, m := range batch {
		deviceID := models.DeviceIdentifier(m.DeviceIdentifier)
		r.deviceErrors[deviceID] = errors.Join(r.deviceErrors[deviceID], err)
	}
}

// storeDeviceMetricsIsolatingFailures writes batch in one transaction. Failed
// ordinary batches are bisected to isolate bad samples. If both halves fail,
// each row is tried once. Batches containing containers retry in input order so
// newer inventory watermarks cannot suppress older samples during recovery.
// Timeouts, cancellation, and connection failures stop retries.
func (s *TelemetryService) storeDeviceMetricsIsolatingFailures(ctx context.Context, batch []modelsV2.DeviceMetrics, result *metricsFlushResult) {
	err := s.telemetryDataStore.StoreDeviceMetrics(ctx, batch...)
	s.isolateMetricsFailure(ctx, batch, err, result)
}

func stopMetricsRetries(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || db.IsFailoverPostgresError(err)
}

func (s *TelemetryService) isolateMetricsFailure(ctx context.Context, batch []modelsV2.DeviceMetrics, err error, result *metricsFlushResult) {
	if err == nil {
		return
	}
	if len(batch) == 1 || stopMetricsRetries(ctx, err) {
		slog.Error("metrics batch write failed, not retrying", "count", len(batch), "error", err)
		recordMetricsFailure(result, batch, err)
		return
	}

	if slices.ContainsFunc(batch, func(m modelsV2.DeviceMetrics) bool { return m.Container != nil }) {
		slog.Warn("metrics batch write failed, retrying in order", "count", len(batch), "error", err)
		s.storeFailedMetricsIndividually(ctx, batch, err, result)
		return
	}

	slog.Warn("metrics batch write failed, retrying in halves", "count", len(batch), "error", err)
	mid := len(batch) / 2
	left, right := batch[:mid], batch[mid:]
	leftErr := s.telemetryDataStore.StoreDeviceMetrics(ctx, left...)
	rightErr := ctx.Err()
	if rightErr == nil {
		rightErr = s.telemetryDataStore.StoreDeviceMetrics(ctx, right...)
	}
	if leftErr != nil && rightErr != nil {
		s.storeFailedMetricsIndividually(ctx, left, leftErr, result)
		s.storeFailedMetricsIndividually(ctx, right, rightErr, result)
		return
	}
	s.isolateMetricsFailure(ctx, left, leftErr, result)
	s.isolateMetricsFailure(ctx, right, rightErr, result)
}

func (s *TelemetryService) storeFailedMetricsIndividually(ctx context.Context, batch []modelsV2.DeviceMetrics, err error, result *metricsFlushResult) {
	if len(batch) == 1 || stopMetricsRetries(ctx, err) {
		s.isolateMetricsFailure(ctx, batch, err, result)
		return
	}
	for i := range batch {
		if err := ctx.Err(); err != nil {
			recordMetricsFailure(result, batch[i:], err)
			return
		}
		err := s.telemetryDataStore.StoreDeviceMetrics(ctx, batch[i])
		if err != nil && stopMetricsRetries(ctx, err) {
			recordMetricsFailure(result, batch[i:], err)
			return
		}
		s.isolateMetricsFailure(ctx, batch[i:i+1], err, result)
	}
}

func mergeMetricsFlushResults(results ...metricsFlushResult) metricsFlushResult {
	merged := metricsFlushResult{deviceErrors: make(map[models.DeviceIdentifier]error)}
	for _, result := range results {
		merged.err = errors.Join(merged.err, result.err)
		for deviceID, err := range result.deviceErrors {
			merged.deviceErrors[deviceID] = errors.Join(merged.deviceErrors[deviceID], err)
		}
	}
	if len(merged.deviceErrors) == 0 {
		merged.deviceErrors = nil
	}
	return merged
}

type inFlightKind string

const (
	inFlightKindFullTelemetry inFlightKind = "full_telemetry"
	inFlightKindStatusOnly    inFlightKind = "status_only"
	// inFlightKindRefresh marks a RefreshDevice claim. It runs the same full
	// collection path but is not joinable by samplers, keeping the
	// RefreshDevice contract opaque (see sampling.go).
	inFlightKindRefresh inFlightKind = "refresh"
	// inFlightKindSample marks a read-only direct sample (see sampling.go).
	inFlightKindSample inFlightKind = "sample"
)

// metricsResult holds device metrics queued by a worker for batch DB writes.
type metricsResult struct {
	deviceID   models.DeviceIdentifier
	orgID      int64
	siteID     int64
	driverName string
	metrics    modelsV2.DeviceMetrics
}

type telemetryResults struct {
	status  chan statusResult
	metrics chan metricsResult
}

type TelemetryService struct {
	config             Config
	updateScheduler    UpdateScheduler
	telemetryDataStore TelemetryDataStore
	minerManager       CachedMinerGetter
	deviceStore        stores.DeviceStore
	errorPoller        ErrorPoller
	metricsObserver    *metricsObserver
	// Keep paired-device reloads and scheduler changes in one order. A reload
	// started before revocation must finish admitting devices before cleanup.
	membershipMu sync.Mutex
	lifecycleMu  sync.Mutex
	activation   *telemetryActivation
	// devicesForStatusPolling tracks all paired devices that need periodic status checks.
	// This ensures failed devices (removed from scheduler after MaxConsecutiveFailures)
	// continue to be polled for status so they can recover when they come back online.
	devicesForStatusPolling sync.Map
	// awaitingInitialTelemetry tracks newly paired devices until the scheduler
	// dispatches their first full telemetry task. Status polling must not bypass
	// the scheduler's initial admission spread for these devices.
	awaitingInitialTelemetry sync.Map
	// lastKnownStatuses tracks the most recent status written to DB for each device.
	// Used by status polling to avoid re-polling healthy devices.
	lastKnownStatuses sync.Map // map[DeviceIdentifier]MinerStatus
	lastKnownFirmware sync.Map // map[DeviceIdentifier]string
	// lastDefaultPwActive caches the last-seen default-password flag per device so
	// the poll only checks for a pairing-status change on transitions, not every poll.
	lastDefaultPwActive sync.Map // map[DeviceIdentifier]bool
	// lastReconciledBoot records successfully cleared reboot requirements.
	// That boot cannot satisfy a later firmware upload's reboot boundary.
	lastReconciledBoot sync.Map // map[DeviceIdentifier]time.Time
	// firmwareStatusPending records whether the status writer last read each
	// device's stored status as UPDATING or REBOOT_REQUIRED. Reboot
	// reconciliation skips the database for devices last read in any other status.
	firmwareStatusPending sync.Map // map[DeviceIdentifier]bool
	// inFlight tracks devices currently claimed for processing (scheduled
	// full telemetry, status-only recovery, RefreshDevice, or a direct
	// sample). Values are *inFlightEntry carrying the fleetd-owned flight
	// start plus metrics-ready and claim-complete signals so read-only
	// samplers can join or wait out a flight (see sampling.go). Claim
	// holders are the only releasers.
	inFlight sync.Map // map[DeviceIdentifier]*inFlightEntry
	// retainedSamples holds the most recent successful metrics sample per
	// device (with its fleetd-owned flight start) for short-window reuse by
	// SampleDeviceMetrics. See sampling.go.
	retainedSamples sync.Map // map[DeviceIdentifier]*retainedSample
	// sampleGenerations invalidate flights admitted before a device removal,
	// preventing their eventual completion from reaching samplers or
	// repopulating retention. Each device has an independent lock that
	// linearizes invalidation with successful sample publication.
	sampleGenerations sync.Map // map[DeviceIdentifier]*sampleGenerationState
	// combinedMetricsSingle collapses identical concurrent GetCombinedMetrics
	// calls (N dashboard viewers polling the same org) into one execution.
	combinedMetricsSingle singleflight.Group
	// combinedMetricsFlights counts the callers waiting on each singleflight
	// key so the detached shared query is cancelled as soon as the last
	// waiter gives up, instead of running against the DB until its timeout.
	combinedMetricsFlightsMu sync.Mutex
	combinedMetricsFlights   map[string]*combinedMetricsFlight
}

func NewTelemetryService(config Config, telemetryDataStore TelemetryDataStore, minerManager CachedMinerGetter, scheduler UpdateScheduler, deviceStore stores.DeviceStore, errorPoller ErrorPoller) *TelemetryService {
	s := &TelemetryService{
		config:                 config,
		telemetryDataStore:     telemetryDataStore,
		minerManager:           minerManager,
		updateScheduler:        scheduler,
		deviceStore:            deviceStore,
		errorPoller:            errorPoller,
		metricsObserver:        newMetricsObserver(NoMetrics()),
		combinedMetricsFlights: make(map[string]*combinedMetricsFlight),
	}
	return s
}

func (s *TelemetryService) WithMetricsEmitter(emitter MetricsEmitter) *TelemetryService {
	s.metricsObserver = newMetricsObserver(emitter)
	return s
}

func (s *TelemetryService) AddDevices(ctx context.Context, deviceID ...models.DeviceIdentifier) error {
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	return s.addDevicesLocked(ctx, deviceID...)
}

// AddPairedDevices admits a completed Fleet Node pairing only while the
// database still considers it paired. Revocation cleanup uses membershipMu too,
// so a delayed pairing callback cannot re-admit a revoked miner afterward.
func (s *TelemetryService) AddPairedDevices(ctx context.Context, deviceIDs ...models.DeviceIdentifier) error {
	if len(deviceIDs) == 0 {
		return nil
	}
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	pairedIDs, err := s.deviceStore.GetTelemetryEligibleDeviceIdentifiers(ctx, deviceIDs)
	if err != nil {
		return fmt.Errorf("load paired devices before telemetry admission: %w", err)
	}
	paired := make(map[models.DeviceIdentifier]struct{}, len(pairedIDs))
	for _, id := range pairedIDs {
		paired[id] = struct{}{}
	}
	var eligible []models.DeviceIdentifier
	for _, id := range deviceIDs {
		if _, exists := paired[id]; exists {
			eligible = append(eligible, id)
		}
	}
	return s.addDevicesLocked(ctx, eligible...)
}

func (s *TelemetryService) addDevicesLocked(ctx context.Context, deviceID ...models.DeviceIdentifier) error {
	if len(deviceID) == 0 {
		return nil
	}
	var newlyTracked []models.DeviceIdentifier
	for _, id := range deviceID {
		if _, alreadyTracked := s.devicesForStatusPolling.LoadOrStore(id, struct{}{}); !alreadyTracked {
			s.awaitingInitialTelemetry.Store(id, struct{}{})
			newlyTracked = append(newlyTracked, id)
		}
		s.lastDefaultPwActive.Delete(id)
		s.lastReconciledBoot.Delete(id)
		s.firmwareStatusPending.Delete(id)
	}
	// The scheduler is the single admission path. It makes one new device
	// immediately eligible and spreads bulk startup discovery across the poll
	// window, avoiding an immediate queue plus a duplicate scheduler wave.
	if err := s.updateScheduler.AddNewDevices(ctx, deviceID...); err != nil {
		// A device that was not admitted by the scheduler must remain eligible
		// for status polling rather than getting stuck behind an initial task
		// that will never arrive.
		for _, id := range newlyTracked {
			s.awaitingInitialTelemetry.Delete(id)
		}
		return err
	}
	return nil
}

func (s *TelemetryService) RemoveDevices(ctx context.Context, deviceIDs ...models.DeviceIdentifier) error {
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	return s.removeDevicesLocked(ctx, deviceIDs...)
}

// RemoveUnpairedDevices preserves a replacement Node's registration if it
// paired the miner after the revoked Node's transaction committed. Pairing's
// AddDevices waits on the same lock if it commits during this fresh DB read.
func (s *TelemetryService) RemoveUnpairedDevices(ctx context.Context, deviceIDs ...models.DeviceIdentifier) error {
	if len(deviceIDs) == 0 {
		return nil
	}
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	pairedIDs, err := s.deviceStore.GetTelemetryEligibleDeviceIdentifiers(ctx, deviceIDs)
	if err != nil {
		return fmt.Errorf("load paired devices before telemetry removal: %w", err)
	}
	paired := make(map[models.DeviceIdentifier]struct{}, len(pairedIDs))
	for _, id := range pairedIDs {
		paired[id] = struct{}{}
	}
	var removeErr error
	for _, id := range deviceIDs {
		if _, exists := paired[id]; !exists {
			if err := s.removeDevicesLocked(ctx, id); err != nil {
				removeErr = errors.Join(removeErr, fmt.Errorf("remove %s: %w", id, err))
			}
		}
	}
	return removeErr
}

func (s *TelemetryService) removeDevicesLocked(ctx context.Context, deviceIDs ...models.DeviceIdentifier) error {
	if len(deviceIDs) == 0 {
		return nil
	}
	for _, id := range deviceIDs {
		s.invalidateDeviceSamples(id)
		s.devicesForStatusPolling.Delete(id)
		s.awaitingInitialTelemetry.Delete(id)
		s.lastKnownStatuses.Delete(id)
		s.lastKnownFirmware.Delete(id)
		s.lastDefaultPwActive.Delete(id)
		s.lastReconciledBoot.Delete(id)
		s.firmwareStatusPending.Delete(id)
		s.metricsObserver.onDeviceRemoved(ctx, id)
	}
	return s.updateScheduler.RemoveDevices(ctx, deviceIDs...)
}

// RefreshDevice runs the same collection path used by scheduled telemetry for
// one device, then asks the writers to flush pending status and metrics updates.
func (s *TelemetryService) RefreshDevice(ctx context.Context, device models.Device) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context cancelled waiting for in-flight refresh for device %s: %w", device.ID, err)
	}
	activation, releaseProducer, err := s.registerActivationProducer()
	if err != nil {
		return err
	}
	defer releaseProducer()

	operationTimeout := s.refreshDeviceOperationTimeout()
	waitCtx, cancelWait := context.WithTimeout(ctx, operationTimeout)
	err = s.claimDeviceForRefresh(waitCtx, device.ID, activation.stopping)
	cancelWait()
	if err != nil {
		return err
	}
	defer s.releaseInFlightByID(device.ID)

	operationCtx, cancelOperation := context.WithTimeout(ctx, operationTimeout)
	defer cancelOperation()

	processErr := s.processDevice(operationCtx, device, activation.results)
	flushErr := s.requestStatusFlush(operationCtx, &device.ID, activation, nil)
	metricsFlushErr := s.requestMetricsFlush(operationCtx, &device.ID, activation, nil)
	return errors.Join(processErr, flushErr, metricsFlushErr)
}

func (s *TelemetryService) RefreshDeviceTimeout() time.Duration {
	return s.refreshDeviceOperationTimeout()
}

func (s *TelemetryService) refreshDeviceOperationTimeout() time.Duration {
	metricTimeout := s.config.MetricTimeout
	if metricTimeout <= 0 {
		metricTimeout = defaultMetricTimeout
	}
	return metricTimeout + 5*time.Second
}

func (s *TelemetryService) claimDeviceForRefresh(ctx context.Context, deviceID models.DeviceIdentifier, inactive <-chan struct{}) error {
	for {
		current, alreadyClaimed := s.inFlight.LoadOrStore(deviceID, s.newDeviceInFlightEntry(deviceID, inFlightKindRefresh))
		if !alreadyClaimed {
			return nil
		}
		if entry, ok := current.(*inFlightEntry); ok {
			select {
			case <-entry.claimDone:
				continue
			case <-inactive:
				return errTelemetryServiceInactive
			case <-ctx.Done():
				return fmt.Errorf("context cancelled waiting for in-flight refresh for device %s: %w", deviceID, ctx.Err())
			}
		}

		// Foreign claim values are test-only defensive compatibility. Typed
		// production entries signal claimDone and never require polling.
		select {
		case <-inactive:
			return errTelemetryServiceInactive
		case <-ctx.Done():
			return fmt.Errorf("context cancelled waiting for in-flight refresh for device %s: %w", deviceID, ctx.Err())
		case <-time.After(10 * time.Millisecond):
			continue
		}
	}
}

func (s *TelemetryService) FlushStatusNow(ctx context.Context) error {
	return s.flushStatus(ctx, nil)
}

func (s *TelemetryService) FlushStatusForDevice(ctx context.Context, deviceID models.DeviceIdentifier) error {
	return s.flushStatus(ctx, &deviceID)
}

func (s *TelemetryService) flushStatus(ctx context.Context, deviceID *models.DeviceIdentifier) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context cancelled before status flush request was queued: %w", err)
	}
	activation, err := s.activeActivation()
	if err != nil {
		return err
	}
	return s.requestStatusFlush(ctx, deviceID, activation, activation.stopping)
}

func (s *TelemetryService) requestStatusFlush(
	ctx context.Context,
	deviceID *models.DeviceIdentifier,
	activation *telemetryActivation,
	inactive <-chan struct{},
) error {
	return requestFlush(ctx, deviceID, activation.statusFlushRequests, inactive, "status")
}

func (s *TelemetryService) FlushMetricsNow(ctx context.Context) error {
	return s.flushMetrics(ctx, nil)
}

func (s *TelemetryService) FlushMetricsForDevice(ctx context.Context, deviceID models.DeviceIdentifier) error {
	return s.flushMetrics(ctx, &deviceID)
}

func (s *TelemetryService) flushMetrics(ctx context.Context, deviceID *models.DeviceIdentifier) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context cancelled before metrics flush request was queued: %w", err)
	}
	activation, err := s.activeActivation()
	if err != nil {
		return err
	}
	return s.requestMetricsFlush(ctx, deviceID, activation, activation.stopping)
}

func (s *TelemetryService) requestMetricsFlush(
	ctx context.Context,
	deviceID *models.DeviceIdentifier,
	activation *telemetryActivation,
	inactive <-chan struct{},
) error {
	return requestFlush(ctx, deviceID, activation.metricsFlushRequests, inactive, "metrics")
}

func requestFlush(
	ctx context.Context,
	deviceID *models.DeviceIdentifier,
	requests chan<- flushRequest,
	inactive <-chan struct{},
	kind string,
) error {
	request := flushRequest{
		deviceID: deviceID,
		done:     make(chan error, 1),
	}

	select {
	case requests <- request:
	case <-inactive:
		return errTelemetryServiceInactive
	case <-ctx.Done():
		return fmt.Errorf("context cancelled before %s flush request was queued: %w", kind, ctx.Err())
	}

	select {
	case err := <-request.done:
		return err
	case <-inactive:
		return errTelemetryServiceInactive
	case <-ctx.Done():
		return fmt.Errorf("context cancelled waiting for %s flush: %w", kind, ctx.Err())
	}
}

func (s *TelemetryService) gatherMetricsRoutine(ctx context.Context, tasks chan<- models.Device) {
	fetchInterval := s.config.FetchInterval
	if fetchInterval <= 0 {
		fetchInterval = defaultFetchInterval
	}
	reportProgress := runtimejobs.TrackProgress(ctx, fetchInterval)
	ticker := time.NewTicker(min(fetchInterval, pollDispatchInterval))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			cycleStartedAt := time.Now()
			devices, err := s.updateScheduler.FetchDue(ctx, cycleStartedAt, maxPollCheckoutSize)
			schedulerFetchDuration := time.Since(cycleStartedAt)
			logSlowCycle := func(dispatched int) {
				cycleDuration := time.Since(cycleStartedAt)
				if cycleDuration <= fetchInterval {
					return
				}
				slog.Warn("telemetry gather cycle slow",
					"cycle_duration", cycleDuration,
					"scheduler_fetch_duration", schedulerFetchDuration,
					"enqueue_duration", cycleDuration-schedulerFetchDuration,
					"devices_fetched", len(devices),
					"tasks_dispatched", dispatched,
				)
			}
			if err != nil {
				logSlowCycle(0)
				slog.Error("failed to fetch devices for telemetry", "error", err)
				reportProgress()
				continue
			}
			slowDrainLogged := false
			for index, device := range devices {
				select {
				case tasks <- device:
					// A completed handoff is gather progress, not a successful miner poll.
					reportProgress()
					// Handoffs keep the job fresh, so warn here when a slow drain outlasts the stale window.
					if cycleDuration := time.Since(cycleStartedAt); !slowDrainLogged && cycleDuration > 3*fetchInterval {
						slowDrainLogged = true
						slog.Warn("telemetry gather cycle still draining",
							"cycle_duration", cycleDuration,
							"scheduler_fetch_duration", schedulerFetchDuration,
							"devices_fetched", len(devices),
							"tasks_dispatched", index+1,
						)
					}
				case <-ctx.Done():
					logSlowCycle(index)
					s.requeueTelemetryTasks(devices[index:])
					return
				}
			}
			logSlowCycle(len(devices))
			reportProgress()
		}
	}
}

func (s *TelemetryService) devicePollingRoutine(ctx context.Context) {
	pollInterval := s.config.DevicePollInterval
	if pollInterval <= 0 {
		pollInterval = defaultDevicePollInterval
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	if err := s.loadPairedDevices(ctx); err != nil {
		slog.Error("failed to load paired devices on startup", "error", err)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.loadPairedDevices(ctx); err != nil {
				slog.Error("failed to load paired devices", "error", err)
			}
		}
	}
}

func (s *TelemetryService) loadPairedDevices(ctx context.Context) error {
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	deviceIDs, err := s.deviceStore.GetAllPairedDeviceIdentifiers(ctx)
	if err != nil {
		return fmt.Errorf("failed to get paired device identifiers: %w", err)
	}

	if len(deviceIDs) == 0 {
		return nil
	}

	// AddDevices errors are expected to happen from time to time and are not critical.
	// We intentionally ignore them to allow the service to continue.
	_ = s.addDevicesLocked(ctx, deviceIDs...)

	return nil
}

// statusPollingRoutine sends paired devices eligible for recovery checks to the statusTasks
// channel at regular intervals. Initial collection remains owned by the telemetry scheduler.
// This is essential for recovering failed devices: when a device exceeds MaxConsecutiveFailures,
// the scheduler stops including it in telemetry fetches. This routine ensures we continue
// checking status so devices can be restored when they come back online.
// Status tasks are processed by workers in parallel, enabling efficient handling of large fleets.
func (s *TelemetryService) statusPollingRoutine(ctx context.Context, statusTasks chan<- models.Device) {
	interval := s.config.DeviceStatusPollInterval
	if interval <= 0 {
		interval = defaultStatusPollingInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.devicesForStatusPolling.Range(func(key, _ any) bool {
				deviceID, ok := key.(models.DeviceIdentifier)
				if !ok {
					return true
				}

				if _, awaitingInitialTelemetry := s.awaitingInitialTelemetry.Load(deviceID); awaitingInitialTelemetry {
					// The scheduler owns initial admission, including the startup
					// spread for bulk-loaded devices. A failed device is allowed
					// through so this guard cannot suppress offline recovery.
					failed, _, err := s.updateScheduler.IsFailedDevice(ctx, deviceID)
					if err != nil || !failed {
						return true
					}
				}

				// Skip devices that are healthy — the main telemetry loop already updates them.
				// statusPollingRoutine exists to recover failed/offline devices, not to re-poll healthy ones.
				// However, a device can be marked failed by the scheduler while its cached status is still
				// ACTIVE (set during its last successful poll before it started failing). We must not skip
				// such devices — they need recovery polling to re-enter the scheduler.
				if statusVal, ok := s.lastKnownStatuses.Load(deviceID); ok {
					if status, ok := statusVal.(mm.MinerStatus); ok && status == mm.MinerStatusActive {
						// Don't skip failed devices even if they have a cached ACTIVE status —
						// they need recovery polling to re-enter the scheduler.
						if failed, _, err := s.updateScheduler.IsFailedDevice(ctx, deviceID); err == nil && !failed {
							return true // skip: healthy and not failed
						}
					}
				}

				// Atomically claim the device; skip if already queued or processing.
				entry := s.newDeviceInFlightEntry(deviceID, inFlightKindStatusOnly)
				if _, alreadyClaimed := s.inFlight.LoadOrStore(deviceID, entry); alreadyClaimed {
					return true
				}

				select {
				case statusTasks <- models.Device{ID: deviceID}:
				case <-ctx.Done():
					s.releaseInFlight(deviceID, entry) // release claim on context cancellation
					return false
				}
				return true
			})
		}
	}
}

func (s *TelemetryService) fleetStateSnapshotRoutine(ctx context.Context) {
	interval := s.config.StateSnapshotInterval
	if interval <= 0 {
		interval = defaultStateSnapshotInterval
	}

	// Populate the live bar within seconds of startup instead of a full tick.
	s.writeFleetStateSnapshot(ctx, time.Now())

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case tickTime := <-ticker.C:
			s.writeFleetStateSnapshot(ctx, tickTime)
		}
	}
}

func (s *TelemetryService) writeFleetStateSnapshot(ctx context.Context, at time.Time) {
	if err := s.telemetryDataStore.InsertMinerStateSnapshot(ctx, at); err != nil {
		slog.Warn("snapshot routine: insert failed", "error", err)
	}
}

func (s *TelemetryService) fleetMetricRollupRoutine(ctx context.Context) {
	ticker := time.NewTicker(fleetRollupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case tickTime := <-ticker.C:
			s.writeFleetMetricRollups(ctx, tickTime)
		}
	}
}

func (s *TelemetryService) writeFleetMetricRollups(ctx context.Context, at time.Time) {
	latest, err := s.telemetryDataStore.GetLatestFleetMetricRollupBucket(ctx)
	if err != nil {
		slog.Warn("fleet metric rollup routine: latest bucket lookup failed", "error", err)
		return
	}
	startTime, endTime, ok := fleetMetricRollupWriteWindow(at, latest)
	if !ok {
		return
	}
	if err := s.telemetryDataStore.UpsertFleetMetricRollups(ctx, startTime, endTime); err != nil {
		slog.Warn("fleet metric rollup routine: upsert failed",
			"start_time", startTime,
			"end_time", endTime,
			"error", err)
	}
}

func fleetMetricRollupWriteWindow(now, latest time.Time) (startTime, endTime time.Time, ok bool) {
	endTime = models.TruncateToFleetRollupBucket(now).Add(-time.Duration(models.FleetMetricRollupRawTailBuckets) * models.FleetMetricRollupBucketDuration)
	startTime = latest.Add(models.FleetMetricRollupBucketDuration)
	if !startTime.Before(endTime) {
		return time.Time{}, time.Time{}, false
	}
	if !latest.Equal(time.Unix(0, 0).UTC()) {
		startTime = startTime.Add(-time.Duration(fleetRollupRewriteBuckets) * models.FleetMetricRollupBucketDuration)
	}

	floor := endTime.Add(-fleetRollupBackfillFloor)
	if startTime.Before(floor) {
		startTime = floor
	}
	if !startTime.Before(endTime) {
		return time.Time{}, time.Time{}, false
	}

	maxEnd := startTime.Add(time.Duration(fleetRollupMaxBucketsPerTick) * models.FleetMetricRollupBucketDuration)
	if endTime.After(maxEnd) {
		endTime = maxEnd
	}
	return startTime, endTime, true
}

// worker processes devices from one activation's task channels.
func (s *TelemetryService) worker(ctx context.Context, activation *telemetryActivation) {
	for {
		select {
		case <-ctx.Done():
			return

		case device, ok := <-activation.tasks:
			if !ok {
				return
			}
			entry := s.newDeviceInFlightEntry(device.ID, inFlightKindFullTelemetry)
			if _, alreadyClaimed := s.inFlight.LoadOrStore(device.ID, entry); alreadyClaimed {
				if err := s.updateScheduler.DeferDevices(ctx, device); err != nil {
					slog.Warn("failed to requeue skipped in-flight telemetry task", "deviceID", device.ID, "error", err)
				}
				continue
			}
			// Claim before clearing this marker so status polling cannot race in
			// between initial scheduler admission and the in-flight guard.
			_, awaitingInitialTelemetry := s.awaitingInitialTelemetry.LoadAndDelete(device.ID)
			if err := s.processDevice(ctx, device, activation.results); awaitingInitialTelemetry && fleeterror.IsResourceExhaustedError(err) {
				// Capacity rejection defers, rather than completes, initial telemetry.
				// Restore the marker before releasing the in-flight claim so status
				// polling cannot bypass the scheduler's initial-admission path.
				s.awaitingInitialTelemetry.Store(device.ID, struct{}{})
			}
			s.releaseInFlight(device.ID, entry)

		case device, ok := <-activation.statusTasks:
			if !ok {
				return
			}
			s.processStatusOnly(ctx, device, activation.results.status)
			s.releaseInFlightByID(device.ID)

		case task, ok := <-activation.sampleTasks:
			if !ok {
				return
			}
			select {
			case <-task.done:
				// The caller's operation ended while this task was queued.
			default:
				s.processSample(ctx, task)
			}
			s.releaseInFlight(task.deviceID, task.entry)
			activation.releaseSampleSlot()
		}
	}
}

// processDevice handles full telemetry collection for a device.
//
// Flow:
//  1. Telemetry fetch - continues on failure (we still want status updates)
//  2. Status fetch - returns early on non-connection errors (can't reliably poll errors)
//  3. Error polling - only runs if status fetch succeeded
//
// Connection errors during status fetch are converted to MinerStatusOffline (not errors),
// so the flow continues. Only auth failures and other non-connection errors cause early return.
func (s *TelemetryService) processDevice(ctx context.Context, device models.Device, results telemetryResults) error {
	// Telemetry failure doesn't block status/error polling - we still want to track online state.
	// When metrics succeed, status is derived from the health field — no second RPC needed.
	firstPoll, pollSuccess, telemetryErr := s.getTelemetryFromDevice(ctx, device, results.metrics)
	var collectionErr error
	s.metricsObserver.onPollResult(
		ctx,
		firstPoll.orgID,
		firstPoll.siteID,
		device.ID,
		pollSuccess,
	)
	if telemetryErr != nil {
		collectionErr = telemetryErr
		slog.Warn("failed to get telemetry from device", "deviceID", device.ID, "error", telemetryErr)

		if requiresCredentialRemediation(telemetryErr) {
			if updateErr := s.handleCredentialRemediation(ctx, device.ID, telemetryErr); updateErr != nil {
				slog.Error("failed to update pairing status for credential remediation",
					"deviceID", device.ID, "error", updateErr)
			}
		}

		// A saturated Fleet Node already told us to retry later. Requeue it on
		// the normal cadence without counting it as a device failure, and do not
		// issue the same telemetry command again through GetDeviceStatus.
		if fleeterror.IsResourceExhaustedError(telemetryErr) {
			if addErr := s.updateScheduler.RequeueDevices(ctx, models.Device{
				ID:            device.ID,
				LastUpdatedAt: time.Now(),
			}); addErr != nil {
				slog.Warn("failed to requeue capacity-limited device", "deviceID", device.ID, "error", addErr)
			}
			return collectionErr
		}

		if addErr := s.updateScheduler.AddFailedDevices(ctx, device); addErr != nil {
			slog.Warn("failed to add failed device to scheduler", "deviceID", device.ID, "error", addErr)
		}
	}

	// A confirmed miner connection failure already establishes offline status.
	// Fetch status separately when the first poll does not establish the state.
	result := statusResult{
		deviceIdentifier: device.ID,
		status:           firstPoll.status,
		orgID:            firstPoll.orgID,
		siteID:           firstPoll.siteID,
		driverName:       firstPoll.driverName,
	}
	var connectionErr fleeterror.ConnectionError
	if errors.As(firstPoll.metricsErr, &connectionErr) && connectionErr.DeviceProbeFailed {
		result.status = mm.MinerStatusOffline
		result.offlineConfirmed = true
	} else if telemetryErr != nil || !firstPoll.hasStatus {
		polled, statusErr := s.fetchStatusFromMiner(ctx, device.ID)
		if statusErr != nil {
			// No status result will reach the writer to refresh its firmware hint.
			// Let the next uptime sample check the current reboot requirement.
			s.firmwareStatusPending.Delete(device.ID)
			slog.Warn("failed to get status for device", "deviceID", device.ID, "error", statusErr)

			if requiresCredentialRemediation(statusErr) {
				if updateErr := s.handleCredentialRemediation(ctx, device.ID, statusErr); updateErr != nil {
					slog.Error("failed to update pairing status for credential remediation",
						"deviceID", device.ID, "error", updateErr)
				}
			}
			return statusErr
		}
		// The telemetry path may have failed before resolving org/driver/site; if
		// so, fill them in from the status fetch which already has the miner handle.
		result.status = polled.status
		result.offlineConfirmed = polled.offlineConfirmed
		if result.orgID == 0 {
			result.orgID = polled.orgID
		}
		if result.driverName == "" {
			result.driverName = polled.driverName
		}
		if result.siteID == 0 {
			result.siteID = polled.siteID
		}
	}

	// Send status result to writer (non-blocking to prevent worker stalls)
	select {
	case results.status <- result:
	case <-ctx.Done():
		return fmt.Errorf("context cancelled enqueueing status for device %s: %w", device.ID, ctx.Err())
	default:
		slog.Error("status results channel full, dropping update", "deviceID", device.ID)
		if collectionErr == nil {
			collectionErr = fmt.Errorf("status results channel full for device %s", device.ID)
		}
	}

	s.pollErrorsForDevice(ctx, device)
	if result.status == mm.MinerStatusOffline && fleeterror.IsConnectionError(collectionErr) {
		return nil
	}
	return collectionErr
}

// processStatusOnly handles status-only checks for a device.
//
// This function is the recovery mechanism for failed devices. When a device exceeds
// MaxConsecutiveFailures in the main telemetry loop, the scheduler marks it as "failed"
// and stops including it in regular telemetry fetches. However, statusPollingRoutine
// continues to send paired devices that have completed initial admission here for status checks.
//
// Recovery logic:
//   - A device is considered "recovered" when it returns a healthy status (not offline/error).
//   - If the device was marked as failed in the scheduler and now reports healthy, we re-add
//     it to the scheduler with its original failedAt timestamp.
//   - Devices that remain offline/error stay in the failed state. They continue to be polled
//     here but aren't re-added to the scheduler until they report a healthy status.
//
// This design ensures devices can automatically rejoin telemetry collection when they
// come back online, without manual intervention.
func (s *TelemetryService) processStatusOnly(ctx context.Context, device models.Device, results chan<- statusResult) {
	result, statusErr := s.fetchStatusFromMiner(ctx, device.ID)
	if statusErr != nil {
		// Non-connection errors (e.g., auth failures) - device stays in failed state.
		// Connection errors produce an offline status result.
		slog.Debug("status polling failed for device", "deviceID", device.ID, "error", statusErr)

		if requiresCredentialRemediation(statusErr) {
			if updateErr := s.handleCredentialRemediation(ctx, device.ID, statusErr); updateErr != nil {
				slog.Error("failed to update pairing status for credential remediation",
					"deviceID", device.ID, "error", updateErr)
			}
		}
		return
	}

	// Only attempt recovery if device reports a healthy status.
	// Offline/error devices should not be re-added to the scheduler - they'll just fail again.
	if result.status != mm.MinerStatusOffline && result.status != mm.MinerStatusError {
		failed, failedAt, err := s.updateScheduler.IsFailedDevice(ctx, device.ID)
		if err != nil {
			slog.Warn("failed to check if device is failed", "deviceID", device.ID, "error", err)
		} else if failed {
			err := s.updateScheduler.AddDevices(ctx, models.Device{
				ID:            device.ID,
				LastUpdatedAt: failedAt,
			})
			if err != nil {
				slog.Warn("failed to re-add recovered device to scheduler", "deviceID", device.ID, "error", err)
			} else {
				slog.Info("device recovered, re-added to scheduler", "deviceID", device.ID)
			}
		}
	}

	// Always send status to DB for UI visibility (even for offline devices)
	select {
	case results <- result:
	case <-ctx.Done():
		return
	default:
		slog.Error("status results channel full, dropping update", "deviceID", device.ID)
	}
}

// statusWriterRoutine collects status results from workers and writes them to DB periodically.
// This centralizes DB writes to reduce connection usage and improve throughput.
func (s *TelemetryService) statusWriterRoutine(ctx context.Context, activation *telemetryActivation) {
	flushInterval := s.config.StatusFlushInterval
	if flushInterval <= 0 {
		flushInterval = defaultStatusFlushInterval
	}

	pendingUpdates := make(map[models.DeviceIdentifier]statusResult)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	var flush func(flushCtx context.Context) statusFlushResult
	drainReadyStatusResults := func(flushCtx context.Context) statusFlushResult {
		var drainResult statusFlushResult
		for {
			select {
			case result, ok := <-activation.results.status:
				if !ok {
					return drainResult
				}
				pendingUpdates[result.deviceIdentifier] = result
				if len(pendingUpdates) >= maxStatusBatchSize {
					drainResult = mergeStatusFlushResults(drainResult, flush(flushCtx))
				}
			default:
				return drainResult
			}
		}
	}

	flush = func(flushCtx context.Context) statusFlushResult {
		if len(pendingUpdates) == 0 {
			return statusFlushResult{}
		}
		result := statusFlushResult{devices: make(map[models.DeviceIdentifier]bool)}

		// Check current DB statuses to avoid overwriting firmware update states
		// (UPDATING, REBOOT_REQUIRED) that are managed by the command execution service.
		// Reboot commands and telemetry with evidence of a later boot clear
		// REBOOT_REQUIRED separately; ordinary health samples must not clear it.
		deviceIDs := make([]models.DeviceIdentifier, 0, len(pendingUpdates))
		for deviceID := range pendingUpdates {
			deviceIDs = append(deviceIDs, deviceID)
			result.devices[deviceID] = true
		}
		currentStatuses, err := s.deviceStore.GetDeviceStatusForDeviceIdentifiers(flushCtx, deviceIDs)
		if err != nil {
			slog.Warn("failed to check current device statuses for firmware update guard, skipping flush", "error", err)
			result.err = err
			return result
		}

		statusUpdates := make([]stores.DeviceStatusUpdate, 0, len(pendingUpdates))
		result.devices = make(map[models.DeviceIdentifier]bool)
		for deviceID, pending := range pendingUpdates {
			currentStatus, hasStatus := currentStatuses[deviceID]
			firmwareStatusPending := hasStatus &&
				(currentStatus == mm.MinerStatusUpdating || currentStatus == mm.MinerStatusRebootRequired)
			s.firmwareStatusPending.Store(deviceID, firmwareStatusPending)
			if firmwareStatusPending {
				continue
			}
			statusUpdates = append(statusUpdates, stores.DeviceStatusUpdate{
				DeviceIdentifier: deviceID,
				Status:           pending.status,
				OfflineConfirmed: pending.offlineConfirmed,
			})
			result.devices[deviceID] = true
		}

		// Write new statuses to DB in a single bulk INSERT.
		// Each row is ~100 bytes. With maxStatusBatchSize=500, batches are ~50KB.
		upsertOK := true
		if len(statusUpdates) > 0 {
			if err := s.deviceStore.UpsertDeviceStatuses(flushCtx, statusUpdates); err != nil {
				slog.Error("status upsert failed", "count", len(statusUpdates), "error", err)
				upsertOK = false
				result.err = err
			}
		}

		if upsertOK {
			for _, u := range statusUpdates {
				s.lastKnownStatuses.Store(u.DeviceIdentifier, u.Status)
			}
		}

		for deviceID, pending := range pendingUpdates {
			s.metricsObserver.onDeviceStatus(
				flushCtx,
				pending.orgID,
				pending.siteID,
				pending.driverName,
				deviceID,
				pending.status,
			)
		}

		clear(pendingUpdates)
		return result
	}

	for {
		select {
		case <-ctx.Done():
			// Use a fresh context with timeout for final flush to ensure pending
			// updates are written even after the parent context is cancelled.
			shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownFlushTimeout)
			_ = drainReadyStatusResults(shutdownCtx)
			_ = flush(shutdownCtx)
			cancel()
			return

		case result, ok := <-activation.results.status:
			if !ok {
				return
			}
			pendingUpdates[result.deviceIdentifier] = result
			if len(pendingUpdates) >= maxStatusBatchSize {
				_ = flush(ctx)
			}

		case <-ticker.C:
			_ = flush(ctx)

		case req := <-activation.statusFlushRequests:
			result := mergeStatusFlushResults(drainReadyStatusResults(ctx), flush(ctx))
			req.done <- result.errorForDevice(req.deviceID)
		}
	}
}

// authenticationFailure retains the endpoint from the handle that made the
// failed request, rather than looking up a possibly recovered endpoint later.
type authenticationFailure struct {
	cause    error
	orgID    int64
	endpoint networking.ConnectionInfo
}

func (e *authenticationFailure) Error() string { return e.cause.Error() }
func (e *authenticationFailure) Unwrap() error { return e.cause }

func withAuthenticationEndpoint(err error, miner interfaces.Miner) error {
	if !fleeterror.IsAuthenticationError(err) {
		return err
	}
	return &authenticationFailure{cause: err, orgID: miner.GetOrgID(), endpoint: miner.GetConnectionInfo()}
}

// handleCredentialRemediation sets the pairing state matching the failure:
// DEFAULT_PASSWORD for a default-password rig, otherwise AUTHENTICATION_NEEDED.
func (s *TelemetryService) handleCredentialRemediation(ctx context.Context, deviceID models.DeviceIdentifier, cause error) error {
	if isDefaultPasswordRemediationError(cause) {
		eligible, updated, err := s.deviceStore.ReconcileDefaultPasswordPairingStatusByIdentifier(ctx, string(deviceID), pairing.StatusDefaultPassword)
		if err != nil {
			return fmt.Errorf("failed to reconcile default-password pairing status for device %s: %w", deviceID, err)
		}
		if updated {
			s.minerManager.InvalidateMiner(deviceID)
		}
		if !eligible {
			slog.Debug("skipping default-password credential remediation for non paired-like device",
				"device_id", deviceID)
		}
		return nil
	}

	var failure *authenticationFailure
	if !errors.As(cause, &failure) {
		// Resolution failed before returning a handle; no contacted endpoint is
		// available to safely authorize a pairing-state change.
		return nil
	}
	eligible, updated, err := s.deviceStore.ReconcileAuthenticationNeededPairingStatusByIdentifier(ctx, string(deviceID), failure.orgID, failure.endpoint)
	if err != nil {
		return fmt.Errorf("failed to reconcile auth-needed pairing status for device %s: %w", deviceID, err)
	}
	if updated {
		s.minerManager.InvalidateMiner(deviceID)
	}
	if !eligible {
		slog.Debug("skipping auth-needed credential remediation for non eligible device",
			"device_id", deviceID)
	}

	return nil
}

func requiresCredentialRemediation(err error) bool {
	return fleeterror.IsAuthenticationError(err) || isDefaultPasswordRemediationError(err)
}

func isDefaultPasswordRemediationError(err error) bool {
	if !fleeterror.IsForbiddenError(err) {
		return false
	}
	// Substrings match what Proto firmware emits today. Extending coverage to a
	// second driver belongs here — the shared SDK intentionally doesn't encode
	// firmware-specific response text.
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "default password must be changed") ||
		strings.Contains(msg, "default_password_active")
}

// pollErrorsForDevice polls errors from a device alongside telemetry collection.
// If no errorPoller is configured, this is a no-op.
func (s *TelemetryService) pollErrorsForDevice(ctx context.Context, device models.Device) {
	if s.errorPoller == nil {
		return
	}

	miner, err := s.minerManager.GetMinerFromDeviceIdentifier(ctx, device.ID)
	if err != nil {
		slog.Debug("failed to get miner for error polling", "deviceID", device.ID, "error", err)
		return
	}

	result := s.errorPoller.PollErrors(ctx, miner)
	if result.UpsertsFailed > 0 {
		slog.Debug("error polling had upsert failures",
			"deviceID", device.ID,
			"upsertsFailed", result.UpsertsFailed,
			"errorsUpserted", result.ErrorsUpserted)
	}
}

// persistFirmwareVersionIfChanged updates the discovered_device table when the
// firmware version reported by the device differs from the last known value.
//
// Telemetry firmware_version comes from a proto3 string without field presence,
// so an empty string is ambiguous: the driver may have omitted the field rather
// than explicitly reporting "no firmware version". We therefore treat empty
// telemetry values as "no update" instead of clearing stored firmware.
func (s *TelemetryService) persistFirmwareVersionIfChanged(ctx context.Context, deviceID models.DeviceIdentifier, firmwareVersion string) {
	if firmwareVersion == "" {
		return
	}
	oldFW, _ := s.lastKnownFirmware.Load(deviceID)
	if oldFW == firmwareVersion {
		return
	}
	if err := s.deviceStore.UpdateFirmwareVersion(ctx, deviceID, firmwareVersion); err != nil {
		slog.Error("failed to update firmware version", "device_id", deviceID, "error", err)
		return
	}
	s.lastKnownFirmware.Store(deviceID, firmwareVersion)
}

// reconcileDefaultPasswordState syncs pairing status with the rig's
// default-password flag (PAIRED <-> DEFAULT_PASSWORD), writing only when the flag
// differs from the last value seen for the device (cached in memory). A nil
// activePtr means undetermined (older plugin or failed probe), so the status is
// left untouched rather than demoting a still-default-password device.
func (s *TelemetryService) reconcileDefaultPasswordState(ctx context.Context, deviceID models.DeviceIdentifier, activePtr *bool) {
	if activePtr == nil {
		return
	}
	active := *activePtr

	prev, seen := s.lastDefaultPwActive.Load(deviceID)
	prevActive, _ := prev.(bool)
	if seen && prevActive == active {
		return
	}

	status := pairing.StatusPaired
	if active {
		status = pairing.StatusDefaultPassword
	}
	eligible, updated, err := s.deviceStore.ReconcileDefaultPasswordPairingStatusByIdentifier(ctx, string(deviceID), status)
	if err != nil {
		slog.Error("failed to reconcile default-password pairing status",
			"device_id", deviceID, "default_password_active", active, "error", err)
		return
	}
	if !eligible {
		s.lastDefaultPwActive.Store(deviceID, active)
		slog.Debug("skipping default-password pairing reconciliation for non paired-like device",
			"device_id", deviceID, "default_password_active", active, "target_status", status)
		return
	}
	if updated {
		s.minerManager.InvalidateMiner(deviceID)
	}
	s.lastDefaultPwActive.Store(deviceID, active)
}

func (s *TelemetryService) fetchTelemetryFromMiner(ctx context.Context, device models.Device) (*deviceResult, error) {
	return s.fetchTelemetryFromMinerForOrg(ctx, device, 0)
}

func (s *TelemetryService) fetchTelemetryFromMinerForOrg(
	ctx context.Context,
	device models.Device,
	expectedOrgID int64,
) (*deviceResult, error) {
	miner, err := s.minerManager.GetMinerFromDeviceIdentifier(ctx, device.ID)
	if err != nil {
		return nil, err
	}
	orgID := miner.GetOrgID()
	if expectedOrgID != 0 && orgID != expectedOrgID {
		return nil, fmt.Errorf(
			"device %s belongs to org %d, expected org %d",
			device.ID, orgID, expectedOrgID,
		)
	}

	result := &deviceResult{
		device:     device,
		orgID:      orgID,
		siteID:     miner.GetSiteID(),
		driverName: miner.GetDriverName(),
	}
	result.metrics, result.metricsErr = miner.GetDeviceMetrics(ctx)
	result.metricsErr = withAuthenticationEndpoint(result.metricsErr, miner)
	if fleeterror.IsResourceExhaustedError(result.metricsErr) {
		return result, result.metricsErr
	}
	if result.metricsErr == nil {
		trustedID := string(device.ID)
		if result.metrics.DeviceIdentifier != "" && result.metrics.DeviceIdentifier != trustedID {
			slog.Warn("dropping telemetry sample with plugin-reported device identifier that does not match trusted ID",
				"requested_device_id", trustedID,
				"reported_device_id", result.metrics.DeviceIdentifier,
				"driver", result.driverName,
			)
			return result, fmt.Errorf("plugin returned mismatched device identifier %q for device %s", result.metrics.DeviceIdentifier, device.ID)
		}
		result.metrics.DeviceIdentifier = trustedID
		result.status, result.hasStatus = healthStatusToMinerStatus(result.metrics.Health)
	}
	return result, nil
}

// healthStatusToMinerStatus converts a V2 HealthStatus from fetched metrics into a MinerStatus.
// Returns false when the status is ambiguous and GetDeviceStatus must be used instead.
// HealthHealthyInactive is ambiguous because the V2 model collapses sdk.HealthNeedsMiningPool
// into it, making it impossible to distinguish MinerStatusInactive from MinerStatusNeedsMiningPool.
func healthStatusToMinerStatus(health modelsV2.HealthStatus) (mm.MinerStatus, bool) {
	switch health {
	case modelsV2.HealthHealthyActive:
		return mm.MinerStatusActive, true
	case modelsV2.HealthWarning:
		return mm.MinerStatusActive, true // Still operational despite warning
	case modelsV2.HealthCritical:
		return mm.MinerStatusError, true
	case modelsV2.HealthUnknown:
		return mm.MinerStatusOffline, true
	case modelsV2.HealthHealthyInactive:
		return mm.MinerStatusUnknown, false
	}
	return mm.MinerStatusOffline, true
}

// fetchStatusFromMiner gets the status from a miner device. Only a confirmed
// device connection failure establishes unreachability. A successful status
// call can return OFFLINE when the plugin translates unknown health.
func (s *TelemetryService) fetchStatusFromMiner(ctx context.Context, deviceID models.DeviceIdentifier) (statusResult, error) {
	result := statusResult{deviceIdentifier: deviceID, status: mm.MinerStatusUnknown}
	var connectionErr fleeterror.ConnectionError
	miner, err := s.minerManager.GetMinerFromDeviceIdentifier(ctx, deviceID)
	if err != nil {
		if errors.As(err, &connectionErr) {
			result.orgID, result.driverName, result.siteID = s.resolveTrustedDeviceMetadata(ctx, deviceID)
			result.status = mm.MinerStatusOffline
			result.offlineConfirmed = connectionErr.DeviceProbeFailed
			return result, nil
		}
		if fleeterror.IsAuthenticationError(err) {
			s.minerManager.InvalidateMiner(deviceID)
		}
		return result, err
	}
	result.orgID, result.driverName, result.siteID = miner.GetOrgID(), miner.GetDriverName(), miner.GetSiteID()
	status, err := miner.GetDeviceStatus(ctx)
	err = withAuthenticationEndpoint(err, miner)
	if err != nil {
		if errors.As(err, &connectionErr) {
			result.status = mm.MinerStatusOffline
			result.offlineConfirmed = connectionErr.DeviceProbeFailed
			return result, nil
		}
		if fleeterror.IsAuthenticationError(err) {
			s.minerManager.InvalidateMiner(deviceID)
		}
		return result, err
	}
	result.status = status
	return result, nil
}

// resolveTrustedDeviceMetadata reads (org_id, driver_name, site_id) from the device store.
// Errors are logged at debug and silently downgrade to (0, "", 0) — the caller is already on a
// degraded path and a missing fallback should not propagate further.
func (s *TelemetryService) resolveTrustedDeviceMetadata(ctx context.Context, deviceID models.DeviceIdentifier) (int64, string, int64) {
	orgID, driverName, siteID, err := s.deviceStore.GetDeviceOrgDriverAndSite(ctx, deviceID)
	if err != nil {
		slog.Debug("failed to resolve trusted org/driver/site for device",
			"device_id", deviceID, "error", err)
		return 0, "", 0
	}
	return orgID, driverName, siteID
}

// GetTelemetryFromDevice fetches telemetry data from a device and stores it.
// Returns the derived MinerStatus, whether it is unambiguous, the resolved org ID,
// the driver name, whether the underlying metrics fetch (miner.GetDeviceMetrics)
// succeeded, and any error. The first bool is false when the health status is
// ambiguous; see healthStatusToMinerStatus.
func (s *TelemetryService) GetTelemetryFromDevice(ctx context.Context, device models.Device) (mm.MinerStatus, bool, int64, string, int64, bool, error) {
	activation, releaseProducer, err := s.registerActivationProducer()
	if err != nil {
		return mm.MinerStatusUnknown, false, 0, "", 0, false, err
	}
	defer releaseProducer()

	// This compatibility wrapper owns no in-flight claim, so it must not
	// publish its fetch into another producer's flight.
	result, pollSuccess, err := s.collectTelemetryFromDevice(ctx, device, activation.results.metrics, nil)
	if err != nil {
		return mm.MinerStatusUnknown, false, result.orgID, result.driverName, result.siteID, pollSuccess, err
	}
	return result.status, result.hasStatus, result.orgID, result.driverName, result.siteID, pollSuccess, nil
}

func (s *TelemetryService) getTelemetryFromDevice(ctx context.Context, device models.Device, results chan<- metricsResult) (*deviceResult, bool, error) {
	var expectedEntry *inFlightEntry
	if current, ok := s.inFlight.Load(device.ID); ok {
		expectedEntry, _ = current.(*inFlightEntry)
	}
	return s.collectTelemetryFromDevice(ctx, device, results, expectedEntry)
}

func (s *TelemetryService) collectTelemetryFromDevice(ctx context.Context, device models.Device, results chan<- metricsResult, expectedEntry *inFlightEntry) (*deviceResult, bool, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, s.config.MetricTimeout)
	defer cancel()

	result, err := s.fetchTelemetryFromMiner(fetchCtx, device)
	// Share the fetch outcome with any sampler joined to this flight before
	// running persistence side effects (see sampling.go).
	s.publishFlightSample(device.ID, expectedEntry, result, err)
	if err != nil {
		if result == nil {
			orgID, driverName, siteID := s.resolveTrustedDeviceMetadata(ctx, device.ID)
			result = &deviceResult{device: device, orgID: orgID, driverName: driverName, siteID: siteID}
		}
		return result, false, fmt.Errorf("failed to fetch telemetry from device ID %s: %w", device.ID, err)
	}

	pollSuccess := result.metricsErr == nil

	if pollSuccess {
		// Use the caller's ctx (not fetchCtx) so that MetricTimeout expiry does not
		// prevent enqueueing metrics we already fetched. Only give up if the service
		// itself is shutting down (ctx cancelled by the root context).
		select {
		case results <- metricsResult{
			deviceID:   device.ID,
			orgID:      result.orgID,
			siteID:     result.siteID,
			driverName: result.driverName,
			metrics:    result.metrics,
		}:
		case <-ctx.Done():
			return result, pollSuccess, fmt.Errorf("context cancelled enqueueing metrics for device %s: %w", device.ID, ctx.Err())
		}

		s.persistFirmwareVersionIfChanged(ctx, device.ID, result.metrics.FirmwareVersion)
		s.reconcileDefaultPasswordState(ctx, device.ID, result.metrics.DefaultPasswordActive)
		// A confirmed boot completes the reboot requirement independently of
		// mining health. Ambiguous inactive health clears to UNKNOWN until
		// processDevice's explicit status poll distinguishes idle from no pool.
		s.reconcileRebootRequiredState(ctx, device.ID, result.metrics, result.status)
	}

	if err := s.updateScheduler.AddDevices(ctx, models.Device{
		ID:            device.ID,
		LastUpdatedAt: time.Now(),
	}); err != nil {
		return result, pollSuccess, fmt.Errorf("failed to update device last updated time for device %s: %w", device.ID, err)
	}
	return result, pollSuccess, nil
}
func (s *TelemetryService) metricsWriterRoutine(ctx context.Context, activation *telemetryActivation) {
	flushInterval := s.config.StatusFlushInterval
	if flushInterval <= 0 {
		flushInterval = defaultMetricsFlushInterval
	}

	pending := make([]modelsV2.DeviceMetrics, 0, maxMetricsBatchSize)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	flush := func(flushCtx context.Context) metricsFlushResult {
		if len(pending) == 0 {
			return metricsFlushResult{}
		}
		result := metricsFlushResult{deviceErrors: make(map[models.DeviceIdentifier]error)}
		s.storeDeviceMetricsIsolatingFailures(flushCtx, pending, &result)
		pending = pending[:0]
		return result
	}

	forwardMetrics := func(result metricsResult) {
		pending = append(pending, result.metrics)
		s.metricsObserver.onDeviceMetrics(
			ctx,
			result.orgID,
			result.siteID,
			result.driverName,
			result.deviceID,
			result.metrics,
		)
	}

	drainReadyMetricsResults := func(flushCtx context.Context) metricsFlushResult {
		var drainResult metricsFlushResult
		for {
			select {
			case result, ok := <-activation.results.metrics:
				if !ok {
					return drainResult
				}
				forwardMetrics(result)
				if len(pending) >= maxMetricsBatchSize {
					drainResult = mergeMetricsFlushResults(drainResult, flush(flushCtx))
				}
			default:
				return drainResult
			}
		}
	}

	for {
		select {
		case <-ctx.Done():
			// Drain already-queued metrics into pending before the final flush.
			shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownFlushTimeout)
			_ = drainReadyMetricsResults(shutdownCtx)
			_ = flush(shutdownCtx)
			cancel()
			return
		case result := <-activation.results.metrics:
			forwardMetrics(result)
			if len(pending) >= maxMetricsBatchSize {
				_ = flush(ctx)
			}
		case <-ticker.C:
			_ = flush(ctx)
		case req := <-activation.metricsFlushRequests:
			result := mergeMetricsFlushResults(drainReadyMetricsResults(ctx), flush(ctx))
			req.done <- result.errorForDevice(req.deviceID)
		}
	}
}

func (s *TelemetryService) StreamTelemetryUpdates(ctx context.Context, query models.StreamQuery) (<-chan models.TelemetryUpdate, error) {
	return s.telemetryDataStore.StreamTelemetryUpdates(ctx, query)
}

func (s *TelemetryService) StreamDeviceStatusUpdates(ctx context.Context, query models.StreamQuery) (<-chan models.TelemetryUpdate, error) {
	updateChan := make(chan models.TelemetryUpdate)

	go func() {
		defer close(updateChan)
		heartbeatInterval := *query.HeartbeatInterval
		if heartbeatInterval <= 0 {
			heartbeatInterval = defaultHeartbeatInterval
		}
		ticker := time.NewTicker(heartbeatInterval)

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				statuses, err := s.deviceStore.GetDeviceStatusForDeviceIdentifiers(ctx, query.DeviceIDs)
				if err != nil {
					slog.Error("failed to get device status", "deviceIDs", query.DeviceIDs, "error", err)
					continue
				}
				for deviceID, status := range statuses {
					update := models.TelemetryUpdate{
						Type:             models.UpdateTypeDeviceStatus,
						DeviceIdentifier: deviceID,
						Timestamp:        time.Now(),
						DeviceStatus:     &status,
					}
					select {
					case updateChan <- update:
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}()

	return updateChan, nil
}

// GetCombinedMetrics collapses identical concurrent queries into a single
// execution via singleflight: N dashboard viewers polling the same org would
// otherwise each run the same heavy aggregation every refresh.
//
// The shared query runs on a context detached from any individual caller
// (context.WithoutCancel + a fixed timeout) so that a cancellation of
// whichever caller raced into singleflight first does not poison the result
// for siblings whose own contexts are still valid. Each caller then selects
// between the shared result and its own ctx independently. Waiters are
// counted per flight; when the last one gives up the shared query is
// cancelled rather than left burning the DB until its timeout.
func (s *TelemetryService) GetCombinedMetrics(ctx context.Context, query models.CombinedMetricsQuery) (models.CombinedMetric, error) {
	// The store resolves nil bounds against time.Now() at execution, so two
	// concurrent nil-bound queries are not interchangeable: a follower could
	// receive a window anchored to the leader's execution time. Run them
	// without singleflight on the caller's own context.
	if query.TimeRange.StartTime == nil || query.TimeRange.EndTime == nil {
		return s.fetchCombinedMetrics(ctx, query)
	}

	query = quantizeCombinedMetricsWindow(query)
	key := combinedMetricsFlightKey(query)
	flight := s.joinCombinedMetricsFlight(key)
	defer s.leaveCombinedMetricsFlight(key, flight)

	ch := s.combinedMetricsSingle.DoChan(key, func() (any, error) {
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), combinedMetricsFlightTimeout)
		defer cancel()
		s.armCombinedMetricsFlight(flight, cancel)
		return s.fetchCombinedMetrics(flightCtx, query)
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			// Errors come from fetchCombinedMetrics, which returns store and
			// domain errors unchanged. Pass through as before.
			return models.CombinedMetric{}, res.Err //nolint:wrapcheck
		}
		result, ok := res.Val.(models.CombinedMetric)
		if !ok {
			return models.CombinedMetric{}, fleeterror.NewInternalErrorf("unexpected type from combined metrics singleflight: %T", res.Val)
		}
		return result, nil
	case <-ctx.Done():
		// This caller gave up. The deferred leave decrements the waiter count;
		// siblings still in the flight keep the detached query alive, and the
		// last one out cancels it.
		return models.CombinedMetric{}, ctx.Err() //nolint:wrapcheck
	}
}

// combinedMetricsFlight tracks how many callers are waiting on one
// singleflight execution, plus the cancel func of the running flight.
type combinedMetricsFlight struct {
	waiters int
	cancel  context.CancelFunc
}

func (s *TelemetryService) joinCombinedMetricsFlight(key string) *combinedMetricsFlight {
	s.combinedMetricsFlightsMu.Lock()
	defer s.combinedMetricsFlightsMu.Unlock()
	flight := s.combinedMetricsFlights[key]
	if flight == nil {
		flight = &combinedMetricsFlight{}
		s.combinedMetricsFlights[key] = flight
	}
	flight.waiters++
	return flight
}

// leaveCombinedMetricsFlight is called once per caller on every exit path.
// The last waiter out cancels the shared query and forgets the key so later
// callers start a fresh flight instead of joining a cancelled one.
func (s *TelemetryService) leaveCombinedMetricsFlight(key string, flight *combinedMetricsFlight) {
	s.combinedMetricsFlightsMu.Lock()
	defer s.combinedMetricsFlightsMu.Unlock()
	flight.waiters--
	if flight.waiters > 0 {
		return
	}
	if flight.cancel != nil {
		flight.cancel()
	}
	delete(s.combinedMetricsFlights, key)
	s.combinedMetricsSingle.Forget(key)
}

// armCombinedMetricsFlight registers the running flight's cancel func so the
// last departing waiter can stop it. If every waiter already left before the
// flight got scheduled, cancel immediately.
func (s *TelemetryService) armCombinedMetricsFlight(flight *combinedMetricsFlight, cancel context.CancelFunc) {
	s.combinedMetricsFlightsMu.Lock()
	flight.cancel = cancel
	abandoned := flight.waiters == 0
	s.combinedMetricsFlightsMu.Unlock()
	if abandoned {
		cancel()
	}
}

func (s *TelemetryService) fetchCombinedMetrics(ctx context.Context, query models.CombinedMetricsQuery) (models.CombinedMetric, error) {
	// Site scope is applied by resolving the in-scope device identifiers and
	// feeding the existing device-list paths: the telemetry continuous
	// aggregates have no site_id column, so we cannot filter them directly.
	// This scopes line metrics, status counts, and the live uptime bar
	// uniformly to the site's current devices.
	hadExplicitDevices := len(query.DeviceIDs) > 0
	if len(query.SiteIDs) > 0 || query.IncludeUnassigned {
		identifiers, err := s.deviceStore.GetDeviceIdentifiersByOrgWithFilter(ctx, query.OrganizationID, &stores.MinerFilter{
			IncludeContainers: true,
			SiteIDs:           query.SiteIDs,
			IncludeUnassigned: query.IncludeUnassigned,
			// Resolve the same paired-like set the dashboard counts (PAIRED +
			// AUTHENTICATION_NEEDED + DEFAULT_PASSWORD); the resolver otherwise
			// defaults to PAIRED-only and would drop auth-needed/default-password
			// devices that FleetHealth still counts.
			PairingStatuses: pairedLikeStatuses,
		})
		if err != nil {
			return models.CombinedMetric{}, err
		}
		// Site scope is AND'd with any explicit device selector: intersect the
		// resolved in-scope devices with an existing device list rather than
		// replacing it. No devices in scope (empty resolution or empty
		// intersection) returns empty rather than falling through to the
		// "empty device list = all devices" path.
		scoped := intersectDeviceIDs(query.DeviceIDs, models.ToDeviceIdentifiers(identifiers))
		if len(scoped) == 0 {
			return models.CombinedMetric{}, nil
		}
		query.DeviceIDs = scoped
		query.DeviceListFromSiteScope = !hadExplicitDevices
	} else if hadExplicitDevices {
		// The store reads an explicit device list by identifier only. The site
		// branch above resolves devices inside the org; this branch must limit
		// the list to the org itself.
		owned, err := s.ownedDeviceIDs(ctx, query.OrganizationID, query.DeviceIDs)
		if err != nil {
			return models.CombinedMetric{}, err
		}
		if len(owned) == 0 {
			return models.CombinedMetric{}, nil
		}
		query.DeviceIDs = owned
	}

	// Returns raw values (H/s, W, J/H) - conversion to display units happens in the handler layer
	result, err := s.telemetryDataStore.GetCombinedMetrics(ctx, query)
	if err != nil {
		return result, err
	}
	if models.ShouldIncludeUptimeStatusCounts(query.MeasurementTypes) {
		s.appendLiveUptimeBar(ctx, query.OrganizationID, query.DeviceIDs, &result)
	}
	return result, nil
}

// appendLiveUptimeBar tacks a synthetic "now" bucket onto UptimeStatusCounts
// built from a live CountMinersByState call, and populates MinerStateCounts.
// Without this the right-most chart bar lags by up to one snapshot interval
// because it's read from the miner_state_snapshots table.
func (s *TelemetryService) appendLiveUptimeBar(ctx context.Context, orgID int64, deviceIDs []models.DeviceIdentifier, result *models.CombinedMetric) {
	if orgID == 0 {
		return
	}
	counts, err := s.deviceStore.GetMinerStateCounts(ctx, orgID, minerFilterForDeviceIDs(deviceIDs))
	if err != nil {
		slog.Warn("failed to compute live miner state counts", "error", err)
		return
	}
	result.MinerStateCounts = &models.MinerStateCounts{
		Hashing:  counts.HashingCount,
		Broken:   counts.BrokenCount,
		Offline:  counts.OfflineCount,
		Sleeping: counts.SleepingCount,
	}
	result.UptimeStatusCounts = append(result.UptimeStatusCounts, models.UptimeStatusCount{
		Timestamp:       time.Now(),
		HashingCount:    counts.HashingCount,
		BrokenCount:     counts.BrokenCount,
		NotHashingCount: counts.OfflineCount + counts.SleepingCount,
	})
}

// pairedLikeStatuses is the fleet-visible "paired-like" set the dashboard
// reports on (matches GetMinerStateCounts / the site-stats device resolution).
var pairedLikeStatuses = []fm.PairingStatus{
	fm.PairingStatus_PAIRING_STATUS_PAIRED,
	fm.PairingStatus_PAIRING_STATUS_AUTHENTICATION_NEEDED,
	fm.PairingStatus_PAIRING_STATUS_DEFAULT_PASSWORD,
}

// intersectDeviceIDs returns the device IDs present in both sets. When the
// caller supplied no explicit device list (selected == empty), the site scope
// alone applies and inScope is returned as-is.
func intersectDeviceIDs(selected, inScope []models.DeviceIdentifier) []models.DeviceIdentifier {
	if len(selected) == 0 {
		return inScope
	}
	allowed := make(map[models.DeviceIdentifier]struct{}, len(inScope))
	for _, id := range inScope {
		allowed[id] = struct{}{}
	}
	result := make([]models.DeviceIdentifier, 0, len(selected))
	for _, id := range selected {
		if _, ok := allowed[id]; ok {
			result = append(result, id)
		}
	}
	return result
}

// quantizeCombinedMetricsWindow rounds EndTime down to combinedMetricsQuantum
// and shifts StartTime by the same delta, preserving duration. Applied before
// keying and before executing so every follower's key matches the query the
// leader actually ran. Queries requesting resolution finer than
// combinedMetricsQuantizeMinInterval pass through untouched: the shift would
// be visible at their bucket size, so they keep exact bounds and only
// coalesce with identical queries. Nil bounds never get here;
// GetCombinedMetrics runs them outside singleflight.
func quantizeCombinedMetricsWindow(query models.CombinedMetricsQuery) models.CombinedMetricsQuery {
	if query.TimeRange.EndTime == nil {
		return query
	}
	if query.SlideInterval == nil || *query.SlideInterval < combinedMetricsQuantizeMinInterval {
		return query
	}
	end := query.TimeRange.EndTime.Truncate(combinedMetricsQuantum)
	delta := query.TimeRange.EndTime.Sub(end)
	query.TimeRange.EndTime = &end
	if query.TimeRange.StartTime != nil {
		start := query.TimeRange.StartTime.Add(-delta)
		query.TimeRange.StartTime = &start
	}
	return query
}

// combinedMetricsFlightKey builds the singleflight key for a quantized query.
// Every field of models.CombinedMetricsQuery that changes the result
// participates. MeasurementTypes and AggregationTypes keep caller order
// because the store emits metrics and aggregated values in request slice
// order, so only identically ordered requests may share a response. DeviceIDs
// and SiteIDs are pure filters; they are sorted on copies so set-equal
// selections collapse. PageSize and PaginationToken are excluded because the
// combined-metrics path ignores them; add them back if pagination is ever
// implemented.
func combinedMetricsFlightKey(query models.CombinedMetricsQuery) string {
	var b strings.Builder
	b.WriteString(strconv.FormatInt(query.OrganizationID, 10))
	b.WriteByte('|')
	writeKeyTime(&b, query.TimeRange.StartTime)
	b.WriteByte('|')
	writeKeyTime(&b, query.TimeRange.EndTime)
	b.WriteByte('|')
	writeKeyDuration(&b, query.WindowDuration)
	b.WriteByte('|')
	writeKeyDuration(&b, query.SlideInterval)
	b.WriteByte('|')
	writeInts(&b, query.MeasurementTypes)
	b.WriteByte('|')
	writeInts(&b, query.AggregationTypes)
	b.WriteByte('|')
	b.WriteString(deviceIDsKeyHash(query.DeviceIDs))
	b.WriteByte('|')
	writeSortedInts(&b, query.SiteIDs)
	b.WriteByte('|')
	b.WriteString(strconv.FormatBool(query.IncludeUnassigned))
	b.WriteByte('|')
	b.WriteString(strconv.FormatBool(query.DeviceListFromSiteScope))
	return b.String()
}

func writeKeyTime(b *strings.Builder, t *time.Time) {
	if t == nil {
		b.WriteString("nil")
		return
	}
	b.WriteString(strconv.FormatInt(t.UnixNano(), 10))
}

func writeKeyDuration(b *strings.Builder, d *time.Duration) {
	if d == nil {
		b.WriteString("nil")
		return
	}
	b.WriteString(strconv.FormatInt(int64(*d), 10))
}

func writeInts[T ~int | ~int64](b *strings.Builder, vals []T) {
	for i, v := range vals {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(int64(v), 10))
	}
}

func writeSortedInts[T ~int | ~int64](b *strings.Builder, vals []T) {
	sorted := slices.Clone(vals)
	slices.Sort(sorted)
	writeInts(b, sorted)
}

// deviceIDsKeyHash hashes the sorted device list so keys stay bounded for
// multi-thousand-device selections. A NUL separator keeps the hash injective
// over the ID sequence.
func deviceIDsKeyHash(ids []models.DeviceIdentifier) string {
	if len(ids) == 0 {
		return "all"
	}
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	h := sha256.New()
	for _, id := range sorted {
		h.Write([]byte(id))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ownedDeviceIDs returns the explicitly selected devices that belong to the
// org. A device of another org is omitted exactly like an unknown one, so a
// response does not show that the device exists. Callers must return an empty
// result when nothing is owned: an empty device list selects all devices.
func (s *TelemetryService) ownedDeviceIDs(ctx context.Context, orgID int64, deviceIDs []models.DeviceIdentifier) ([]models.DeviceIdentifier, error) {
	identifiers := make([]string, len(deviceIDs))
	for i, id := range deviceIDs {
		identifiers[i] = string(id)
	}
	owned, err := s.deviceStore.FilterDeviceIdentifiersByOrg(ctx, identifiers, orgID)
	if err != nil {
		return nil, err
	}
	return models.ToDeviceIdentifiers(owned), nil
}

func minerFilterForDeviceIDs(deviceIDs []models.DeviceIdentifier) *stores.MinerFilter {
	if len(deviceIDs) == 0 {
		return nil
	}
	identifiers := make([]string, len(deviceIDs))
	for i, id := range deviceIDs {
		identifiers[i] = string(id)
	}
	return &stores.MinerFilter{DeviceIdentifiers: identifiers}
}

func (s *TelemetryService) StreamCombinedMetrics(ctx context.Context, query models.StreamCombinedMetricsQuery) (<-chan models.CombinedMetric, error) {
	updateChan := make(chan models.CombinedMetric)

	// Ensure granularity is set to avoid divide-by-zero
	granularity := query.Granularity
	if granularity == 0 {
		granularity = defaultUpdateInterval
	}

	updateInterval := query.UpdateInterval
	if updateInterval == 0 {
		updateInterval = granularity
	}

	// Update query with defaulted values
	query.Granularity = granularity
	query.UpdateInterval = updateInterval

	go func() {
		defer close(updateChan)

		if err := s.sendCombinedMetricUpdate(ctx, updateChan, query, updateInterval); err != nil {
			slog.Error("failed to send initial combined metric update", "error", err)
			return
		}

		now := time.Now()
		intervalNanos := updateInterval.Nanoseconds()
		nextAlignedTime := time.Unix(0, ((now.UnixNano()/intervalNanos)+1)*intervalNanos)

		initialDelay := nextAlignedTime.Sub(now)
		initialTimer := time.NewTimer(initialDelay)

		select {
		case <-ctx.Done():
			initialTimer.Stop()
			return
		case <-initialTimer.C:
			if err := s.sendCombinedMetricUpdate(ctx, updateChan, query, updateInterval); err != nil {
				slog.Error("failed to send aligned combined metric update", "error", err)
				return
			}
		}

		ticker := time.NewTicker(updateInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.sendCombinedMetricUpdate(ctx, updateChan, query, updateInterval); err != nil {
					slog.Error("failed to send combined metric update", "error", err)
					return
				}
			}
		}
	}()

	return updateChan, nil
}

func (s *TelemetryService) sendCombinedMetricUpdate(ctx context.Context, updateChan chan<- models.CombinedMetric, query models.StreamCombinedMetricsQuery, updateInterval time.Duration) error {
	combinedQuery := models.CombinedMetricsQuery{
		DeviceIDs:        query.DeviceIDs,
		MeasurementTypes: query.MeasurementTypes,
		AggregationTypes: query.AggregationTypes,
		SlideInterval:    &query.Granularity,
		PageSize:         defaultCombinedMetricsPageSize,
		OrganizationID:   query.OrganizationID,
	}
	send := func(update models.CombinedMetric) error {
		select {
		case updateChan <- update:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("context cancelled: %w", ctx.Err())
		}
	}

	// The store reads an explicit device list by identifier only, so limit the
	// list to the org. Each update checks again, because a device can leave the
	// org while the stream is open.
	if len(combinedQuery.DeviceIDs) > 0 {
		owned, err := s.ownedDeviceIDs(ctx, query.OrganizationID, combinedQuery.DeviceIDs)
		if err != nil {
			return fmt.Errorf("failed to resolve the selected devices: %w", err)
		}
		if len(owned) == 0 {
			return send(models.CombinedMetric{Metrics: []models.Metric{}})
		}
		combinedQuery.DeviceIDs = owned
	}

	now := time.Now()

	// IMPORTANT: The time window must be at least as wide as the granularity (bucket size)
	// to ensure we capture complete buckets of data. If updateInterval < granularity,
	// using updateInterval for the window width would result in no complete buckets.
	//
	// Example problem:
	//   - Granularity (bucket size): 5 minutes
	//   - UpdateInterval: 100ms
	//   - Window using updateInterval: [now-100ms, now] - captures 0 complete 5-min buckets!
	//
	// Solution: Use granularity as the minimum window width
	windowWidth := max(query.Granularity, updateInterval)

	// Align end time to bucket boundaries for consistent results
	granularityNanos := query.Granularity.Nanoseconds()
	alignedEndTime := time.Unix(0, (now.UnixNano()/granularityNanos)*granularityNanos)

	if alignedEndTime.After(now) {
		alignedEndTime = alignedEndTime.Add(-query.Granularity)
	}

	startTime := alignedEndTime.Add(-windowWidth)

	combinedQuery.TimeRange = models.TimeRange{
		StartTime: &startTime,
		EndTime:   &alignedEndTime,
	}

	combinedMetrics, err := s.telemetryDataStore.GetCombinedMetrics(ctx, combinedQuery)
	if err != nil {
		if strings.Contains(err.Error(), "no combined metrics found") {
			combinedMetrics = models.CombinedMetric{
				Metrics: []models.Metric{},
			}
		} else {
			return fmt.Errorf("failed to get combined metrics: %w", err)
		}
	}

	if models.ShouldIncludeUptimeStatusCounts(query.MeasurementTypes) {
		s.appendLiveUptimeBar(ctx, query.OrganizationID, combinedQuery.DeviceIDs, &combinedMetrics)
	}

	return send(combinedMetrics)
}

// GetLatestDeviceMetrics retrieves the latest telemetry metrics for a batch of devices.
// This is used by the fleet management service to populate telemetry data in list responses.
func (s *TelemetryService) GetLatestDeviceMetrics(ctx context.Context, deviceIDs []models.DeviceIdentifier) (map[models.DeviceIdentifier]modelsV2.DeviceMetrics, error) {
	return s.telemetryDataStore.GetLatestDeviceMetricsBatch(ctx, deviceIDs)
}
