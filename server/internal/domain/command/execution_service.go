package command

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/miner/models"
	stores "github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	tmodels "github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	"github.com/block/proto-fleet/server/internal/domain/workername"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/credentialblob"
	sdk "github.com/block/proto-fleet/server/sdk/v1"

	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/infrastructure/files"
	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
	"github.com/block/proto-fleet/server/internal/runtimejobs"
	"github.com/block/proto-fleet/server/internal/runtimepolicy"
)

const (
	dbWriteTimeout          = 10 * time.Second
	workerNameLookupTimeout = 5 * time.Second
)

//go:generate go run go.uber.org/mock/mockgen -source=execution_service.go -destination=mocks/mock_miner_getter.go -package=mocks MinerGetter,CachedMinerGetter
type MinerGetter interface {
	GetMinerForCommand(ctx context.Context, deviceID int64) (interfaces.Miner, error)
	GetMinerForPasswordUpdate(ctx context.Context, deviceID int64, currentPassword string) (interfaces.Miner, error)
}

// CachedMinerGetter extends MinerGetter with cache invalidation. Services that
// both fetch miners and need to evict stale handles should use this interface.
type CachedMinerGetter interface {
	MinerGetter
	// InvalidateMiner removes the cached miner handle for the given device identifier.
	// Call this when credentials change or a device is unpaired so subsequent lookups
	// fetch fresh state from DB.
	InvalidateMiner(deviceIdentifier models.DeviceIdentifier)
}

type ExecutionService struct {
	config *Config

	conn               *sql.DB
	messageQueue       queue.MessageQueue
	encryptService     *encrypt.Service
	minerService       CachedMinerGetter
	deviceStore        stores.DeviceStore
	telemetryListener  TelemetryListener
	filesService       *files.Service
	metricsEmitter     MetricsEmitter
	operationalMetrics OperationalMetrics

	workerSemaphore chan struct{}

	lifecycleMu sync.Mutex
	run         *executionRun
}

type executionRun struct {
	admissionCtx    context.Context //nolint:containedctx // scoped to this activation's admission phase
	cancelAdmission context.CancelFunc
	workCtx         context.Context //nolint:containedctx // scoped to this activation's drain phase
	cancelWork      context.CancelFunc
	accepting       bool
	wg              sync.WaitGroup
	done            chan struct{}
}

var _ runtimejobs.Lifecycle = (*ExecutionService)(nil)

var errExecutionStoppedBeforeEnqueue = errors.New("command execution service stopped before enqueue")

func newExecutionRun(ctx context.Context) *executionRun {
	admissionCtx, cancelAdmission := context.WithCancel(ctx)
	workCtx, cancelWork := context.WithCancel(context.WithoutCancel(ctx))
	return &executionRun{
		admissionCtx:    admissionCtx,
		cancelAdmission: cancelAdmission,
		workCtx:         workCtx,
		cancelWork:      cancelWork,
		accepting:       true,
		done:            make(chan struct{}),
	}
}

func NewExecutionService(config *Config, conn *sql.DB, messageQueue queue.MessageQueue, encryptService *encrypt.Service, minerService CachedMinerGetter, deviceStore stores.DeviceStore, telemetryListener TelemetryListener, filesService *files.Service) *ExecutionService {
	if config.StuckMessageTimeout <= 0 {
		config.StuckMessageTimeout = 5 * time.Minute
	}
	if config.ReaperInterval <= 0 {
		config.ReaperInterval = 30 * time.Second
	}
	if config.FirmwareUpdateTimeout <= 0 {
		config.FirmwareUpdateTimeout = 15 * time.Minute
	}
	if config.FirmwareUpdateStuckTimeout <= 0 {
		config.FirmwareUpdateStuckTimeout = 20 * time.Minute
	}
	return &ExecutionService{
		config:            config,
		conn:              conn,
		messageQueue:      messageQueue,
		encryptService:    encryptService,
		minerService:      minerService,
		deviceStore:       deviceStore,
		telemetryListener: telemetryListener,
		filesService:      filesService,
		metricsEmitter:    NoCommandMetrics(),
		workerSemaphore:   make(chan struct{}, config.MaxWorkers),
	}
}

// WithOperationalMetrics installs vendor-neutral runtime measurements before Start.
func (es *ExecutionService) WithOperationalMetrics(m OperationalMetrics) *ExecutionService {
	es.operationalMetrics = m
	return es
}

func (es *ExecutionService) WithMetricsEmitter(emitter MetricsEmitter) *ExecutionService {
	if emitter == nil {
		emitter = NoCommandMetrics()
	}
	es.metricsEmitter = emitter
	return es
}

// Start runs command execution for the lifetime of ctx if it is not already
// active.
func (es *ExecutionService) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("start command execution service: %w", err)
	}

	es.lifecycleMu.Lock()
	if es.run != nil {
		if !es.run.accepting || es.run.admissionCtx.Err() != nil {
			es.lifecycleMu.Unlock()
			return fmt.Errorf("command execution service activation is still draining")
		}
		es.lifecycleMu.Unlock()
		return nil
	}
	if err := es.reapAfterRestart(ctx); err != nil {
		es.lifecycleMu.Unlock()
		return err
	}

	run := newExecutionRun(ctx)
	es.run = run

	run.wg.Go(func() {
		es.startStuckMessageReaper(run.admissionCtx)
	})

	// Start the queue processor thread
	run.wg.Go(func() {
		err := es.startQueueProcessorThread(run)
		es.beginStop(run)

		if err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("message processing stopped with error", "error", err)
		}
	})
	context.AfterFunc(run.admissionCtx, func() {
		es.beginStop(run)
	})
	go es.finishRun(run)
	es.lifecycleMu.Unlock()

	return nil
}

func (es *ExecutionService) beginStop(run *executionRun) {
	es.lifecycleMu.Lock()
	if es.run == run {
		run.accepting = false
	}
	es.lifecycleMu.Unlock()
	run.cancelAdmission()
}

func (es *ExecutionService) finishRun(run *executionRun) {
	run.wg.Wait()
	run.cancelWork()
	es.lifecycleMu.Lock()
	if es.run == run {
		es.run = nil
	}
	es.lifecycleMu.Unlock()
	close(run.done)
}

// Stop closes admission and waits for admitted work to drain. If ctx expires,
// it cancels that work before returning.
func (es *ExecutionService) Stop(ctx context.Context) error {
	es.lifecycleMu.Lock()
	run := es.run
	if run == nil {
		es.lifecycleMu.Unlock()
		return nil
	}
	run.accepting = false
	es.lifecycleMu.Unlock()
	run.cancelAdmission()

	select {
	case <-run.done:
		return nil
	case <-ctx.Done():
		run.cancelWork()
		return fmt.Errorf("stop command execution service: %w", ctx.Err())
	}
}

func (es *ExecutionService) IsRunning() bool {
	es.lifecycleMu.Lock()
	defer es.lifecycleMu.Unlock()

	return es.run != nil && es.run.accepting && es.run.admissionCtx.Err() == nil
}

// Abort immediately cancels admitted work before a fatal HA process exit.
func (es *ExecutionService) Abort() {
	es.lifecycleMu.Lock()
	run := es.run
	if run != nil {
		run.accepting = false
	}
	es.lifecycleMu.Unlock()
	if run == nil {
		return
	}
	run.cancelAdmission()
	run.cancelWork()
}

// withAdmission makes accepting an enqueue atomic with stopping. Once
// admitted, the operation may drain after Stop begins and is canceled only if
// the stop context expires.
func (es *ExecutionService) withAdmission(ctx context.Context, fn func(context.Context) error) error {
	es.lifecycleMu.Lock()
	run := es.run
	if run == nil || !run.accepting || run.admissionCtx.Err() != nil {
		es.lifecycleMu.Unlock()
		return errExecutionStoppedBeforeEnqueue
	}
	run.wg.Add(1)
	es.lifecycleMu.Unlock()
	defer run.wg.Done()

	workCtx, cancel := context.WithCancelCause(ctx)
	stopCancel := context.AfterFunc(run.workCtx, func() {
		cancel(errExecutionStoppedBeforeEnqueue)
	})
	defer func() {
		stopCancel()
		cancel(context.Canceled)
	}()
	if run.workCtx.Err() != nil {
		cancel(errExecutionStoppedBeforeEnqueue)
	}

	err := fn(workCtx)
	if err != nil && errors.Is(context.Cause(workCtx), errExecutionStoppedBeforeEnqueue) {
		return errExecutionStoppedBeforeEnqueue
	}
	return err
}

func (es *ExecutionService) startStuckMessageReaper(ctx context.Context) {
	reportProgress := runtimejobs.TrackProgress(ctx, es.config.ReaperInterval)
	ticker := time.NewTicker(es.config.ReaperInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if es.conn == nil {
				reportProgress()
				continue
			}
			reapCtx, reapCancel := context.WithTimeout(ctx, dbWriteTimeout)
			reaped, err := es.reapMessages(reapCtx, reapModeStuck)
			reapCancel()
			if err != nil {
				slog.Error("stuck message reaper error", "error", err)
				reportProgress()
				continue
			}
			if len(reaped) > 0 {
				slog.Warn("stuck message reaper moved messages to FAILED", "count", len(reaped))
			}
			es.emitReapedCommandMetrics(ctx, reaped)
			if _, err := es.finishTerminalCommandBatches(ctx); err != nil {
				slog.Error("finish terminal command batches", "error", err)
			}
			reportProgress()
		}
	}
}

type reapedCommand struct {
	orgID       int64
	siteID      int64
	commandType string
}

type reapMode uint8

const (
	reapModeStuck reapMode = iota
	reapModeRestart
)

const (
	reaperBatchSize      = 100
	stuckMessageReason   = "reaped: stuck in PROCESSING beyond timeout"
	stuckFirmwareReason  = "reaped: firmware update stuck in PROCESSING beyond timeout"
	commandRestartReason = "Interrupted by Fleet restart; device outcome may be unknown"
)

// reapAfterRestart fails PROCESSING work whose device outcome is unknown.
// PENDING work remains queued for this process to execute.
func (es *ExecutionService) reapAfterRestart(ctx context.Context) error {
	if es.conn == nil {
		return nil
	}

	for {
		reaped, err := es.reapMessages(ctx, reapModeRestart)
		if err != nil {
			return fmt.Errorf("reap commands after restart: %w", err)
		}
		es.emitReapedCommandMetrics(ctx, reaped)
		if len(reaped) < reaperBatchSize {
			break
		}
	}
	for {
		finished, err := es.finishTerminalCommandBatches(ctx)
		if err != nil {
			return err
		}
		if finished < reaperBatchSize {
			return nil
		}
	}
}

func (es *ExecutionService) finishTerminalCommandBatches(ctx context.Context) (int64, error) {
	return db.WithTransactionTimeout(ctx, es.conn, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) (int64, error) {
		return q.FinishTerminalCommandBatches(ctx, reaperBatchSize)
	})
}

// reapMessages marks one bounded batch FAILED, writes its audit rows, and
// clears firmware-owned status.
func (es *ExecutionService) reapMessages(ctx context.Context, mode reapMode) ([]reapedCommand, error) {
	now := time.Now()
	errorInfo := stuckMessageReason
	firmwareErrorInfo := stuckFirmwareReason
	if mode == reapModeRestart {
		errorInfo = commandRestartReason
		firmwareErrorInfo = commandRestartReason
	}

	var reapedCmds []reapedCommand
	err := db.WithTransactionTimeoutNoResult(ctx, es.conn, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) error {
		reaped, err := q.ReapMessages(ctx, sqlc.ReapMessagesParams{
			IncludeFresh:      mode == reapModeRestart,
			Cutoff:            now.Add(-es.config.StuckMessageTimeout),
			FirmwareCutoff:    now.Add(-es.config.FirmwareUpdateStuckTimeout),
			ReapLimit:         reaperBatchSize,
			ErrorInfo:         errorInfo,
			FirmwareErrorInfo: firmwareErrorInfo,
		})
		if err != nil {
			return err
		}

		reapedCmds = make([]reapedCommand, 0, len(reaped))
		if len(reaped) == 0 {
			return nil
		}
		configMessages := make([]queue.Message, 0, len(reaped))
		configKind := commandtype.ApplyCurtailmentConfig
		for _, msg := range reaped {
			if msg.CommandType == configKind.String() {
				configMessages = append(configMessages, queue.Message{ID: msg.ID, RetryCount: msg.RetryCount, DeviceID: msg.DeviceID, OrgID: msg.OrgID})
			}
		}
		firmwareDeviceIDs := make([]int64, 0)
		for _, msg := range reaped {
			if err := q.UpsertCommandOnDeviceLog(ctx, sqlc.UpsertCommandOnDeviceLogParams{
				Uuid:      msg.CommandBatchLogUuid,
				DeviceID:  msg.DeviceID,
				Status:    sqlc.DeviceCommandStatusEnumFAILED,
				UpdatedAt: time.Now(),
				ErrorInfo: msg.ErrorInfo,
			}); err != nil {
				return err
			}
			kind, kindErr := commandtype.FromString(msg.CommandType)
			if kindErr == nil && kind == commandtype.FirmwareUpdate {
				firmwareDeviceIDs = append(firmwareDeviceIDs, msg.DeviceID)
			}
			siteID := int64(0)
			if msg.SiteID.Valid {
				siteID = msg.SiteID.Int64
			}
			reapedCmds = append(reapedCmds, reapedCommand{
				orgID:       msg.OrgID,
				siteID:      siteID,
				commandType: msg.CommandType,
			})
		}
		if err := requeueSettledRigConfigMessages(ctx, q, configMessages); err != nil {
			return err
		}
		if len(firmwareDeviceIDs) > 0 {
			if err := q.ResetReapedFirmwareStatuses(ctx, firmwareDeviceIDs); err != nil {
				return fmt.Errorf("reset reaped firmware statuses: %w", err)
			}
		}
		return nil
	})
	return reapedCmds, err
}

func requeueSettledRigConfigMessages(ctx context.Context, q sqlc.Querier, messages []queue.Message) error {
	if len(messages) == 0 {
		return nil
	}
	ids := make([]int64, len(messages))
	for i, message := range messages {
		ids[i] = message.ID
	}
	// Failed entries cannot admit new attempts. This fresh statement sees any
	// admission committed before the reaper acquired its queue row locks.
	retryableIDs, err := q.ListRetryableReapedRigConfigMessages(ctx, ids)
	if err != nil {
		return fmt.Errorf("check reaped rig config write outcomes: %w", err)
	}
	retryable := make(map[int64]bool, len(retryableIDs))
	for _, id := range retryableIDs {
		retryable[id] = true
	}
	type configTarget struct{ orgID, deviceID int64 }
	requeueTargets := make(map[configTarget]struct{})
	for _, message := range messages {
		if !retryable[message.ID] {
			continue
		}
		claimed, err := q.ClaimReapedRigConfigRetry(ctx, sqlc.ClaimReapedRigConfigRetryParams{MessageID: message.ID, RetryCount: message.RetryCount})
		if err != nil {
			return fmt.Errorf("claim reaped rig config retry: %w", err)
		}
		if claimed == 1 {
			requeueTargets[configTarget{orgID: message.OrgID, deviceID: message.DeviceID}] = struct{}{}
		}
	}
	// Match organization-then-device lock order across concurrent recoveries.
	targets := make([]configTarget, 0, len(requeueTargets))
	for target := range requeueTargets {
		targets = append(targets, target)
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].orgID != targets[j].orgID {
			return targets[i].orgID < targets[j].orgID
		}
		return targets[i].deviceID < targets[j].deviceID
	})
	for _, target := range targets {
		if err := q.RequeueRigConfigReconciliationAfterTerminalFailure(ctx, sqlc.RequeueRigConfigReconciliationAfterTerminalFailureParams{
			ContainerDeviceClass: int32(commonpb.DeviceClass_DEVICE_CLASS_CONTAINER),
			OrganizationID:       target.orgID,
			DeviceID:             target.deviceID,
		}); err != nil {
			return fmt.Errorf("requeue reaped rig config reconciliation: %w", err)
		}
	}
	return nil
}

var errReapedCommand = errors.New("reaped command")

// records a result="failure" sample for each reaped command.
func (es *ExecutionService) emitReapedCommandMetrics(ctx context.Context, reaped []reapedCommand) {
	if len(reaped) == 0 || es.metricsEmitter == nil {
		return
	}
	for _, r := range reaped {
		kind, err := commandtype.FromString(r.commandType)
		if err != nil {
			slog.Warn("skipping reaped command metric: unknown command_type",
				"command_type", r.commandType, "error", err)
			continue
		}
		emitTerminalCommand(ctx, es.metricsEmitter, r.orgID, r.siteID, kind, errReapedCommand)
		if es.operationalMetrics != nil {
			es.operationalMetrics.CommandCommitted(ctx, commandKindLabel(kind), commandClass(kind), "reaped", time.Time{})
		}
	}
}

func (es *ExecutionService) dequeueWithRetry(ctx context.Context, limit int32) ([]queue.Message, error) {
	messages, err := es.messageQueue.Dequeue(ctx, limit)
	if err == nil {
		return messages, nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("dequeue context canceled: %w", ctx.Err())
	}

	delay := es.config.MasterPollingInterval

	for i := range es.config.DequeueRetries {
		slog.Warn("dequeue error, retrying", "attempt", i+1, "error", err)

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("dequeue retry context canceled: %w", ctx.Err())
		case <-time.After(delay):
			// Continue with retry
		}

		// simple backoff for next attempt
		delay *= 2

		messages, err = es.messageQueue.Dequeue(ctx, limit)
		if err == nil {
			return messages, nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("dequeue context canceled after retry: %w", ctx.Err())
		}
	}

	return nil, err
}

func (es *ExecutionService) startQueueProcessorThread(run *executionRun) error {
	ctx := run.admissionCtx
	for {
		reservedSlots, err := es.reserveWorkerSlots(ctx)
		if err != nil {
			return err
		}
		messages, err := es.dequeueWithRetry(ctx, reservedSlots)
		if err != nil {
			es.releaseWorkerSlots(int(reservedSlots))
			if ctx.Err() != nil {
				return fmt.Errorf("queue processor context canceled while dequeuing: %w", ctx.Err())
			}
			slog.Error("dequeue failed after retries; command execution service remains active", "error", err)
			timer := time.NewTimer(es.config.MasterPollingInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return fmt.Errorf("queue processor context canceled after dequeue failure: %w", ctx.Err())
			case <-timer.C:
				continue
			}
		}
		if len(messages) > int(reservedSlots) {
			es.releaseWorkerSlots(int(reservedSlots))
			return fleeterror.NewInternalErrorf("dequeue returned %d messages for %d reserved worker slots", len(messages), reservedSlots)
		}
		es.releaseWorkerSlots(int(reservedSlots) - len(messages))

		if len(messages) == 0 {
			timer := time.NewTimer(es.config.MasterPollingInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return fmt.Errorf("queue processor context canceled while idle: %w", ctx.Err())
			case <-timer.C:
				continue
			}
		}

		for _, message := range messages {
			// The processor remains in the run wait group while it adds workers, so Wait
			// cannot finish before all worker registrations are complete.
			run.wg.Go(func() {
				defer func() { <-es.workerSemaphore }()
				es.processWithinTimeout(run.workCtx, message)
			})
		}
	}
}

// processWithinTimeout runs one dequeued command under its worker timeout. A
// firmware update also gets a progress window, so its install polling can
// outlast that timeout while the device keeps reporting progress.
func (es *ExecutionService) processWithinTimeout(workCtx context.Context, message queue.Message) {
	timeout := es.config.WorkerExecutionTimeout
	parent := workCtx
	if message.CommandType == commandtype.FirmwareUpdate {
		timeout = es.config.FirmwareUpdateTimeout
		window := newFirmwareProgressWindow(workCtx, timeout, func() {
			es.touchProcessingMessage(workCtx, message.ID)
		})
		defer window.stop()
		parent = withFirmwareProgressWindow(parent, window)
	}
	workerCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	es.workerProcessCommand(workerCtx, message)
}

func (es *ExecutionService) reserveWorkerSlots(ctx context.Context) (int32, error) {
	select {
	case es.workerSemaphore <- struct{}{}:
	case <-ctx.Done():
		return 0, fmt.Errorf("queue processor context canceled waiting for worker slot: %w", ctx.Err())
	}

	reserved := int32(1)
	for int(reserved) < cap(es.workerSemaphore) {
		select {
		case es.workerSemaphore <- struct{}{}:
			reserved++
		default:
			return reserved, nil
		}
	}
	return reserved, nil
}

func (es *ExecutionService) releaseWorkerSlots(count int) {
	for range count {
		<-es.workerSemaphore
	}
}

func upsertCommandOnDeviceStatus(workerError error) sqlc.DeviceCommandStatusEnum {
	if workerError != nil {
		return sqlc.DeviceCommandStatusEnumFAILED
	}
	return sqlc.DeviceCommandStatusEnumSUCCESS
}

// executeQueuedCommand owns a durable attempt across the entire command,
// including upload, install polling, and any follow-on reboot. Queue reaping
// cannot release this attempt while firmware execution is still outstanding.
func (es *ExecutionService) executeQueuedCommand(ctx context.Context, message queue.Message) (orgID, siteID int64, resultErr error) {
	ctx = context.WithValue(ctx, firmwareStatusCommandKey{}, message.ID)
	if message.CommandType == commandtype.DownloadLogs || message.CommandType == commandtype.BlinkLED || message.CommandType == commandtype.SetBoardIdentify {
		return es.executeCommandOnDevice(ctx, message.CommandType, message)
	}
	attempt, err := devicewrite.NewService(es.conn).BeginQueuedHost(ctx, message)
	if err != nil {
		return message.OrgID, 0, err
	}
	orgID, siteID, resultErr = es.executeCommandOnDevice(attempt.Context(ctx), message.CommandType, message)
	if resultErr == nil {
		// Preserve dispatch evidence for adapters that do not participate in Dispatch.
		// Finish distinguishes ordered writes from asynchronous operations.
		attempt.Accepted()
	}
	// A panic has no known physical outcome. Only complete the attempt after
	// execution returns normally; stack unwinding must leave it running.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dbWriteTimeout)
	defer cancel()
	if err := attempt.Finish(finishCtx, resultErr); err != nil {
		// Completion bookkeeping cannot change the physical execution outcome:
		// retrying a successful command would repeat its device side effects.
		// Finish leaves the unresolved attempt persisted for drain checks.
		slog.Error("failed to persist device write attempt completion",
			"message_id", message.ID, "device_id", message.DeviceID,
			"batch_uuid", message.BatchLogUUID, "error", err)
	}
	return orgID, siteID, resultErr
}

func (es *ExecutionService) workerProcessCommand(ctx context.Context, message queue.Message) {
	started := time.Now()
	if es.operationalMetrics != nil {
		es.operationalMetrics.CommandStarted(ctx, commandKindLabel(message.CommandType), commandClass(message.CommandType), message.CreatedAt)
	}
	// Step 1: Execute the command (pure execution, no queue status side-effects).
	orgID, siteID, workerError := es.executeQueuedCommand(ctx, message)

	if es.operationalMetrics != nil {
		es.operationalMetrics.CommandAttemptFinished(ctx, commandKindLabel(message.CommandType), commandClass(message.CommandType), commandOutcome(ctx, workerError), time.Since(started))
	}

	// Step 2: Atomically update queue status AND write device log in a single transaction.
	// If the queue row is no longer PROCESSING (reaped), the transaction commits
	// without changing queue status or the device log. A settled late failure
	// can still claim its one reconciliation retry by counting the reaped failure.
	dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), dbWriteTimeout)
	defer dbCancel()

	var (
		queueUpdated  bool
		queueTerminal bool
	)
	txErr := db.WithTransactionTimeoutNoResult(dbCtx, es.conn, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) error {
		// First: transition queue_message status (detects staleness via rowsAffected).
		updated, terminal, err := es.markQueueMessageStatus(dbCtx, q, message, workerError)
		if err != nil {
			return err
		}
		queueUpdated = updated
		queueTerminal = terminal
		if !updated {
			slog.Warn("skipping audit log for stale message",
				"message_id", message.ID, "device_id", message.DeviceID)
			if shouldRequeueRigConfig(message.CommandType, true, workerError) {
				return requeueSettledRigConfigMessages(dbCtx, q, []queue.Message{message})
			}
			return nil
		}
		if !terminal {
			return nil
		}

		// Second: write device log only if the queue transition succeeded.
		// Persist a sanitized reason so the activity-log detail RPC can surface
		// it to org members without leaking raw plugin/device-controlled text.
		// The raw err.Error() is still logged below via slog.Error for admins.
		if err := q.UpsertCommandOnDeviceLog(dbCtx, sqlc.UpsertCommandOnDeviceLogParams{
			Uuid:      message.BatchLogUUID,
			DeviceID:  message.DeviceID,
			Status:    upsertCommandOnDeviceStatus(workerError),
			UpdatedAt: time.Now(),
			ErrorInfo: sanitizedErrorInfo(workerError),
		}); err != nil {
			return err
		}
		if shouldRequeueRigConfig(message.CommandType, queueTerminal, workerError) {
			if err := q.RequeueRigConfigReconciliationAfterTerminalFailure(dbCtx, sqlc.RequeueRigConfigReconciliationAfterTerminalFailureParams{
				ContainerDeviceClass: int32(commonpb.DeviceClass_DEVICE_CLASS_CONTAINER),
				OrganizationID:       orgID,
				DeviceID:             message.DeviceID,
			}); err != nil {
				return fmt.Errorf("requeue rig config reconciliation after terminal command failure: %w", err)
			}
		}

		return nil
	})
	if txErr != nil {
		if es.operationalMetrics != nil {
			es.operationalMetrics.CommandPersistenceFailed(ctx, commandClass(message.CommandType))
		}
		slog.Error("error in post-execution transaction",
			"message_id", message.ID, "error", txErr)
		return
	}

	// Only emit fleet_command_total for terminal outcomes (SUCCESS / FAILED) that
	// actually landed: retries leaving the row PENDING and stale/reaped messages
	// are not terminal command results.
	if queueUpdated && queueTerminal {
		emitTerminalCommand(ctx, es.metricsEmitter, orgID, siteID, message.CommandType, workerError)
		if es.operationalMetrics != nil {
			es.operationalMetrics.CommandCommitted(ctx, commandKindLabel(message.CommandType), commandClass(message.CommandType), commandOutcome(ctx, workerError), message.CreatedAt)
		}
	}
}

func shouldRequeueRigConfig(commandType commandtype.Type, terminal bool, commandErr error) bool {
	return commandType == commandtype.ApplyCurtailmentConfig && terminal && commandErr != nil &&
		!devicewrite.IsUncertainDelivery(commandErr) &&
		!fleeterror.IsUnimplementedError(commandErr) &&
		(!fleeterror.IsFailedPreconditionError(commandErr) || errors.Is(commandErr, devicewrite.ErrStaleBinding))
}

// markQueueMessageStatus transitions the queue_message to its next state within an
// existing transaction. Returns (updated, terminal, err) where:
//   - updated is true when rowsAffected > 0 (the row was still PROCESSING),
//   - terminal is true when the resulting queue status is SUCCESS or FAILED
//
// (false, _, nil) means the row is no longer PROCESSING (stale/reaped)
func (es *ExecutionService) markQueueMessageStatus(ctx context.Context, q sqlc.Querier, message queue.Message, workerError error) (bool, bool, error) {
	var (
		result   sql.Result
		err      error
		terminal bool
	)

	switch {
	case workerError == nil:
		result, err = q.UpdateMessageStatus(ctx, sqlc.UpdateMessageStatusParams{
			ID:     message.ID,
			Status: sqlc.QueueStatusEnumSUCCESS,
		})
		terminal = true
	case devicewrite.IsUncertainDelivery(workerError),
		fleeterror.IsUnimplementedError(workerError),
		fleeterror.IsFailedPreconditionError(workerError):
		result, err = q.UpdateMessagePermanentlyFailed(ctx, sqlc.UpdateMessagePermanentlyFailedParams{
			ID:        message.ID,
			ErrorInfo: sql.NullString{String: workerError.Error(), Valid: true},
		})
		terminal = true
	default:
		maxRetries := es.messageQueue.MaxFailureRetries()
		result, err = q.UpdateMessageAfterFailure(ctx, sqlc.UpdateMessageAfterFailureParams{
			ID:         message.ID,
			RetryCount: maxRetries,
			ErrorInfo:  sql.NullString{String: workerError.Error(), Valid: true},
		})
		// Mirrors the SQL CASE: retry_count + 1 >= maxRetries leaves the row FAILED
		// (terminal); otherwise it goes back to PENDING for another attempt.
		terminal = message.RetryCount+1 >= maxRetries
	}

	if err != nil {
		return false, false, fleeterror.NewInternalErrorf("failed to update queue message status: %v", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, false, fleeterror.NewInternalErrorf("failed to read queue message transition result: %v", err)
	}
	return rowsAffected > 0, terminal, nil
}

// executeCommandOnDevice runs the command and returns the resolved owning org
// id along with the execution error (if any). It does NOT mark queue message
// status — the caller is responsible for that.
func (es *ExecutionService) executeCommandOnDevice(ctx context.Context, commandType commandtype.Type, message queue.Message) (int64, int64, error) {
	var passwordPayload *dto.UpdateMinerPasswordPayload
	if commandType == commandtype.UpdateMinerPassword {
		p, ok := openPasswordUpdate(es.encryptService, message.DeviceID, message.Payload)
		if !ok {
			return message.OrgID, 0, fleeterror.NewFailedPreconditionError("invalid encrypted password update")
		}
		passwordPayload = &p
	}

	minerInfo, err := es.resolveMinerForCommand(ctx, commandType, message.DeviceID, passwordPayload)
	if err != nil {
		if fleeterror.IsFailedPreconditionError(err) {
			return message.OrgID, 0, err
		}
		if commandType == commandtype.UpdateMinerPassword && fleeterror.IsAuthenticationError(err) {
			return message.OrgID, 0, fleeterror.NewFailedPreconditionErrorf("error getting miner connection info for deviceID: %d, %v", message.DeviceID, err)
		}
		if commandType == commandtype.ControlPowerFeed {
			// A feed write is never retried: a later attempt could cut power
			// long after the operator confirmed it.
			slog.WarnContext(ctx, "power feed command not sent", "device_id", message.DeviceID, "error", err)
			return message.OrgID, 0, powerFeedNotSent()
		}
		return message.OrgID, 0, fleeterror.NewInternalErrorf("error getting miner connection info for deviceID: %d, %v", message.DeviceID, err)
	}
	orgID := minerInfo.GetOrgID()
	siteID := minerInfo.GetSiteID()
	if message.OrgID != 0 && orgID != message.OrgID {
		return message.OrgID, 0, fleeterror.NewFailedPreconditionError("device organization changed before command execution")
	}
	if err := devicewrite.RecheckContext(ctx); err != nil {
		return orgID, siteID, err
	}

	switch commandType {
	case commandtype.Reboot:
		err = minerInfo.Reboot(ctx)
		if err == nil {
			es.clearFirmwareUpdateStatus(ctx, message.DeviceID)
		}
	case commandtype.StartMining:
		err = minerInfo.StartMining(ctx)
	case commandtype.StopMining:
		err = minerInfo.StopMining(ctx)
	case commandtype.SetCoolingMode:
		var p dto.CoolingModePayload
		coolingExtractErr := json.Unmarshal(message.Payload, &p)
		if coolingExtractErr != nil {
			return orgID, siteID, fleeterror.NewInternalErrorf("error unmarshalling command payload: %v", coolingExtractErr)
		}
		err = minerInfo.SetCoolingMode(ctx, p)
	case commandtype.SetPowerTarget:
		var p dto.PowerTargetPayload
		powerExtractErr := json.Unmarshal(message.Payload, &p)
		if powerExtractErr != nil {
			return orgID, siteID, fleeterror.NewInternalErrorf("error unmarshalling command payload: %v", powerExtractErr)
		}
		err = minerInfo.SetPowerTarget(ctx, p)
	case commandtype.UpdateMiningPools:
		var p dto.UpdateMiningPoolsPayload
		updateExtractErr := json.Unmarshal(message.Payload, &p)
		if updateExtractErr != nil {
			return orgID, siteID, fleeterror.NewInternalErrorf("error unmarshalling command payload: %v", updateExtractErr)
		}
		var workerNameToPersist string
		if p.ReapplyCurrentPoolsWithStoredWorkerName {
			var shouldUpdate bool
			p, workerNameToPersist, shouldUpdate, err = es.reapplyCurrentPoolsWithDesiredWorkerName(ctx, minerInfo, p)
			if err != nil {
				break
			}
			if !shouldUpdate {
				if workerNameToPersist == "" {
					return orgID, siteID, nil
				}
				return orgID, siteID, es.persistWorkerNameAfterPoolUpdate(ctx, message.DeviceID, minerInfo.GetID(), workerNameToPersist)
			}
		} else {
			p, err = es.applyMinerNameToPoolUsernames(ctx, minerInfo, p)
			if err != nil {
				break
			}
		}
		err = minerInfo.UpdateMiningPools(ctx, p)
		if err == nil && workerNameToPersist != "" {
			err = es.persistWorkerNameAfterPoolUpdate(ctx, message.DeviceID, minerInfo.GetID(), workerNameToPersist)
			if err != nil {
				err = fleeterror.NewInternalErrorf("failed to persist worker name after pool update: %v", err)
			}
		}
	case commandtype.DownloadLogs:
		err = minerInfo.DownloadLogs(ctx, message.BatchLogUUID)
	case commandtype.BlinkLED:
		err = minerInfo.BlinkLED(ctx)
	case commandtype.FirmwareUpdate:
		var p dto.FirmwareUpdatePayload
		if fwErr := json.Unmarshal(message.Payload, &p); fwErr != nil {
			err = fleeterror.NewInternalErrorf("error unmarshalling firmware update payload: %v", fwErr)
			break
		}
		// send delivers the firmware. It keeps the resolved path available
		// while plugins reopen it or a Fleet Node downloads the exact ID. A
		// saved checksum remains authoritative if the enqueue-time upload was
		// replaced while this command waited. A device that updates in steps
		// is sent the same file and request ID once per step, so each step
		// passes write admission like the first.
		send := func(ctx context.Context) error {
			reader, info, openErr := es.filesService.OpenFirmwareFileForExecution(p.FirmwareFileID, p.FirmwareChecksum)
			if openErr != nil {
				return fleeterror.NewInternalErrorf("error opening firmware file: %v", openErr)
			}
			defer reader.Close()
			return minerInfo.FirmwareUpdate(ctx, sdk.FirmwareFile{
				Reader:    reader,
				ID:        info.ID,
				Filename:  info.Filename,
				Size:      info.Size,
				SHA256:    info.SHA256,
				FilePath:  info.FilePath,
				RequestID: fmt.Sprintf("%s/%d", message.BatchLogUUID, message.ID),
			})
		}
		if err = send(ctx); err != nil {
			break
		}
		// Capture this before the first status probe: the miner may reboot while
		// that probe is in flight or between later install-status polls.
		uploadCompletedAt := time.Now()
		// The upload above keeps the worker's fixed timeout. Polling and the
		// reboot last as long as the device keeps reporting install progress.
		installCtx, stopInstall := firmwareProgressWindowFrom(ctx).context(ctx)
		defer stopInstall()
		shouldReboot, pollErr := es.pollFirmwareInstallStatus(installCtx, minerInfo, message.DeviceID, uploadCompletedAt, send)
		if pollErr != nil {
			err = pollErr
			break
		}
		if shouldReboot {
			if installCtx.Err() != nil {
				err = context.Cause(installCtx)
				break
			}
			err = es.rebootAfterFirmwareInstall(installCtx, minerInfo, message.DeviceID)
		}
	case commandtype.Unpair:
		err = minerInfo.Unpair(ctx)
		if err == nil {
			if unpairErr := es.handleUnpairPostProcessing(ctx, message.DeviceID); unpairErr != nil {
				slog.Error("unpair post-processing failed", "device_id", message.DeviceID, "error", unpairErr)
				err = unpairErr
			}
		}
	case commandtype.Curtail:
		var p dto.CurtailPayload
		if curtailExtractErr := json.Unmarshal(message.Payload, &p); curtailExtractErr != nil {
			// FailedPrecondition fails permanently on the first attempt;
			// Internal would burn MaxFailureRetries on a deterministic bug.
			return orgID, siteID, fleeterror.NewFailedPreconditionErrorf("error unmarshalling curtail payload: %v", curtailExtractErr)
		}
		if p.Level < int32(sdk.CurtailLevelEfficiency) || p.Level > int32(sdk.CurtailLevelFull) {
			return orgID, siteID, fleeterror.NewFailedPreconditionErrorf("invalid curtail level %d: must be %d (Efficiency) or %d (Full)", p.Level, sdk.CurtailLevelEfficiency, sdk.CurtailLevelFull)
		}
		err = minerInfo.Curtail(ctx, sdk.CurtailRequest{Level: sdk.CurtailLevel(p.Level)})
	case commandtype.Uncurtail:
		err = minerInfo.Uncurtail(ctx, sdk.UncurtailRequest{})
	case commandtype.SetTankMining:
		var payload scopedMiningPayload
		if decodeErr := json.Unmarshal(message.Payload, &payload); decodeErr != nil {
			return orgID, siteID, fleeterror.NewFailedPreconditionError("invalid tank mining payload")
		}
		controller, ok := minerInfo.(sdk.DeviceTankMiner)
		if !ok {
			return orgID, siteID, fleeterror.NewUnimplementedError("tank mining unsupported")
		}
		siteID = payload.SiteID
		err = es.executeTankMining(ctx, message.DeviceID, orgID, payload, controller)
	case commandtype.SetModuleMining:
		var payload scopedMiningPayload
		if decodeErr := json.Unmarshal(message.Payload, &payload); decodeErr != nil {
			return orgID, siteID, fleeterror.NewFailedPreconditionError("invalid module mining payload")
		}
		controller, ok := minerInfo.(sdk.DeviceModuleMiner)
		if !ok {
			return orgID, siteID, fleeterror.NewUnimplementedError("module mining unsupported")
		}
		siteID = payload.SiteID
		err = es.executeModuleMining(ctx, message.DeviceID, orgID, payload, controller)
	case commandtype.SetBoardIdentify:
		var payload boardIdentifyPayload
		if decodeErr := json.Unmarshal(message.Payload, &payload); decodeErr != nil {
			return orgID, siteID, fleeterror.NewFailedPreconditionError("invalid board identify payload")
		}
		controller, ok := minerInfo.(sdk.DeviceBoardIdentifier)
		if !ok {
			return orgID, siteID, fleeterror.NewUnimplementedError("board identify unsupported")
		}
		siteID = payload.SiteID
		err = es.executeBoardIdentify(ctx, message.DeviceID, orgID, payload, controller)
	case commandtype.ControlPowerFeed:
		var payload modulePowerFeedPayload
		if decodeErr := json.Unmarshal(message.Payload, &payload); decodeErr != nil {
			return orgID, siteID, fleeterror.NewFailedPreconditionError("invalid power feed write")
		}
		controller, ok := minerInfo.(sdk.DeviceContainerPowerFeed)
		if !ok {
			return orgID, siteID, fleeterror.NewUnimplementedError("power feed control unsupported")
		}
		siteID = payload.SiteID
		err = es.executeModulePowerFeed(ctx, message.DeviceID, orgID, payload, controller)
	case commandtype.ContainerMining:
		var payload containerMiningPayload
		if decodeErr := json.Unmarshal(message.Payload, &payload); decodeErr != nil {
			return orgID, siteID, fleeterror.NewFailedPreconditionError("invalid container mining write")
		}
		controller, ok := minerInfo.(sdk.DeviceContainerMining)
		if !ok {
			return orgID, siteID, fleeterror.NewUnimplementedError("container mining unsupported")
		}
		siteID = payload.SiteID
		err = es.executeContainerMining(ctx, message.DeviceID, orgID, payload, controller)
	case commandtype.ContainerAlarmAction:
		var payload containerAlarmPayload
		if decodeErr := json.Unmarshal(message.Payload, &payload); decodeErr != nil {
			return orgID, siteID, fleeterror.NewFailedPreconditionError("invalid container alarm payload")
		}
		controller, ok := minerInfo.(sdk.DeviceContainerAlarmController)
		if !ok {
			return orgID, siteID, fleeterror.NewUnimplementedError("container alarm actions unsupported")
		}
		siteID = payload.SiteID
		err = es.executeContainerAlarm(ctx, message.DeviceID, orgID, payload, controller)
	case commandtype.SetContainerControl:
		var payload sdk.ContainerControlRequest
		if decodeErr := json.Unmarshal(message.Payload, &payload); decodeErr != nil {
			return orgID, siteID, fleeterror.NewFailedPreconditionError("invalid equipment payload")
		}
		if validationErr := payload.Validate(); validationErr != nil {
			return orgID, siteID, fleeterror.NewFailedPreconditionError(validationErr.Error())
		}
		controller, ok := minerInfo.(sdk.DeviceContainerController)
		if !ok {
			return orgID, siteID, fleeterror.NewUnimplementedError("equipment commands unsupported")
		}
		if writeErr := controller.SetContainerControl(ctx, payload); writeErr != nil {
			// An ambiguous timeout/disconnect must not enqueue a second physical write.
			return orgID, siteID, fleeterror.NewFailedPreconditionErrorf("equipment state unconfirmed: %v", writeErr)
		}
	case commandtype.ApplyCurtailmentConfig:
		var queuePayload curtailmentConfigQueuePayload
		if configExtractErr := json.Unmarshal(message.Payload, &queuePayload); configExtractErr != nil {
			return orgID, siteID, fleeterror.NewFailedPreconditionErrorf("error unmarshalling curtailment config payload: %v", configExtractErr)
		}
		dispatchPayload, prepareErr := es.prepareCurtailmentConfigPayload(queuePayload)
		if prepareErr != nil {
			return orgID, siteID, prepareErr
		}
		configurator, ok := minerInfo.(interfaces.MinerCurtailmentConfigurator)
		if !ok {
			return orgID, siteID, fleeterror.NewFailedPreconditionError("miner does not support curtailment configuration")
		}
		err = configurator.ApplyCurtailmentConfig(ctx, dispatchPayload)
	case commandtype.UpdateMinerPassword:
		p := *passwordPayload

		var encryptedCredentials *gatewaypb.EncryptedCredentials
		updater, nodeRoute := minerInfo.(interfaces.MinerPasswordCredentialUpdater)
		if nodeRoute != (p.EncryptedPasswordUpdate != nil) {
			return orgID, siteID, fleeterror.NewFailedPreconditionError("password update does not match the device route")
		}
		if nodeRoute {
			encryptedCredentials, err = updater.UpdateMinerPasswordWithCredentials(ctx, p)
		} else {
			err = minerInfo.UpdateMinerPassword(ctx, p)
		}
		if err != nil {
			if fleeterror.IsAuthenticationError(err) {
				err = fleeterror.NewFailedPreconditionErrorf("miner rejected current password: %v", err)
			}
			break
		}

		// Surface a persistence failure as a command error: the on-device password
		// already changed, so a silent success would leave Fleet with stale credentials.
		if dbErr := es.persistUpdatedMinerPassword(ctx, message.DeviceID, orgID, minerInfo, p, encryptedCredentials); dbErr != nil {
			slog.Error("device password updated but database sync failed",
				"device_id", message.DeviceID, "error", dbErr)
			err = fleeterror.NewFailedPreconditionErrorf(
				"device %d password changed on-device but credential persistence failed: %v",
				message.DeviceID, dbErr)
			es.minerService.InvalidateMiner(minerInfo.GetID())
			break
		}

		// Clear the DEFAULT_PASSWORD remediation state (no-op for already-PAIRED rows).
		if resetErr := es.deviceStore.UpdateDevicePairingStatusByIdentifier(
			ctx, string(minerInfo.GetID()), string(sqlc.PairingStatusEnumPAIRED)); resetErr != nil {
			slog.Error("password updated but pairing-status reset failed",
				"device_id", message.DeviceID, "error", resetErr)
		}

		// Evict so the next lookup re-reads updated credentials from DB.
		es.minerService.InvalidateMiner(minerInfo.GetID())
	case commandtype.FrigateServerUpdate, commandtype.RunDryCoolerFanReversal:
		// Fleet admits these procedures directly.
		return orgID, siteID, fleeterror.NewInternalErrorf("command type %v is not a queued command", commandType)
	default:
		return orgID, siteID, fleeterror.NewInternalErrorf("unsupported command type: %v", commandType)
	}

	if err != nil {
		if fleeterror.IsAuthenticationError(err) {
			es.minerService.InvalidateMiner(minerInfo.GetID())
		}
		slog.Error("command execution failed", "command", commandType, "device_id", message.DeviceID, "batch_uuid", message.BatchLogUUID, "error", err)
	}
	return orgID, siteID, err
}

func (es *ExecutionService) prepareCurtailmentConfigPayload(payload curtailmentConfigQueuePayload) (dto.ApplyCurtailmentConfigPayload, error) {
	if payload.LocalConfigCiphertext != "" {
		if payload.FleetNodeEncryptedConfig != nil {
			return dto.ApplyCurtailmentConfigPayload{}, fleeterror.NewFailedPreconditionError("curtailment config payload has multiple encrypted representations")
		}
		if es.encryptService == nil {
			return dto.ApplyCurtailmentConfigPayload{}, fleeterror.NewInternalError("curtailment config decryption is not configured")
		}
		plaintext, err := es.encryptService.Decrypt(payload.LocalConfigCiphertext)
		if err != nil {
			return dto.ApplyCurtailmentConfigPayload{}, fleeterror.NewFailedPreconditionErrorf("decrypt local curtailment config: %v", err)
		}
		defer clear(plaintext)
		var config sdk.CurtailmentConfig
		if err := json.Unmarshal(plaintext, &config); err != nil {
			return dto.ApplyCurtailmentConfigPayload{}, fleeterror.NewFailedPreconditionErrorf("unmarshal local curtailment config: %v", err)
		}
		return dto.ApplyCurtailmentConfigPayload{Config: &config}, nil
	}
	if payload.FleetNodeEncryptedConfig == nil {
		return dto.ApplyCurtailmentConfigPayload{}, fleeterror.NewFailedPreconditionError("curtailment config payload is missing an encrypted config")
	}
	return dto.ApplyCurtailmentConfigPayload{EncryptedConfig: payload.FleetNodeEncryptedConfig}, nil
}

func (es *ExecutionService) resolveMinerForCommand(ctx context.Context, commandType commandtype.Type, deviceID int64, passwordPayload *dto.UpdateMinerPasswordPayload) (interfaces.Miner, error) {
	var (
		miner interfaces.Miner
		err   error
	)
	if commandType == commandtype.UpdateMinerPassword && passwordPayload != nil && passwordPayload.EncryptedPasswordUpdate == nil {
		miner, err = es.minerService.GetMinerForPasswordUpdate(ctx, deviceID, passwordPayload.CurrentPassword)
	} else {
		miner, err = es.minerService.GetMinerForCommand(ctx, deviceID)
	}
	if err != nil {
		return nil, err
	}
	return miner, nil
}

func (es *ExecutionService) applyMinerNameToPoolUsernames(
	ctx context.Context,
	minerInfo interfaces.Miner,
	payload dto.UpdateMiningPoolsPayload,
) (dto.UpdateMiningPoolsPayload, error) {
	if !payloadRequiresMinerName(payload) {
		return payload, nil
	}

	minerName, err := es.getMinerWorkerName(ctx, minerInfo)
	if err != nil {
		return dto.UpdateMiningPoolsPayload{}, err
	}
	if minerName == "" {
		return payload, nil
	}

	payload.DefaultPool.Username = appendMinerNameToPoolUsername(payload.DefaultPool, minerName)
	if payload.Backup1Pool != nil {
		payload.Backup1Pool.Username = appendMinerNameToPoolUsername(*payload.Backup1Pool, minerName)
	}
	if payload.Backup2Pool != nil {
		payload.Backup2Pool.Username = appendMinerNameToPoolUsername(*payload.Backup2Pool, minerName)
	}

	return payload, nil
}

func (es *ExecutionService) reapplyCurrentPoolsWithDesiredWorkerName(
	ctx context.Context,
	minerInfo interfaces.Miner,
	payload dto.UpdateMiningPoolsPayload,
) (dto.UpdateMiningPoolsPayload, string, bool, error) {
	desiredWorkerName, err := es.getDesiredWorkerNameForPoolReapply(ctx, minerInfo, payload)
	if err != nil {
		return dto.UpdateMiningPoolsPayload{}, "", false, err
	}
	if desiredWorkerName == "" {
		return dto.UpdateMiningPoolsPayload{}, "", false, nil
	}

	reader, ok := minerInfo.(interfaces.StoredMiningPoolReader)
	if !ok {
		return dto.UpdateMiningPoolsPayload{}, "", false, fleeterror.NewFailedPreconditionError("cannot update worker name without verified stored pool credentials")
	}
	currentPools, err := reader.GetStoredMiningPools(ctx)
	if err != nil {
		return dto.UpdateMiningPoolsPayload{}, "", false, err
	}
	if len(currentPools) == 0 {
		return dto.UpdateMiningPoolsPayload{}, desiredWorkerName, false, nil
	}

	rebuilt, err := buildCurrentPoolsPayloadWithWorkerName(currentPools, desiredWorkerName)
	if err != nil {
		return dto.UpdateMiningPoolsPayload{}, "", false, err
	}
	return rebuilt, desiredWorkerName, true, nil
}

func payloadRequiresMinerName(payload dto.UpdateMiningPoolsPayload) bool {
	if shouldAppendMinerName(payload.DefaultPool) {
		return true
	}
	if payload.Backup1Pool != nil && shouldAppendMinerName(*payload.Backup1Pool) {
		return true
	}
	return payload.Backup2Pool != nil && shouldAppendMinerName(*payload.Backup2Pool)
}

func (es *ExecutionService) getMinerWorkerName(ctx context.Context, minerInfo interfaces.Miner) (string, error) {
	lookupCtx, cancel := workerNameLookupContext(ctx)
	defer cancel()

	if workerName, err := currentMinerWorkerName(lookupCtx, minerInfo); err != nil {
		slog.Debug("failed to read current mining pools for worker-name lookup",
			"device_id", minerInfo.GetID(),
			"error", err)
	} else if workerName != "" {
		return workerName, nil
	}

	props, err := es.deviceStore.GetDevicePropertiesForRename(
		ctx,
		minerInfo.GetOrgID(),
		[]string{string(minerInfo.GetID())},
		false,
	)
	if err != nil {
		return "", fleeterror.NewInternalErrorf("failed to get miner name for pool assignment: %v", err)
	}
	if len(props) == 0 {
		return "", fleeterror.NewNotFoundErrorf("device properties not found for device %s", minerInfo.GetID())
	}

	return storedMinerWorkerName(props[0]), nil
}

func (es *ExecutionService) getStoredWorkerName(ctx context.Context, minerInfo interfaces.Miner) (string, error) {
	props, err := es.deviceStore.GetDevicePropertiesForRename(
		ctx,
		minerInfo.GetOrgID(),
		[]string{string(minerInfo.GetID())},
		false,
	)
	if err != nil {
		return "", fleeterror.NewInternalErrorf("failed to get stored worker name for pool reapply: %v", err)
	}
	if len(props) == 0 {
		return "", fleeterror.NewNotFoundErrorf("device properties not found for device %s", minerInfo.GetID())
	}

	return strings.TrimSpace(props[0].WorkerName), nil
}

func (es *ExecutionService) getDesiredWorkerNameForPoolReapply(
	ctx context.Context,
	minerInfo interfaces.Miner,
	payload dto.UpdateMiningPoolsPayload,
) (string, error) {
	if workerName := strings.TrimSpace(payload.DesiredWorkerName); workerName != "" {
		return workerName, nil
	}

	return es.getStoredWorkerName(ctx, minerInfo)
}

func currentMinerWorkerName(ctx context.Context, minerInfo interfaces.Miner) (string, error) {
	pools, err := minerInfo.GetMiningPools(ctx)
	if err != nil {
		return "", err
	}

	return configuredMinerWorkerName(pools), nil
}

func workerNameLookupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := workerNameLookupTimeout
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return context.WithCancel(ctx)
		}

		// Keep at least half of the remaining worker deadline for the actual pool update.
		lookupBudget := remaining / 2
		if lookupBudget <= 0 {
			lookupBudget = remaining
		}
		if lookupBudget < timeout {
			timeout = lookupBudget
		}
	}

	return context.WithTimeout(ctx, timeout)
}

func configuredMinerWorkerName(pools []interfaces.MinerConfiguredPool) string {
	primaryPool, ok := primaryConfiguredMinerPool(pools)
	if !ok {
		return ""
	}

	return workername.FromPoolUsername(primaryPool.Username)
}

func primaryConfiguredMinerPool(pools []interfaces.MinerConfiguredPool) (interfaces.MinerConfiguredPool, bool) {
	if len(pools) == 0 {
		return interfaces.MinerConfiguredPool{}, false
	}

	primaryPool := pools[0]
	for _, pool := range pools[1:] {
		if pool.Priority < primaryPool.Priority {
			primaryPool = pool
		}
	}

	return primaryPool, true
}

func storedMinerWorkerName(props stores.DeviceRenameProperties) string {
	if workerName := strings.TrimSpace(props.WorkerName); workerName != "" {
		return workerName
	}

	return strings.TrimSpace(props.MacAddress)
}

func (es *ExecutionService) persistWorkerNameAfterPoolUpdate(
	ctx context.Context,
	deviceID int64,
	deviceIdentifier models.DeviceIdentifier,
	workerName string,
) error {
	if es.conn == nil {
		return es.deviceStore.UpdateWorkerName(ctx, deviceIdentifier, workerName)
	}

	return db.WithTransactionNoResult(ctx, es.conn, func(q sqlc.Querier) error {
		affected, err := q.UpdateDeviceWorkerName(ctx, sqlc.UpdateDeviceWorkerNameParams{
			DeviceIdentifier: string(deviceIdentifier),
			WorkerName:       sql.NullString{String: workerName, Valid: workerName != ""},
		})
		if err != nil {
			return fleeterror.NewInternalErrorf("failed to update worker name for device %s: %v", deviceIdentifier, err)
		}
		if affected == 0 {
			return fleeterror.NewNotFoundErrorf("device not found for worker name update with identifier=%s", deviceIdentifier)
		}

		return q.UpdateDeviceWorkerNamePoolSyncStatusByID(ctx, sqlc.UpdateDeviceWorkerNamePoolSyncStatusByIDParams{
			ID: deviceID,
			WorkerNamePoolSyncStatus: sqlc.NullWorkerNamePoolSyncStatusEnum{
				WorkerNamePoolSyncStatusEnum: sqlc.WorkerNamePoolSyncStatusEnum(workername.PoolSyncStatusPoolUpdatedSuccessfully),
				Valid:                        true,
			},
		})
	})
}

func buildCurrentPoolsPayloadWithWorkerName(
	currentPools []interfaces.MinerStoredPool,
	desiredWorkerName string,
) (dto.UpdateMiningPoolsPayload, error) {
	if len(currentPools) == 0 || len(currentPools) > 3 {
		return dto.UpdateMiningPoolsPayload{}, fleeterror.NewFailedPreconditionError("cannot update worker name with invalid stored pool slots")
	}
	sortedPools := sortedStoredPoolsByPriority(currentPools)
	for i, pool := range sortedPools {
		if int(pool.Priority) != i {
			return dto.UpdateMiningPoolsPayload{}, fleeterror.NewFailedPreconditionError("cannot update worker name with invalid stored pool slots")
		}
	}
	defaultPool, err := storedPoolToPayload(sortedPools[0], desiredWorkerName)
	if err != nil {
		return dto.UpdateMiningPoolsPayload{}, err
	}
	payload := dto.UpdateMiningPoolsPayload{
		DefaultPool: defaultPool,
	}

	if len(sortedPools) > 1 {
		backup, err := storedPoolToPayload(sortedPools[1], desiredWorkerName)
		if err != nil {
			return dto.UpdateMiningPoolsPayload{}, err
		}
		payload.Backup1Pool = &backup
	}
	if len(sortedPools) > 2 {
		backup, err := storedPoolToPayload(sortedPools[2], desiredWorkerName)
		if err != nil {
			return dto.UpdateMiningPoolsPayload{}, err
		}
		payload.Backup2Pool = &backup
	}

	return payload, nil
}

func sortedStoredPoolsByPriority(currentPools []interfaces.MinerStoredPool) []interfaces.MinerStoredPool {
	sortedPools := append([]interfaces.MinerStoredPool(nil), currentPools...)
	sort.SliceStable(sortedPools, func(i, j int) bool {
		return sortedPools[i].Priority < sortedPools[j].Priority
	})
	return sortedPools
}

func storedPoolToPayload(
	pool interfaces.MinerStoredPool,
	desiredWorkerName string,
) (dto.MiningPool, error) {
	// Unknown readback is not evidence of an empty password.
	if pool.Password == nil {
		return dto.MiningPool{}, fleeterror.NewFailedPreconditionError("cannot update worker name without verified stored pool credentials")
	}
	priority := uint32(0)
	if pool.Priority > 0 {
		priority = uint32(pool.Priority)
	}

	return dto.MiningPool{
		Priority: priority,
		URL:      pool.URL,
		Username: rewritePoolUsernameWithStoredWorkerName(pool.Username, desiredWorkerName),
		Password: *pool.Password,
	}, nil
}

func rewritePoolUsernameWithStoredWorkerName(username string, desiredWorkerName string) string {
	trimmedUsername := strings.TrimSpace(username)
	if trimmedUsername == "" || desiredWorkerName == "" {
		return trimmedUsername
	}

	baseUsername := normalizePoolUsernameBase(trimmedUsername)
	if baseUsername == "" {
		return trimmedUsername
	}

	return baseUsername + "." + desiredWorkerName
}

func appendMinerNameToPoolUsername(pool dto.MiningPool, minerName string) string {
	if !shouldAppendMinerName(pool) {
		return pool.Username
	}

	baseUsername := normalizePoolUsernameBase(pool.Username)
	if baseUsername == "" {
		return pool.Username
	}

	return baseUsername + "." + minerName
}

func shouldAppendMinerName(pool dto.MiningPool) bool {
	return pool.AppendMinerName && shouldAppendMinerNameToUsername(pool.Username)
}

func shouldAppendMinerNameToUsername(username string) bool {
	trimmed := strings.TrimSpace(username)
	return trimmed != "" && !strings.Contains(trimmed, ".")
}

func normalizePoolUsernameBase(username string) string {
	trimmed := strings.TrimSpace(username)
	if trimmed == "" {
		return ""
	}

	firstSeparator := strings.Index(trimmed, ".")
	if firstSeparator <= 0 || firstSeparator == len(trimmed)-1 {
		return trimmed
	}

	return strings.TrimSpace(trimmed[:firstSeparator])
}

// handleUnpairPostProcessing updates device pairing status and unregisters from telemetry after successful unpair
func (es *ExecutionService) handleUnpairPostProcessing(ctx context.Context, deviceID int64) error {
	deviceIdentifier, err := db.WithTransaction(ctx, es.conn, func(q sqlc.Querier) (string, error) {
		return q.GetDeviceIdentifierByID(ctx, deviceID)
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to get device identifier by ID: %v", err)
	}

	if err := es.deviceStore.UpdateDevicePairingStatusByIdentifier(ctx, deviceIdentifier, string(sqlc.PairingStatusEnumUNPAIRED)); err != nil {
		return fleeterror.NewInternalErrorf("failed to update device pairing status to UNPAIRED: %v", err)
	}

	slog.Info("device pairing status updated to UNPAIRED", "device_identifier", deviceIdentifier)

	// Evict the cached miner immediately. This is unconditional so that any
	// command queued after this point always fetches fresh state from the DB,
	// regardless of whether the telemetry cleanup below succeeds.
	es.minerService.InvalidateMiner(models.DeviceIdentifier(deviceIdentifier))

	if es.telemetryListener != nil {
		// Hard failure: if the scheduler cannot remove the device it will keep
		// polling an UNPAIRED device, and continued auth failures can flip the
		// pairing status away from UNPAIRED. Return an error so the command queue
		// retries until cleanup succeeds.
		if err := es.telemetryListener.RemoveDevices(ctx, tmodels.DeviceIdentifier(deviceIdentifier)); err != nil {
			return fleeterror.NewInternalErrorf("failed to unregister device from telemetry after unpair: %v", err)
		}
		slog.Info("device unregistered from telemetry", "device_identifier", deviceIdentifier)
	}

	return nil
}

const firmwareInstallGraceWindow = 60 * time.Second

// firmwareInstallPollInterval is a var so tests can shorten it.
var firmwareInstallPollInterval = 10 * time.Second

// firmwareProgressWindow is the time a firmware command has left. It starts
// as the firmware update timeout and restarts whenever the device reports a
// higher install percentage than before. An update that keeps advancing, such
// as a container that updates one module at a time, is therefore not timed
// out, and one that stops advancing is timed out as before. Progress is a
// whole percentage from 0 to 100, which bounds how often the window restarts.
type firmwareProgressWindow struct {
	ctx       context.Context //nolint:containedctx // The window is the lifetime of one command's install polling.
	cancel    context.CancelCauseFunc
	timer     *time.Timer
	timeout   time.Duration
	best      int
	onAdvance func()
}

type firmwareProgressWindowKey struct{}

func newFirmwareProgressWindow(parent context.Context, timeout time.Duration, onAdvance func()) *firmwareProgressWindow {
	ctx, cancel := context.WithCancelCause(parent)
	return &firmwareProgressWindow{
		ctx: ctx, cancel: cancel, timeout: timeout, best: -1, onAdvance: onAdvance,
		timer: time.AfterFunc(timeout, func() { cancel(context.DeadlineExceeded) }),
	}
}

func withFirmwareProgressWindow(ctx context.Context, window *firmwareProgressWindow) context.Context {
	return context.WithValue(ctx, firmwareProgressWindowKey{}, window)
}

// firmwareProgressWindowFrom returns nil when the command has no window, in
// which case its context alone bounds it.
func firmwareProgressWindowFrom(ctx context.Context) *firmwareProgressWindow {
	window, _ := ctx.Value(firmwareProgressWindowKey{}).(*firmwareProgressWindow)
	return window
}

func (w *firmwareProgressWindow) stop() {
	w.timer.Stop()
	w.cancel(context.Canceled)
}

// advance restarts the window when progress is a percentage higher than any
// reported before.
func (w *firmwareProgressWindow) advance(progress *int) {
	if w == nil || progress == nil || *progress <= w.best || *progress > 100 || w.ctx.Err() != nil {
		return
	}
	w.best = *progress
	w.timer.Reset(w.timeout)
	if w.onAdvance != nil {
		w.onAdvance()
	}
}

// context returns a context that keeps ctx's values and ends with the window
// instead of with ctx. Without a window it returns ctx.
func (w *firmwareProgressWindow) context(ctx context.Context) (context.Context, context.CancelFunc) {
	if w == nil {
		return ctx, func() {}
	}
	windowed, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	stop := context.AfterFunc(w.ctx, func() { cancel(context.Cause(w.ctx)) })
	return windowed, func() {
		stop()
		cancel(context.Canceled)
	}
}

// touchProcessingMessage keeps the periodic reaper from failing a command
// whose device still reports progress.
func (es *ExecutionService) touchProcessingMessage(ctx context.Context, messageID int64) {
	if es.conn == nil {
		return
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dbWriteTimeout)
	defer cancel()
	err := db.WithTransactionNoResult(dbCtx, es.conn, func(q sqlc.Querier) error {
		return q.TouchProcessingMessage(dbCtx, messageID)
	})
	if err != nil {
		slog.Warn("failed to record firmware update progress on its queue message", "message_id", messageID, "error", err)
	}
}

// clearFirmwareUpdateStatus resets stale firmware statuses back to ACTIVE after
// a reboot command or firmware cleanup path, allowing telemetry to take over
// status management.
func firmwareStatusErrorMessage(status *sdk.FirmwareUpdateStatus) string {
	if status.Error != nil && *status.Error != "" {
		return *status.Error
	}
	return "unknown error"
}

func (es *ExecutionService) clearFirmwareUpdateStatus(ctx context.Context, deviceID int64) {
	if es.conn == nil {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	deviceIdentifier, err := db.WithTransaction(cleanupCtx, es.conn, func(q sqlc.Querier) (string, error) {
		return q.GetDeviceIdentifierByID(cleanupCtx, deviceID)
	})
	if err != nil {
		slog.Warn("failed to resolve device identifier for firmware status cleanup", "device_id", deviceID, "error", err)
		return
	}
	devID := tmodels.DeviceIdentifier(deviceIdentifier)

	es.clearFirmwareUpdateStatusForDevice(cleanupCtx, deviceID, devID)
}

func (es *ExecutionService) clearFirmwareUpdateStatusForDevice(ctx context.Context, deviceID int64, devID tmodels.DeviceIdentifier) {
	err := es.withFirmwareStatusWrite(ctx, func(ctx context.Context) error {
		statuses, err := es.deviceStore.GetDeviceStatusForDeviceIdentifiers(ctx, []tmodels.DeviceIdentifier{devID})
		if err != nil {
			return err
		}
		status := statuses[devID]
		if status != models.MinerStatusRebootRequired && status != models.MinerStatusUpdating {
			return nil
		}
		return es.deviceStore.UpsertDeviceStatus(ctx, devID, models.MinerStatusActive, "")
	})
	if err != nil {
		slog.Warn("failed to clear firmware update status", "device_id", deviceID, "error", err)
	}
}

// pollFirmwareInstallStatus polls the rig's install status after a successful firmware
// upload until installation completes or fails. Devices without install-status
// reporting are still reboot-ready after upload success; capability dispatch has
// already verified reboot support for firmware updates. For polling-capable
// devices, status transitions to UPDATING while installation runs, then
// REBOOT_REQUIRED on installation. Post-boot states also check uptime before
// requesting another reboot; confirmation state alone is insufficient because
// older firmware can reconstruct it after only an API-service restart.
//
// Status polls are not admitted as device writes. A device whose update has a
// further step that changes it reports sdk.FirmwareStateContinue, and resend
// delivers the firmware command again so that step passes write admission.
func (es *ExecutionService) pollFirmwareInstallStatus(
	ctx context.Context,
	minerInfo interfaces.Miner,
	deviceID int64,
	uploadCompletedAt time.Time,
	resend func(context.Context) error,
) (bool, error) {
	provider, canPoll := minerInfo.(interfaces.FirmwareUpdateStatusProvider)
	if !canPoll {
		slog.Info("firmware update status provider unavailable, rebooting after upload", "device_id", deviceID)
		es.markFirmwareRebootRequired(ctx, deviceID)
		return true, nil
	}

	probeStatus, probeErr := provider.GetFirmwareUpdateStatus(ctx)
	if probeErr == nil && probeStatus == nil {
		slog.Info("firmware update status provider does not report install status, rebooting after upload", "device_id", deviceID)
		es.markFirmwareRebootRequired(ctx, deviceID)
		return true, nil
	}

	deviceIdentifier, err := db.WithTransaction(ctx, es.conn, func(q sqlc.Querier) (string, error) {
		return q.GetDeviceIdentifierByID(ctx, deviceID)
	})
	if err != nil {
		return false, fleeterror.NewInternalErrorf("failed to resolve device identifier for firmware status polling: %v", err)
	}

	devID := tmodels.DeviceIdentifier(deviceIdentifier)

	shouldReboot, pollResult := es.doPollFirmwareInstall(ctx, minerInfo, provider, devID, deviceID, uploadCompletedAt, probeStatus, probeErr, resend)

	if pollResult != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if upsertErr := es.upsertFirmwareStatus(cleanupCtx, devID, models.MinerStatusActive, ""); upsertErr != nil {
			slog.Warn("failed to clear firmware update status after polling failure", "device_id", deviceID, "error", upsertErr)
		}
	}
	return shouldReboot, pollResult
}

func (es *ExecutionService) markFirmwareRebootRequired(ctx context.Context, deviceID int64) {
	if es.conn == nil || es.deviceStore == nil {
		return
	}
	deviceIdentifier, err := db.WithTransaction(ctx, es.conn, func(q sqlc.Querier) (string, error) {
		return q.GetDeviceIdentifierByID(ctx, deviceID)
	})
	if err != nil {
		slog.Warn("failed to resolve device identifier for firmware reboot status", "device_id", deviceID, "error", err)
		return
	}

	devID := tmodels.DeviceIdentifier(deviceIdentifier)
	if upsertErr := es.upsertFirmwareStatus(ctx, devID, models.MinerStatusRebootRequired, ""); upsertErr != nil {
		slog.Warn("failed to set firmware status to REBOOT_REQUIRED before automatic reboot", "device_id", deviceID, "error", upsertErr)
	}
}

func (es *ExecutionService) doPollFirmwareInstall(ctx context.Context, minerInfo interfaces.Miner, provider interfaces.FirmwareUpdateStatusProvider, devID tmodels.DeviceIdentifier, deviceID int64, uploadCompletedAt time.Time, probeStatus *sdk.FirmwareUpdateStatus, probeErr error, resend func(context.Context) error) (bool, error) {
	if upsertErr := es.upsertFirmwareStatus(ctx, devID, models.MinerStatusUpdating, ""); upsertErr != nil {
		slog.Warn("failed to set device status to UPDATING", "device_id", deviceID, "error", upsertErr)
	}

	ticker := time.NewTicker(firmwareInstallPollInterval)
	defer ticker.Stop()

	handleStatus := func(status *sdk.FirmwareUpdateStatus, pollErr error) (finished bool, shouldReboot bool, result error) {
		if pollErr != nil {
			slog.Warn("firmware install status poll failed", "device_id", deviceID, "error", pollErr)
			return false, false, nil
		}
		if status == nil {
			return false, false, nil
		}

		switch status.State {
		case "completed":
			es.clearFirmwareUpdateStatus(ctx, deviceID)
			return true, false, nil

		case "success", "confirming":
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dbWriteTimeout)
			defer cancel()
			// These states can arrive after an external reboot. Retain the upload
			// boundary independently of when Fleet happened to observe the state,
			// so later telemetry can recover even if this metrics probe fails.
			if err := es.withFirmwareStatusWrite(cleanupCtx, func(ctx context.Context) error {
				return es.deviceStore.MarkFirmwareRebootRequiredStatus(ctx, devID, uploadCompletedAt)
			}); err != nil {
				slog.Error("failed to persist firmware reboot boundary, falling back to automatic reboot", "device_id", deviceID, "error", err)
				return true, true, nil
			}
			if es.reconcileRebootAfterFirmwareUpload(ctx, minerInfo, devID, uploadCompletedAt) {
				return true, false, nil
			}
			return true, true, nil

		case "installed":
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dbWriteTimeout)
			defer cancel()
			if upsertErr := es.upsertFirmwareStatus(cleanupCtx, devID, models.MinerStatusRebootRequired, ""); upsertErr != nil {
				slog.Error("firmware install completed but failed to persist REBOOT_REQUIRED, treating as success to avoid re-upload", "device_id", deviceID, "error", upsertErr)
			}
			slog.Info("firmware install completed, rebooting device", "device_id", deviceID)
			return true, true, nil

		case "installing", "downloaded":
			slog.Debug("firmware install in progress", "device_id", deviceID, "state", status.State, "progress", status.Progress)
			firmwareProgressWindowFrom(ctx).advance(status.Progress)

		case sdk.FirmwareStateContinue:
			// The next step changes the device, and a status poll is not
			// admitted as a device write. Sending the command again rechecks
			// admission; a command that lost it ends here, so the device
			// starts nothing further. At most one send follows each poll.
			slog.Debug("firmware update ready for its next step", "device_id", deviceID, "progress", status.Progress)
			firmwareProgressWindowFrom(ctx).advance(status.Progress)
			if err := resend(ctx); err != nil {
				return true, false, err
			}

		case "current", "available":
			if revertErr := firmwareInstallRevertedError(deviceID, status, time.Since(uploadCompletedAt)); revertErr != nil {
				return true, false, revertErr
			}
			slog.Debug("firmware install not started yet (grace window)", "device_id", deviceID, "state", status.State)

		case "error":
			return true, false, fleeterror.NewInternalErrorf("firmware install failed on device %d: %s", deviceID, firmwareStatusErrorMessage(status))

		case "failed":
			return true, false, fleeterror.NewFailedPreconditionErrorf("firmware update failed on device %d: %s", deviceID, firmwareStatusErrorMessage(status))

		default:
			slog.Debug("unexpected firmware install state", "device_id", deviceID, "state", status.State)
		}
		return false, false, nil
	}

	if finished, shouldReboot, result := handleStatus(probeStatus, probeErr); finished {
		return shouldReboot, result
	}

	for {
		select {
		case <-ctx.Done():
			return false, fleeterror.NewInternalErrorf("firmware install polling timed out for device %d", deviceID)
		case <-ticker.C:
			status, pollErr := provider.GetFirmwareUpdateStatus(ctx)
			if finished, shouldReboot, result := handleStatus(status, pollErr); finished {
				return shouldReboot, result
			}
		}
	}
}

// firmwareInstallRevertedError reports a post-upload `current` or `available`
// status as a failed install once the grace window has passed. Either status
// can carry an earlier catalog-check or update failure in Error, so that text
// only explains the revert and never fails the install on its own.
func firmwareInstallRevertedError(deviceID int64, status *sdk.FirmwareUpdateStatus, sinceUpload time.Duration) error {
	if sinceUpload <= firmwareInstallGraceWindow {
		return nil
	}
	if status.Error != nil && *status.Error != "" {
		return fleeterror.NewInternalErrorf("firmware install reverted to '%s' on device %d; rig reported update error: %s", status.State, deviceID, *status.Error)
	}
	return fleeterror.NewInternalErrorf("firmware install reverted to '%s' on device %d (install may have failed silently)", status.State, deviceID)
}

func (es *ExecutionService) reconcileRebootAfterFirmwareUpload(ctx context.Context, minerInfo interfaces.Miner, devID tmodels.DeviceIdentifier, uploadCompletedAt time.Time) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	metrics, err := minerInfo.GetDeviceMetrics(probeCtx)
	if err != nil {
		slog.Debug("unable to verify reboot after firmware upload", "device_id", devID, "error", err)
		return false
	}
	bootedAfter, valid := metrics.BootTimeLowerBound(time.Now())
	if !valid || uploadCompletedAt.IsZero() || !bootedAfter.After(uploadCompletedAt) {
		return false
	}
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), dbWriteTimeout)
	defer cleanupCancel()
	// Boot completion is independent of mining health or OTA activation. Normal
	// telemetry will determine ACTIVE/INACTIVE/error once this requirement clears.
	if err := es.withFirmwareStatusWrite(cleanupCtx, func(ctx context.Context) error {
		_, err := es.deviceStore.ReconcileRebootRequiredStatus(ctx, devID, bootedAfter, models.MinerStatusUnknown)
		return err
	}); err != nil {
		slog.Warn("confirmed reboot but failed to clear pending status; telemetry will retry", "device_id", devID, "error", err)
	}
	slog.Info("observed reboot after firmware upload, skipping redundant reboot", "device_id", devID)
	return true
}

func (es *ExecutionService) rebootAfterFirmwareInstall(ctx context.Context, minerInfo interfaces.Miner, deviceID int64) error {
	// Dispatch rechecks the fence; every failure after installation is non-retryable.
	if err := devicewrite.Dispatch(ctx, func(ctx context.Context) error { return minerInfo.Reboot(ctx) }); err != nil {
		slog.Error("firmware install completed but automatic reboot failed",
			"device_id", deviceID, "error", err)
		return fleeterror.NewFailedPreconditionErrorf(
			"firmware installed on device %d but automatic reboot failed: %v",
			deviceID, err)
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	es.clearFirmwareUpdateStatusForDevice(cleanupCtx, deviceID, minerInfo.GetID())
	return nil
}

var errMinerCredentialsMissing = errors.New("no miner credentials row for device")

func (es *ExecutionService) persistUpdatedMinerPassword(ctx context.Context, deviceID, orgID int64, minerInfo interfaces.Miner, payload dto.UpdateMinerPasswordPayload, encrypted *gatewaypb.EncryptedCredentials) error {
	if payload.EncryptedPasswordUpdate != nil {
		return es.persistFleetNodeMinerCredentials(ctx, deviceID, orgID, string(minerInfo.GetID()), encrypted)
	}
	return es.persistMinerPassword(ctx, deviceID, minerInfo.GetDriverName(), payload.NewPassword)
}

func (es *ExecutionService) persistFleetNodeMinerCredentials(ctx context.Context, deviceID, orgID int64, deviceIdentifier string, encrypted *gatewaypb.EncryptedCredentials) error {
	encodedUsername, encodedPassword, err := credentialblob.EncodeValid(encrypted)
	if errors.Is(err, credentialblob.ErrMissingCredentials) {
		return fleeterror.NewInternalErrorf("fleet node password update returned empty encrypted credentials")
	}
	if errors.Is(err, credentialblob.ErrMalformedCredentials) {
		return fleeterror.NewInternalErrorf("fleet node password update returned malformed encrypted credentials")
	}
	if err != nil {
		return fleeterror.NewInternalErrorf("encode fleet node password update credentials: %v", err)
	}
	return db.WithTransactionNoResult(ctx, es.conn, func(q sqlc.Querier) error {
		locked, err := q.LockDeviceByIdentifier(ctx, sqlc.LockDeviceByIdentifierParams{
			DeviceIdentifier: deviceIdentifier,
			OrgID:            orgID,
		})
		if err != nil {
			return err
		}
		if len(locked) == 0 {
			return fleeterror.NewFailedPreconditionErrorf("device %d is no longer available for credential repair", deviceID)
		}
		return q.UpsertMinerCredentials(ctx, sqlc.UpsertMinerCredentialsParams{
			DeviceID:    deviceID,
			UsernameEnc: encodedUsername,
			PasswordEnc: encodedPassword,
		})
	})
}

// A direct Proto device can complete its first password update before it has a credentials row.
func (es *ExecutionService) persistMinerPassword(ctx context.Context, deviceID int64, driverName, password string) error {
	err := es.updateMinerPasswordInDB(ctx, deviceID, password)
	if errors.Is(err, errMinerCredentialsMissing) && driverName == models.DriverNameProto {
		return es.insertProtoCredentials(ctx, deviceID, password)
	}
	return err
}

func (es *ExecutionService) insertProtoCredentials(ctx context.Context, deviceID int64, password string) error {
	usernameEnc, err := es.encryptService.Encrypt([]byte(models.ProtoDefaultUsername))
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to encrypt username: %v", err)
	}
	passwordEnc, err := es.encryptService.Encrypt([]byte(password))
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to encrypt password: %v", err)
	}

	return db.WithTransactionNoResult(ctx, es.conn, func(q sqlc.Querier) error {
		return q.UpsertMinerCredentials(ctx, sqlc.UpsertMinerCredentialsParams{
			DeviceID:    deviceID,
			UsernameEnc: usernameEnc,
			PasswordEnc: passwordEnc,
		})
	})
}

// updateMinerPasswordInDB encrypts and stores the miner password in the database
// after successful password update on the device. Username remains unchanged.
// Returns errMinerCredentialsMissing when no credentials row exists.
func (es *ExecutionService) updateMinerPasswordInDB(ctx context.Context, deviceID int64, password string) error {
	passwordEnc, err := es.encryptService.Encrypt([]byte(password))
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to encrypt password: %v", err)
	}

	rowsAffected, err := db.WithTransaction(ctx, es.conn, func(q sqlc.Querier) (int64, error) {
		return q.UpdateMinerPassword(ctx, sqlc.UpdateMinerPasswordParams{
			PasswordEnc: passwordEnc,
			DeviceID:    deviceID,
		})
	})
	if err != nil {
		return err
	}

	if rowsAffected == 0 {
		return errMinerCredentialsMissing
	}

	return nil
}

// A queued worker may return after operator recovery. Its status writes must
// hold the original queue row through the device status update.
type firmwareStatusCommandKey struct{}

func (es *ExecutionService) withFirmwareStatusWrite(ctx context.Context, write func(context.Context) error) error {
	messageID, queued := ctx.Value(firmwareStatusCommandKey{}).(int64)
	if !queued || messageID == 0 {
		return write(ctx)
	}
	return db.WithTransactionNoResult(ctx, es.conn, func(q sqlc.Querier) error {
		status, err := q.LockFirmwareStatusCommand(ctx, messageID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if status != sqlc.QueueStatusEnumPROCESSING {
			return nil
		}
		return write(db.WithTxQueries(ctx, q))
	})
}

func (es *ExecutionService) upsertFirmwareStatus(ctx context.Context, devID tmodels.DeviceIdentifier, status models.MinerStatus, details string) error {
	return es.withFirmwareStatusWrite(ctx, func(ctx context.Context) error {
		return es.deviceStore.UpsertDeviceStatus(ctx, devID, status, details)
	})
}
