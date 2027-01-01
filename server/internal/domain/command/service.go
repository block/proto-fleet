package command

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/sqlc-dev/pqtype"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/activity"
	activitymodels "github.com/block/proto-fleet/server/internal/domain/activity/models"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetmanagement"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/curtailmentconfig"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/passwordupdate"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/session"
	stores "github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	tmodels "github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/infrastructure/files"

	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	id "github.com/block/proto-fleet/server/internal/infrastructure/id"
	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
	"github.com/block/proto-fleet/server/internal/runtimepolicy"
	sdk "github.com/block/proto-fleet/server/sdk/v1"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	fleetpb "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
)

// TelemetryListener provides interface for telemetry registration/unregistration
type TelemetryListener interface {
	RemoveDevices(ctx context.Context, deviceIDs ...tmodels.DeviceIdentifier) error
}

type PluginCapabilitiesProvider interface {
	GetRawCapabilitiesForDevice(ctx context.Context, driverName, manufacturer, model string) sdk.Capabilities
}

type CommandProtocolChecker interface {
	SupportsCT1FanReversal(fleetNodeID int64) bool
	CommandProtocolUpgradeRequiredForVersion(fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion) bool
	CommandProtocolUpgradeRequiredForDispatch(fleetNodeID int64, minimumCommandProtocolVersion gatewaypb.CommandProtocolVersion) bool
}

// UserCredentialsVerifier provides interface for verifying user credentials
type UserCredentialsVerifier interface {
	VerifySessionCredentials(ctx context.Context, username, password string) error
}

// Service handles miner command operations
type Service struct {
	config *Config

	conn                *sql.DB
	executionService    *ExecutionService
	messageQueue        queue.MessageQueue
	statusService       *StatusService
	encryptService      *encrypt.Service
	filesService        *files.Service
	deviceStore         stores.DeviceStore
	userStore           stores.UserStore
	credentialsVerifier UserCredentialsVerifier
	telemetryListener   TelemetryListener
	pluginCaps          PluginCapabilitiesProvider
	protocolChecker     CommandProtocolChecker
	capabilityChecker   commandCapabilityChecker
	activitySvc         *activity.Service
	deviceResolver      DeviceIdentifierResolver

	resolveDeviceIDsOverride func(context.Context, []string) ([]int64, error)
	resolveDevicesOverride   func(context.Context, []string) ([]resolvedDevice, error)
	// Test-only hooks; production never sets these. When set, processCommand
	// uses them instead of the real DB batch insert / status-update goroutine.
	saveCommandBatchLogOverride      func(ctx context.Context, userID, organizationID int64, command *Command, payloadBytes []byte, devicesCount int) (string, error)
	startStatusUpdateRoutineOverride func(batchUUID string, finalizer onFinishedCallbackFunc)
	// Test hook: runs after a controller records read's unlocked target
	// lookup, before the locked re-read.
	controllerRecordsTargetLookedUp func()

	// filters run in registration order. Registered at startup only;
	// the slice is not mutex-protected.
	filters []CommandFilter
}

type resolvedDevice struct {
	id         int64
	identifier string
}

// curtailmentConfigQueuePayload deliberately has no plaintext representation.
// Direct configs are encrypted at rest with the service master key; FleetNode
// configs remain encrypted for their destination node and device.
type curtailmentConfigQueuePayload struct {
	LocalConfigCiphertext    string                    `json:"local_config_ciphertext,omitempty"`
	FleetNodeEncryptedConfig *dto.NodeEncryptedPayload `json:"fleet_node_encrypted_config,omitempty"`
}

// SetPluginCapabilitiesProvider — nil disables the SV2 gate (test default).
func (s *Service) SetPluginCapabilitiesProvider(p PluginCapabilitiesProvider) {
	s.pluginCaps = p
}

// SetCommandProtocolChecker supplies the active Fleet Node protocol versions
// used to check command availability before admission.
func (s *Service) SetCommandProtocolChecker(checker CommandProtocolChecker) {
	s.protocolChecker = checker
}

func (s *Service) protocolUpgradeCheck(forDispatch bool) func(int64, gatewaypb.CommandProtocolVersion) bool {
	if s.protocolChecker == nil {
		return nil
	}
	if forDispatch {
		return s.protocolChecker.CommandProtocolUpgradeRequiredForDispatch
	}
	return s.protocolChecker.CommandProtocolUpgradeRequiredForVersion
}

// SetDeviceIdentifierResolver injects the rich-filter resolver used by the
// all_matching_filter selector case. Wired post-construction because the
// fleetmanagement service that implements it depends on this service. The same
// resolver is shared with the capability checker so filtered "select all"
// capability checks target the filtered set rather than the whole fleet.
func (s *Service) SetDeviceIdentifierResolver(r DeviceIdentifierResolver) {
	s.deviceResolver = r
	s.capabilityChecker.SetDeviceIdentifierResolver(r)
}

// maxCallbackRetries bounds callback attempts before marking FINISHED.
// The callback gets up to maxCallbackRetries more post-finish attempts
// to prevent permanent audit gaps from transient DB failures.
const maxCallbackRetries = 3

type Command struct {
	commandType    commandtype.Type
	deviceSelector *pb.DeviceSelector
	payload        interface{}
	// Only FirmwareUpdateArtifact sets this from a persisted assignment while
	// holding the payload lease; manual commands use the file's current sidecar.
	firmwareMetadata *files.FirmwareMetadata
}

// NewService creates a new command service instance
func NewService(config *Config, conn *sql.DB, executionService *ExecutionService, messageQueue queue.MessageQueue, statusService *StatusService, encryptService *encrypt.Service, filesService *files.Service, deviceStore stores.DeviceStore, userStore stores.UserStore, credentialsVerifier UserCredentialsVerifier, telemetryListener TelemetryListener, capabilitiesProvider CapabilitiesProvider, activitySvc *activity.Service) *Service {
	return &Service{
		config:              config,
		conn:                conn,
		executionService:    executionService,
		messageQueue:        messageQueue,
		statusService:       statusService,
		encryptService:      encryptService,
		filesService:        filesService,
		deviceStore:         deviceStore,
		userStore:           userStore,
		credentialsVerifier: credentialsVerifier,
		telemetryListener:   telemetryListener,
		capabilityChecker:   NewCapabilityChecker(conn, capabilitiesProvider),
		activitySvc:         activitySvc,
	}
}

func (s *Service) logCommandActivity(ctx context.Context, eventType, description string, deviceCount int, batchID string) {
	if s.activitySvc == nil {
		return
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		slog.Warn("failed to log command activity: session info unavailable", "error", err)
		return
	}
	batchIDCopy := batchID
	userID, username := activityUserFromSession(info)
	s.activitySvc.Log(ctx, activitymodels.Event{
		Category:       activitymodels.CategoryDeviceCommand,
		Type:           eventType,
		Description:    description,
		ScopeCount:     &deviceCount,
		ActorType:      actorTypeFromSession(info),
		UserID:         userID,
		Username:       username,
		OrganizationID: &info.OrganizationID,
		BatchID:        &batchIDCopy,
		Metadata:       map[string]any{"batch_id": batchID},
	})
}

// actorTypeFromSession maps session.Info.Actor into the activity ActorType.
// Empty return falls back to the activity service's default (ActorUser).
func actorTypeFromSession(info *session.Info) activitymodels.ActorType {
	if info == nil {
		return ""
	}
	switch info.Actor {
	case session.ActorScheduler:
		return activitymodels.ActorScheduler
	case session.ActorCurtailment:
		return activitymodels.ActorCurtailment
	case session.ActorRolloutEnforcement:
		return activitymodels.ActorSystem
	}
	return ""
}

// activityUserFromSession snapshots the activity identity independently of the
// numeric user that owns command batches. Background firmware enforcement is a
// system action, not an action by the assignment owner or a synthetic user.
func activityUserFromSession(info *session.Info) (*string, *string) {
	if info == nil || info.Actor == session.ActorRolloutEnforcement {
		return nil, nil
	}
	userID, username := info.ExternalUserID, info.Username
	return &userID, &username
}

// isExternalCommand is true for user/API-key traffic. Internal orchestrators
// must set Actor or Source so preflight skips can use their domain semantics.
func isExternalCommand(info *session.Info) bool {
	return info.Actor == "" && info.Source.ScheduleID == 0
}

// activityEventType mirrors successful command activity event names.
func activityEventType(t commandtype.Type) string {
	switch t {
	case commandtype.StartMining:
		return "start_mining"
	case commandtype.StopMining:
		return "stop_mining"
	case commandtype.SetCoolingMode:
		return "set_cooling_mode"
	case commandtype.SetPowerTarget:
		return "set_power_target"
	case commandtype.UpdateMiningPools:
		return "update_mining_pools"
	case commandtype.DownloadLogs:
		return "download_logs"
	case commandtype.Reboot:
		return "reboot"
	case commandtype.BlinkLED:
		return "blink_led"
	case commandtype.FirmwareUpdate:
		return "firmware_update"
	case commandtype.Unpair:
		return "unpair"
	case commandtype.UpdateMinerPassword:
		return "update_miner_password"
	case commandtype.Curtail:
		return "curtail"
	case commandtype.Uncurtail:
		return "uncurtail"
	case commandtype.SetModuleMining:
		return "set_module_mining"
	case commandtype.SetBoardIdentify:
		return "set_board_identify"
	case commandtype.SetTankMining:
		return "set_tank_mining"
	case commandtype.ContainerMining:
		return "container_mining"
	case commandtype.SetContainerControl:
		return "set_container_control"
	case commandtype.ContainerAlarmAction:
		return "container_alarm_action"
	case commandtype.ApplyCurtailmentConfig:
		return "apply_curtailment_config"
	case commandtype.FrigateServerUpdate:
		return "frigate_server_update"
	case commandtype.ControlPowerFeed:
		return "control_power_feed"
	case commandtype.RunDryCoolerFanReversal:
		return "run_dry_cooler_fan_reversal"
	default:
		return t.String()
	}
}

// logPreflightBlockedStrict records an external preflight rejection. Audit
// failures are fatal so blocked commands always leave a durable trace. The
// store write uses a bounded background ctx so a client disconnect at the
// deny-point cannot suppress the row or degrade FailedPrecondition into
// Internal.
func (s *Service) logPreflightBlockedStrict(
	ctx context.Context,
	commandType commandtype.Type,
	requestedIdentifiers []string,
	skipped []SkippedDevice,
) error {
	if s.activitySvc == nil {
		return nil
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		return fleeterror.NewInternalErrorf("error getting session info from ctx: %v", err)
	}
	eventType := activityEventType(commandType)
	auditCtx, cancel := context.WithTimeout(context.Background(), finalizerDBTimeout)
	defer cancel()
	userID, username := activityUserFromSession(info)
	return s.activitySvc.LogStrict(auditCtx, activitymodels.Event{
		Category:       activitymodels.CategoryDeviceCommand,
		Type:           "command_preflight_blocked",
		Description:    fmt.Sprintf("Command %q blocked: %d of %d device(s) excluded by preflight filters", eventType, len(skipped), len(requestedIdentifiers)),
		Result:         activitymodels.ResultFailure,
		ActorType:      actorTypeFromSession(info),
		UserID:         userID,
		Username:       username,
		OrganizationID: &info.OrganizationID,
		Metadata:       skipMetadata(eventType, len(requestedIdentifiers), skipped),
	})
}

// logFilterSkips best-effort records a dispatched command whose preflight
// filters excluded some devices. eventType is the snake_case activity name.
func (s *Service) logFilterSkips(
	ctx context.Context,
	eventType string,
	dispatchedCount int,
	skipped []SkippedDevice,
) {
	if s.activitySvc == nil {
		return
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		slog.Warn("failed to log filter skips: session info unavailable", "error", err)
		return
	}
	requestedCount := dispatchedCount + len(skipped)
	userID, username := activityUserFromSession(info)
	s.activitySvc.Log(ctx, activitymodels.Event{
		Category:       activitymodels.CategoryDeviceCommand,
		Type:           "command_filter_skip",
		Description:    fmt.Sprintf("Command %q dispatched with %d device(s) excluded by preflight filters", eventType, len(skipped)),
		Result:         activitymodels.ResultSuccess,
		ActorType:      actorTypeFromSession(info),
		UserID:         userID,
		Username:       username,
		OrganizationID: &info.OrganizationID,
		Metadata:       skipMetadata(eventType, requestedCount, skipped),
	})
}

// skipMetadata is shared by command_preflight_blocked and command_filter_skip.
func skipMetadata(eventType string, requestedCount int, skipped []SkippedDevice) map[string]any {
	skippedIDs := make([]string, 0, len(skipped))
	filterSet := make(map[string]struct{}, len(skipped))
	for _, sk := range skipped {
		skippedIDs = append(skippedIDs, sk.DeviceIdentifier)
		if sk.FilterName != "" {
			filterSet[sk.FilterName] = struct{}{}
		}
	}
	filters := make([]string, 0, len(filterSet))
	for name := range filterSet {
		filters = append(filters, name)
	}
	sort.Strings(filters)
	return map[string]any{
		"command_type":        eventType,
		"requested_count":     requestedCount,
		"skipped_count":       len(skipped),
		"skipped_identifiers": skippedIDs,
		"filters":             filters,
	}
}

func preflightBlockedMessage(requestedCount int, skipped []SkippedDevice) string {
	for _, device := range skipped {
		if device.FilterName == releaseChannelFirmwareFilterName {
			return fmt.Sprintf("command blocked: %s", device.Reason)
		}
	}
	if skipsOnlyFromFilter(skipped, CurtailmentActiveFilterName) {
		deviceNoun := "devices"
		if requestedCount == 1 {
			deviceNoun = "device"
		}
		verb := "are"
		if len(skipped) == 1 {
			verb = "is"
		}
		return fmt.Sprintf(
			"command blocked: %d of %d %s %s part of an active curtailment event",
			len(skipped), requestedCount, deviceNoun, verb)
	}
	return fmt.Sprintf(
		"command blocked: %d of %d device(s) excluded by preflight filters",
		len(skipped), requestedCount)
}

func skipsOnlyFromFilter(skipped []SkippedDevice, filterName string) bool {
	if len(skipped) == 0 {
		return false
	}
	for _, sk := range skipped {
		if sk.FilterName != filterName {
			return false
		}
	}
	return true
}

// composeFinalizers chains onFinished callbacks so commands like DownloadLogs
// can layer a bundle builder alongside the activity finalizer. Nil callbacks
// are skipped; empty input returns nil. Best-effort: every callback runs even
// if earlier ones fail, so a bundle-builder failure cannot block the activity
// finalizer. The first error is returned so the retry loop in
// initializeStatusUpdateRoutine still knows to retry on the next tick.
// Already-succeeded callbacks are skipped on retry.
//
// NOT SAFE FOR CONCURRENT USE: initializeStatusUpdateRoutine is the only
// call site today and invokes the closure serially.
func composeFinalizers(callbacks ...onFinishedCallbackFunc) onFinishedCallbackFunc {
	type trackedCallback struct {
		fn   onFinishedCallbackFunc
		done bool
	}
	tracked := make([]*trackedCallback, 0, len(callbacks))
	for _, cb := range callbacks {
		if cb != nil {
			tracked = append(tracked, &trackedCallback{fn: cb})
		}
	}
	switch len(tracked) {
	case 0:
		return nil
	case 1:
		// Single callback: initializeStatusUpdateRoutine already guards it
		// with its own callbackDone flag so per-callback tracking is moot.
		return tracked[0].fn
	default:
		return func() error {
			var firstErr error
			for _, tc := range tracked {
				if tc.done {
					continue
				}
				if err := tc.fn(); err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				tc.done = true
			}
			return firstErr
		}
	}
}

// finalizerDBTimeout bounds the background transaction used by the activity
// finalizer. Independent of request ctx since the finalizer runs long after
// the originating RPC has returned.
const finalizerDBTimeout = 15 * time.Second

// buildActivityCompletedCallback returns a finalizer that writes the
// '<event_type>.completed' activity row when the batch reaches FINISHED.
// The partial unique index on (batch_id, event_type) plus SQLActivityStore's
// duplicate swallow keep the finalizer's retry loop idempotent.
//
// Session info is captured at call time because the finalizer runs against a
// background context (the originating request ctx is long gone).
//
// Ordering: attempted BEFORE MarkCommandBatchFinished* (up to
// maxCallbackRetries). If pre-mark attempts exhaust, the batch is marked
// FINISHED anyway and the callback gets maxCallbackRetries more post-mark
// attempts before giving up.
func (s *Service) buildActivityCompletedCallback(ctx context.Context, batchID, eventType, description string) onFinishedCallbackFunc {
	if s.activitySvc == nil {
		return nil
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		slog.Warn("command activity finalizer: session info unavailable at command start",
			"error", err, "batch_id", batchID)
		return nil
	}
	userID, username := activityUserFromSession(info)
	organizationID := info.OrganizationID
	actorType := actorTypeFromSession(info)
	return func() error {
		finCtx, cancel := context.WithTimeout(context.Background(), finalizerDBTimeout)
		defer cancel()
		counts, err := db.WithTransaction(finCtx, s.conn, func(q sqlc.Querier) (sqlc.GetBatchStatusAndDeviceCountsRow, error) {
			return q.GetBatchStatusAndDeviceCounts(finCtx, sqlc.GetBatchStatusAndDeviceCountsParams{
				Uuid:           batchID,
				OrganizationID: organizationID,
			})
		})
		if err != nil {
			return fleeterror.NewInternalErrorf("finalizer reading counts for %s: %v", batchID, err)
		}

		result := activitymodels.ResultSuccess
		if counts.FailedDevices > 0 {
			result = activitymodels.ResultFailure
		}

		// #nosec G115 -- devices_count is bounded by the batch size we create.
		scopeCount := int(counts.DevicesCount)
		batchIDCopy := batchID
		completionDesc := fmt.Sprintf("%s completed: %d succeeded, %d failed",
			description, counts.SuccessfulDevices, counts.FailedDevices)
		// LogStrict surfaces transient DB errors back to the status routine's
		// retry loop; the partial unique index keeps retries idempotent.
		if err := s.activitySvc.LogStrict(finCtx, activitymodels.Event{
			Category:       activitymodels.CategoryDeviceCommand,
			Type:           eventType + activitymodels.CompletedEventSuffix,
			Description:    completionDesc,
			Result:         result,
			ScopeCount:     &scopeCount,
			ActorType:      actorType,
			UserID:         userID,
			Username:       username,
			OrganizationID: &organizationID,
			BatchID:        &batchIDCopy,
			Metadata: map[string]any{
				"total_count":   counts.DevicesCount,
				"success_count": counts.SuccessfulDevices,
				"failure_count": counts.FailedDevices,
			},
		}); err != nil {
			return fleeterror.NewInternalErrorf("finalizer writing completion for %s: %v", batchID, err)
		}
		return nil
	}
}

// batchOrigin uses public identifiers only. SessionID holds the session
// cookie token and must never enter the batch log.
func batchOrigin(info *session.Info) (kind, identifier string) {
	if info.Actor != "" {
		identifier = string(info.Actor)
		if info.Actor == session.ActorScheduler && info.Source.ScheduleID > 0 {
			identifier = fmt.Sprintf("%s:%d", info.Actor, info.Source.ScheduleID)
		}
		return "internal", identifier
	}
	switch info.AuthMethod {
	case session.AuthMethodSession:
		if info.SessionDatabaseID > 0 {
			return string(info.AuthMethod), strconv.FormatInt(info.SessionDatabaseID, 10)
		}
		return string(info.AuthMethod), ""
	case session.AuthMethodAPIKey:
		return string(info.AuthMethod), info.APIKeyID
	default:
		return "", ""
	}
}

func (s *Service) saveCommandBatchLogToDB(ctx context.Context, info *session.Info, command *Command, payloadBytes []byte, devicesCount int) (string, error) {
	if db.GetTxQueries(ctx) != nil && !db.HasCommitHooks(ctx) {
		return "", fleeterror.NewInternalError("transactional command dispatch requires post-commit callbacks")
	}
	if s.saveCommandBatchLogOverride != nil {
		return s.saveCommandBatchLogOverride(ctx, info.UserID, info.OrganizationID, command, payloadBytes, devicesCount)
	}
	if info.OrganizationID <= 0 {
		return "", fleeterror.NewInternalErrorf("cannot create command batch: session missing organization_id")
	}

	create := func(q sqlc.Querier) (string, error) {
		timeNow := time.Now()
		newUUID := id.GenerateID()
		kind, identifier := batchOrigin(info)

		_, err := q.CreateCommandBatchLog(ctx, sqlc.CreateCommandBatchLogParams{
			Uuid:             newUUID,
			Type:             command.commandType.String(),
			CreatedBy:        info.UserID,
			CreatedAt:        timeNow,
			Status:           sqlc.BatchStatusEnumPENDING,
			DevicesCount:     int32(devicesCount), //nolint:gosec // bounded by fleet size
			Payload:          pqtype.NullRawMessage{RawMessage: payloadBytes, Valid: len(payloadBytes) > 0},
			OrganizationID:   sql.NullInt64{Int64: info.OrganizationID, Valid: true},
			OriginKind:       sql.NullString{String: kind, Valid: kind != ""},
			OriginIdentifier: sql.NullString{String: identifier, Valid: identifier != ""},
		})
		if err != nil {
			return "", fleeterror.NewInternalErrorf("error creating command batch log: %v", err)
		}

		return newUUID, nil
	}
	if q := db.GetTxQueries(ctx); q != nil {
		return create(q)
	}
	return db.WithTransactionTimeout(ctx, s.conn, runtimepolicy.CommandTransactionBound, create)
}

func (s *Service) statusUpdateIsProcessingBranch(ctx context.Context, commandBatchLogUUID string) (bool, error) {
	updated, err := db.WithTransactionTimeout(ctx, s.conn, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) (bool, error) {
		rowsAffected, updateErr := q.MarkCommandBatchProcessing(ctx, commandBatchLogUUID)
		return rowsAffected > 0, updateErr
	})
	if err != nil {
		return false, fleeterror.NewInternalErrorf("error marking batch: %v", err)
	}
	return updated, nil
}

func (s *Service) getMarkFinishedBatchFunction(processingMarkedInDB bool) func(ctx context.Context, commandBatchLogUUID string) error {
	return func(ctx context.Context, commandBatchLogUUID string) error {
		updated, err := db.WithTransactionTimeout(ctx, s.conn, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) (bool, error) {
			var rowsAffected int64
			var updateErr error
			if processingMarkedInDB {
				rowsAffected, updateErr = q.MarkCommandBatchFinished(ctx, commandBatchLogUUID)
			} else {
				rowsAffected, updateErr = q.MarkCommandBatchFinishedWithStartedAt(ctx, commandBatchLogUUID)
			}
			return rowsAffected > 0, updateErr
		})
		if err != nil {
			return err
		}
		if !updated {
			slog.Debug("command batch already left expected state", "batch_uuid", commandBatchLogUUID)
		}
		return nil
	}
}

func (s *Service) reconcileFailedEnqueue(ctx context.Context, commandBatchLogUUID string, expectedMessages int, enqueueErr error) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dbWriteTimeout)
	defer cancel()

	enqueueCommitted, err := db.WithTransactionTimeout(cleanupCtx, s.conn, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) (bool, error) {
		status, err := q.LockCommandBatch(cleanupCtx, commandBatchLogUUID)
		if err != nil {
			return false, err
		}
		messageCount, err := q.CountQueueMessagesByBatch(cleanupCtx, commandBatchLogUUID)
		if err != nil {
			return false, err
		}
		if messageCount == int64(expectedMessages) {
			return true, nil // the enqueue committed before returning an ambiguous error
		}
		if messageCount != 0 {
			return false, fmt.Errorf("enqueue created %d of %d expected queue messages", messageCount, expectedMessages)
		}

		if status != sqlc.BatchStatusEnumPENDING {
			return false, nil
		}
		_, err = q.MarkCommandBatchFinishedWithStartedAt(cleanupCtx, commandBatchLogUUID)
		return false, err
	})
	if err != nil {
		return fleeterror.NewInternalErrorf(
			"command enqueue failed and reconciliation also failed: %w",
			errors.Join(enqueueErr, err),
		)
	}
	if enqueueCommitted {
		return nil
	}
	return enqueueErr
}

func (s *Service) statusUpdateIsFinishedBranch(ctx context.Context, commandBatchLogUUID string) (bool, error) {
	isFinished, err := s.messageQueue.IsBatchFinished(ctx, commandBatchLogUUID)
	if err != nil {
		return false, fleeterror.NewInternalErrorf("error asking is finished: %v", err)
	}
	return isFinished, nil
}

type onFinishedCallbackFunc func() error

func (s *Service) initializeStatusUpdateRoutine(commandBatchLogUUID string, onFinishedCallback onFinishedCallbackFunc) {
	if s.startStatusUpdateRoutineOverride != nil {
		s.startStatusUpdateRoutineOverride(commandBatchLogUUID, onFinishedCallback)
		return
	}
	go func() {
		// TODO maybe integrate this with the execution service master thread ctx in the future
		ctx := context.Background()
		ticker := time.NewTicker(s.config.BatchStatusUpdatePollingInterval)
		defer ticker.Stop()

		processingMarkedInDB := false
		callbackRetryCount := 0
		callbackDone := false
		batchMarkedFinished := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !batchMarkedFinished && !processingMarkedInDB {
					isProcessing, err := s.statusUpdateIsProcessingBranch(ctx, commandBatchLogUUID)
					if err != nil {
						slog.Error("error in isProcessing branch", "error", err)
						return
					}
					processingMarkedInDB = isProcessing
				}
				if !batchMarkedFinished {
					isFinished, err := s.statusUpdateIsFinishedBranch(ctx, commandBatchLogUUID)
					if err != nil {
						slog.Error("error in isFinished branch", "error", err)
						return
					}
					if !isFinished {
						continue
					}
				}

				if onFinishedCallback != nil && !callbackDone {
					if callbackErr := onFinishedCallback(); callbackErr != nil {
						callbackRetryCount++
						if !batchMarkedFinished && callbackRetryCount < maxCallbackRetries {
							slog.Error("onFinished callback failed, will retry before marking batch finished",
								"error", callbackErr, "retry", callbackRetryCount)
							continue
						}
						if callbackRetryCount >= maxCallbackRetries*2 {
							slog.Error("onFinished callback permanently failed",
								"error", callbackErr, "retries", callbackRetryCount)
							callbackDone = true
						} else {
							slog.Error("onFinished callback failed, will retry",
								"error", callbackErr, "retry", callbackRetryCount)
						}
					} else {
						callbackDone = true
					}
				}

				if !batchMarkedFinished {
					if markErr := s.getMarkFinishedBatchFunction(processingMarkedInDB)(ctx, commandBatchLogUUID); markErr != nil {
						slog.Error("error marking batch finished, will retry", "error", markErr)
						continue
					}
					batchMarkedFinished = true
				}

				if callbackDone || onFinishedCallback == nil {
					return
				}
			}
		}
	}()
}

// RegisterFilter appends to the startup-only preflight chain.
func (s *Service) RegisterFilter(f CommandFilter) {
	s.filters = append(s.filters, f)
}

// resolveSelectorIdentifiers expands selectors to device_identifier strings for
// preflight filtering.
func (s *Service) resolveSelectorIdentifiers(ctx context.Context, selector *pb.DeviceSelector, commandType commandtype.Type) ([]string, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error getting session info from context: %v", err)
	}

	switch x := selector.SelectionType.(type) {
	case *pb.DeviceSelector_AllDevices:
		filter := x.AllDevices
		if filter == nil {
			filter = &pb.DeviceFilter{}
		}

		resolve := func(q sqlc.Querier) ([]string, error) {
			var deviceStatus sql.NullString
			var modelFilter sql.NullString
			var manufacturerFilter sql.NullString

			if len(filter.DeviceStatus) > 0 {
				deviceStatus = sql.NullString{
					String: string(sqlstores.ProtoDeviceStatusToSQL(filter.DeviceStatus[0])),
					Valid:  true,
				}
			}

			if len(filter.Models) > 0 {
				modelFilter = sql.NullString{
					String: strings.Join(filter.Models, ","),
					Valid:  true,
				}
			}

			if len(filter.Manufacturers) > 0 {
				manufacturerFilter = sql.NullString{
					String: strings.Join(filter.Manufacturers, ","),
					Valid:  true,
				}
			}

			return q.GetFilteredDeviceIdentifiers(ctx, sqlc.GetFilteredDeviceIdentifiersParams{
				OrgID:               info.OrganizationID,
				PairingStatusValues: pairingStatusValuesForSelector(filter),
				DeviceStatus:        deviceStatus,
				ModelFilter:         modelFilter,
				ManufacturerFilter:  manufacturerFilter,
			})
		}
		if q := db.GetTxQueries(ctx); q != nil {
			return resolve(q)
		}
		return db.WithTransaction(ctx, s.conn, resolve)
	case *pb.DeviceSelector_IncludeDevices:
		if x.IncludeDevices == nil {
			return []string{}, nil
		}
		// Isolate caller-owned proto slices from filter implementations.
		out := make([]string, len(x.IncludeDevices.DeviceIdentifiers))
		copy(out, x.IncludeDevices.DeviceIdentifiers)
		return out, nil
	case *pb.DeviceSelector_AllMatchingFilter:
		// Filtered "select all": resolve the rich MinerListFilter through the
		// shared fleetmanagement resolver so the command targets exactly the
		// filtered set across all pages (the thin DeviceFilter cannot express
		// racks/groups/sites/telemetry/subnet dimensions).
		if s.deviceResolver == nil {
			return nil, fleeterror.NewInternalError("device identifier resolver not configured for all_matching_filter selector")
		}
		return s.deviceResolver.ResolveDeviceIdentifiers(ctx, fleetSelectorForMatchingFilter(x.AllMatchingFilter), info.OrganizationID)
	default:
		return nil, fleeterror.NewInternalErrorf("resolveSelectorIdentifiers called with unknown selector type: %v", x)
	}
}

func pairingStatusValuesForSelector(filter *pb.DeviceFilter) []string {
	if filter != nil && len(filter.PairingStatus) > 0 {
		values := make([]string, 0, len(filter.PairingStatus))
		seen := make(map[string]struct{}, len(filter.PairingStatus))
		for _, status := range filter.PairingStatus {
			value := string(sqlstores.ProtoPairingStatusToSQL(status))
			if _, ok := seen[value]; ok {
				continue
			}
			seen[value] = struct{}{}
			values = append(values, value)
		}
		return values
	}

	return []string{
		string(sqlc.PairingStatusEnumPAIRED),
		string(sqlc.PairingStatusEnumDEFAULTPASSWORD),
	}
}

// resolveIdentifiersToDeviceIDs converts post-filter identifiers for the queue.
func (s *Service) resolveIdentifiersToDeviceIDs(ctx context.Context, orgID int64, identifiers []string) ([]int64, error) {
	if len(identifiers) == 0 {
		return []int64{}, nil
	}
	if s.resolveDeviceIDsOverride != nil {
		return s.resolveDeviceIDsOverride(ctx, identifiers)
	}
	resolve := func(q sqlc.Querier) ([]int64, error) {
		rows, err := q.GetOrgDeviceIDsWithIdentifiers(ctx, sqlc.GetOrgDeviceIDsWithIdentifiersParams{
			DeviceIdentifiers: identifiers,
			OrgID:             orgID,
		})
		if err != nil {
			return nil, err
		}
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		return ids, nil
	}
	if q := db.GetTxQueries(ctx); q != nil {
		return resolve(q)
	}
	return db.WithTransaction(ctx, s.conn, resolve)
}

// resolveIdentifiersToDevices resolves selector identifiers within orgID only.
// Selectors carry caller-supplied identifiers, so another organization's
// devices must resolve exactly like unknown identifiers.
func (s *Service) resolveIdentifiersToDevices(ctx context.Context, orgID int64, identifiers []string) ([]resolvedDevice, error) {
	if len(identifiers) == 0 {
		return []resolvedDevice{}, nil
	}
	if s.resolveDevicesOverride != nil {
		return s.resolveDevicesOverride(ctx, identifiers)
	}
	if s.resolveDeviceIDsOverride != nil {
		ids, err := s.resolveDeviceIDsOverride(ctx, identifiers)
		if err != nil {
			return nil, err
		}
		devices := make([]resolvedDevice, 0, len(ids))
		for i, id := range ids {
			if i >= len(identifiers) {
				break
			}
			devices = append(devices, resolvedDevice{id: id, identifier: identifiers[i]})
		}
		return devices, nil
	}
	resolve := func(q sqlc.Querier) ([]resolvedDevice, error) {
		rows, err := q.GetOrgDeviceIDsWithIdentifiers(ctx, sqlc.GetOrgDeviceIDsWithIdentifiersParams{
			DeviceIdentifiers: identifiers,
			OrgID:             orgID,
		})
		if err != nil {
			return nil, err
		}
		idByIdentifier := make(map[string]int64, len(rows))
		for _, row := range rows {
			idByIdentifier[row.DeviceIdentifier] = row.ID
		}
		devices := make([]resolvedDevice, 0, len(rows))
		seen := make(map[string]struct{}, len(rows))
		for _, identifier := range identifiers {
			if _, ok := seen[identifier]; ok {
				continue
			}
			id, ok := idByIdentifier[identifier]
			if !ok {
				continue
			}
			seen[identifier] = struct{}{}
			devices = append(devices, resolvedDevice{id: id, identifier: identifier})
		}
		return devices, nil
	}
	if q := db.GetTxQueries(ctx); q != nil {
		return resolve(q)
	}
	return db.WithTransaction(ctx, s.conn, resolve)
}

func (s *Service) prepareUpdateMinerPasswordDispatch(ctx context.Context, orgID int64, devices []resolvedDevice, payload dto.UpdateMinerPasswordPayload) (interface{}, []queue.EnqueueMessage, error) {
	if len(devices) == 0 {
		return commandPayloadRedacted("update_miner_password"), nil, nil
	}
	routes, err := s.resolveDeviceCommandRoutes(ctx, orgID, devices)
	if err != nil {
		return nil, nil, err
	}
	dispatches := make([]queue.EnqueueMessage, 0, len(devices))
	for i, device := range devices {
		route := routes[i]
		if route.FleetNodeID.Valid {
			encrypted, err := passwordupdate.Encrypt(route.EncryptionPubkey, passwordupdate.Secret{
				DeviceIdentifier: device.identifier,
				CurrentPassword:  payload.CurrentPassword,
				NewPassword:      payload.NewPassword,
			})
			if err != nil {
				if errors.Is(err, passwordupdate.ErrInvalidRecipientPublicKey) {
					return nil, nil, fleeterror.NewFailedPreconditionErrorf("fleet node %d does not have an encryption key; re-enroll the fleet node before updating miner passwords", route.FleetNodeID.Int64)
				}
				return nil, nil, fleeterror.NewInternalErrorf("encrypt password update for device %s: %v", device.identifier, err)
			}
			dispatches = append(dispatches, queue.EnqueueMessage{
				DeviceID: device.id,
				Payload:  passwordQueuePayload{EncryptedPasswordUpdate: protoNodeEncryptedPayloadToDTO(encrypted)},
			})
			continue
		}
		encrypted, err := encryptLocalPasswordUpdate(s.encryptService, device.id, payload)
		if err != nil {
			return nil, nil, err
		}
		dispatches = append(dispatches, queue.EnqueueMessage{DeviceID: device.id, Payload: encrypted})
	}
	return commandPayloadRedacted("update_miner_password"), dispatches, nil
}

func (s *Service) prepareCurtailmentConfigDispatch(ctx context.Context, orgID int64, devices []resolvedDevice, payload dto.ApplyCurtailmentConfigPayload) (interface{}, []queue.EnqueueMessage, error) {
	if payload.Config == nil {
		return nil, nil, fleeterror.NewInternalError("plaintext curtailment config is required before route encryption")
	}
	if len(devices) == 0 {
		return commandPayloadRedacted("apply_curtailment_config"), nil, nil
	}
	routes, err := s.resolveDeviceCommandRoutes(ctx, orgID, devices)
	if err != nil {
		return nil, nil, err
	}
	dispatches := make([]queue.EnqueueMessage, 0, len(devices))
	for i, device := range devices {
		route := routes[i]
		if route.FleetNodeID.Valid {
			encrypted, err := curtailmentconfig.Encrypt(route.EncryptionPubkey, device.identifier, *payload.Config)
			if err != nil {
				if errors.Is(err, curtailmentconfig.ErrInvalidRecipientPublicKey) {
					return nil, nil, fleeterror.NewFailedPreconditionErrorf("fleet node %d does not have an encryption key; re-enroll the fleet node before applying curtailment config", route.FleetNodeID.Int64)
				}
				return nil, nil, fleeterror.NewInternalErrorf("encrypt curtailment config for device %s: %v", device.identifier, err)
			}
			dispatches = append(dispatches, queue.EnqueueMessage{
				DeviceID: device.id,
				Payload: curtailmentConfigQueuePayload{
					FleetNodeEncryptedConfig: protoNodeEncryptedPayloadToDTO(encrypted),
				},
			})
			continue
		}
		localPayload, err := s.encryptLocalCurtailmentConfig(*payload.Config)
		if err != nil {
			return nil, nil, err
		}
		dispatches = append(dispatches, queue.EnqueueMessage{DeviceID: device.id, Payload: localPayload})
	}
	return commandPayloadRedacted("apply_curtailment_config"), dispatches, nil
}

func (s *Service) encryptLocalCurtailmentConfig(config sdk.CurtailmentConfig) (curtailmentConfigQueuePayload, error) {
	if s.encryptService == nil {
		return curtailmentConfigQueuePayload{}, fleeterror.NewInternalError("curtailment config encryption is not configured")
	}
	plaintext, err := json.Marshal(config)
	if err != nil {
		return curtailmentConfigQueuePayload{}, fleeterror.NewInternalErrorf("marshal local curtailment config: %v", err)
	}
	defer clear(plaintext)
	encrypted, err := s.encryptService.Encrypt(plaintext)
	if err != nil {
		return curtailmentConfigQueuePayload{}, fleeterror.NewInternalErrorf("encrypt local curtailment config: %v", err)
	}
	return curtailmentConfigQueuePayload{LocalConfigCiphertext: encrypted}, nil
}

func (s *Service) resolveDeviceCommandRoutes(ctx context.Context, orgID int64, devices []resolvedDevice) ([]sqlc.GetDeviceCommandRoutesRow, error) {
	identifiers := make([]string, 0, len(devices))
	for _, device := range devices {
		identifiers = append(identifiers, device.identifier)
	}
	resolve := func(q sqlc.Querier) ([]sqlc.GetDeviceCommandRoutesRow, error) {
		return q.GetDeviceCommandRoutes(ctx, sqlc.GetDeviceCommandRoutesParams{
			OrgID:             orgID,
			DeviceIdentifiers: identifiers,
		})
	}
	var rows []sqlc.GetDeviceCommandRoutesRow
	var err error
	if q := db.GetTxQueries(ctx); q != nil {
		rows, err = resolve(q)
	} else {
		rows, err = db.WithTransaction(ctx, s.conn, resolve)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, fleeterror.NewInternalErrorf("resolve device command routes: %v", err)
	}
	routeByID := make(map[int64]sqlc.GetDeviceCommandRoutesRow, len(rows))
	for _, row := range rows {
		routeByID[row.ID] = row
	}
	routes := make([]sqlc.GetDeviceCommandRoutesRow, 0, len(devices))
	for _, device := range devices {
		route, ok := routeByID[device.id]
		if !ok {
			return nil, fleeterror.NewInternalErrorf("missing command route for device %d", device.id)
		}
		routes = append(routes, route)
	}
	return routes, nil
}

func protoNodeEncryptedPayloadToDTO(payload *gatewaypb.NodeEncryptedPayload) *dto.NodeEncryptedPayload {
	if payload == nil {
		return nil
	}
	return &dto.NodeEncryptedPayload{
		Algorithm:       payload.GetAlgorithm(),
		EphemeralPubkey: append([]byte(nil), payload.GetEphemeralPubkey()...),
		Nonce:           append([]byte(nil), payload.GetNonce()...),
		Ciphertext:      append([]byte(nil), payload.GetCiphertext()...),
	}
}

func commandPayloadRedacted(kind string) map[string]any {
	return map[string]any{
		"kind":     kind,
		"redacted": true,
	}
}

// processCommand admits a command and durably audits external rejections.
func (s *Service) processCommand(ctx context.Context, command *Command) (*CommandResult, error) {
	result, err := s.admitCommand(ctx, command)
	return result, s.auditPreflightRejection(ctx, err)
}

type preflightRejection struct {
	commandType commandtype.Type
	requested   []string
	skipped     []SkippedDevice
}

func (e *preflightRejection) Error() string {
	return preflightBlockedMessage(len(e.requested), e.skipped)
}

func (s *Service) auditPreflightRejection(ctx context.Context, err error) error {
	var rejected *preflightRejection
	if !errors.As(err, &rejected) {
		return err
	}
	if err := s.logPreflightBlockedStrict(ctx, rejected.commandType, rejected.requested, rejected.skipped); err != nil {
		return fleeterror.NewInternalErrorf("logging preflight block: %v", err)
	}
	return fleeterror.NewFailedPreconditionError(rejected.Error())
}

// admitCommand resolves selectors, filters, writes the batch row, and enqueues
// work. External callers fail on skips; internal callers may inspect Skipped.
// Its caller audits rejections after releasing any admission transaction so
// the independent audit write never needs a second connection while holding it.
func (s *Service) admitCommand(ctx context.Context, command *Command) (*CommandResult, error) {
	if db.GetTxQueries(ctx) != nil && !db.HasCommitHooks(ctx) {
		return nil, fleeterror.NewInternalError("transactional command dispatch requires post-commit callbacks")
	}
	if !s.executionService.IsRunning() {
		return nil, fleeterror.NewNotActiveError()
	}

	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error getting session info from ctx: %v", err)
	}

	// Selector resolution now runs before batch creation, so validate org first.
	if info.OrganizationID <= 0 {
		return nil, fleeterror.NewInternalErrorf("cannot create command batch: session missing organization_id")
	}

	identifiers, err := s.resolveSelectorIdentifiers(ctx, command.deviceSelector, command.commandType)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error resolving device identifiers: %v", err)
	}

	filterInput := CommandFilterInput{
		CommandType:       command.commandType,
		OrganizationID:    info.OrganizationID,
		Actor:             info.Actor,
		Source:            info.Source,
		DeviceIdentifiers: identifiers,
	}
	if firmware, ok := command.payload.(dto.FirmwareUpdatePayload); ok {
		filterInput.FirmwareComponent = firmware.FirmwareComponent
	}
	kept, skipped, err := applyFilters(ctx, s.filters, filterInput)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("preflight filter failed: %v", err)
	}

	if command.commandType == commandtype.Curtail && len(kept) > 0 {
		payload, ok := command.payload.(dto.CurtailPayload)
		if !ok {
			return nil, fleeterror.NewInternalError("invalid curtail payload")
		}
		support, err := s.capabilityChecker.CheckCurtailCapabilities(ctx, &pb.DeviceSelector{SelectionType: &pb.DeviceSelector_IncludeDevices{IncludeDevices: &commonpb.DeviceIdentifierList{DeviceIdentifiers: kept}}}, sdk.CurtailLevel(payload.Level), info.OrganizationID)
		if err != nil {
			return nil, err
		}
		filtered := make([]string, 0, len(kept))
		for _, id := range kept {
			switch {
			case support.Supported[id]:
				filtered = append(filtered, id)
			case support.Unsupported[id]:
				skipped = append(skipped, SkippedDevice{DeviceIdentifier: id, FilterName: CurtailUnsupportedFilterName, Reason: "equipment does not support this curtailment level"})
			default:
				skipped = append(skipped, SkippedDevice{DeviceIdentifier: id, FilterName: curtailSupportUnknownFilterName, Reason: "live device missing or driver not loaded"})
			}
		}
		kept = filtered
	}

	// External callers fail-closed on any skip. Resolve original identifiers
	// first so a stale selector with zero live devices returns InvalidArgument
	// regardless of how the kept/skipped partition fell.
	if isExternalCommand(info) && len(skipped) > 0 {
		deviceIDs, err := s.resolveIdentifiersToDeviceIDs(ctx, info.OrganizationID, identifiers)
		if err != nil {
			return nil, fleeterror.NewInternalErrorf("error resolving identifiers to device IDs: %v", err)
		}
		if len(deviceIDs) == 0 {
			return nil, fleeterror.NewInvalidArgumentError("no devices matched selector")
		}
		return nil, &preflightRejection{commandType: command.commandType, requested: identifiers, skipped: skipped}
	}

	if len(kept) == 0 && len(skipped) > 0 {
		return &CommandResult{Skipped: skipped}, nil
	}
	if len(kept) == 0 {
		return nil, fleeterror.NewInvalidArgumentError("no devices matched selector")
	}

	resolvedDevices, err := s.resolveIdentifiersToDevices(ctx, info.OrganizationID, kept)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error resolving identifiers to device IDs: %v", err)
	}
	if command.commandType == commandtype.FirmwareUpdate {
		firmwarePayload, ok := command.payload.(dto.FirmwareUpdatePayload)
		if !ok {
			return nil, fleeterror.NewInternalError("invalid firmware update payload")
		}
		var metadata files.FirmwareMetadata
		if command.firmwareMetadata != nil {
			metadata = *command.firmwareMetadata
		} else {
			var release func()
			metadata, release, err = s.filesService.LeaseFirmwareMetadata(firmwarePayload.FirmwareFileID)
			if err != nil {
				return nil, err
			}
			defer release()
		}
		if err := s.validateFirmwareUpdateTargets(ctx, info.OrganizationID, resolvedDevices, metadata); err != nil {
			return nil, err
		}
	}

	logPayload := command.payload
	var queuePayloads []queue.EnqueueMessage
	if command.commandType == commandtype.UpdateMinerPassword {
		passwordPayload, ok := command.payload.(dto.UpdateMinerPasswordPayload)
		if !ok {
			return nil, fleeterror.NewInternalError("invalid update miner password payload")
		}
		var err error
		logPayload, queuePayloads, err = s.prepareUpdateMinerPasswordDispatch(ctx, info.OrganizationID, resolvedDevices, passwordPayload)
		if err != nil {
			return nil, err
		}
	} else if command.commandType == commandtype.ApplyCurtailmentConfig {
		configPayload, ok := command.payload.(dto.ApplyCurtailmentConfigPayload)
		if !ok {
			return nil, fleeterror.NewInternalError("invalid curtailment config payload")
		}
		var err error
		logPayload, queuePayloads, err = s.prepareCurtailmentConfigDispatch(ctx, info.OrganizationID, resolvedDevices, configPayload)
		if err != nil {
			return nil, err
		}
	}

	payloadBytes, err := json.Marshal(logPayload)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error marshalling payload: %v", err)
	}
	deviceIDs := make([]int64, 0, len(resolvedDevices))
	dispatchedIdentifiers := make([]string, 0, len(resolvedDevices))
	for _, device := range resolvedDevices {
		deviceIDs = append(deviceIDs, device.id)
		dispatchedIdentifiers = append(dispatchedIdentifiers, device.identifier)
	}
	if len(deviceIDs) == 0 {
		if !isExternalCommand(info) {
			return &CommandResult{Skipped: skipped}, nil
		}
		return nil, fleeterror.NewInvalidArgumentError("no devices matched selector")
	}

	batchLogIdentifier, err := s.saveCommandBatchLogToDB(ctx, info, command, payloadBytes, len(deviceIDs))
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error saving command batch log to db: %v", err)
	}

	err = s.executionService.withAdmission(ctx, func(workCtx context.Context) error {
		if len(queuePayloads) == 0 {
			return s.messageQueue.Enqueue(workCtx, batchLogIdentifier, command.commandType, deviceIDs, command.payload)
		}
		return s.messageQueue.EnqueueMany(workCtx, batchLogIdentifier, command.commandType, queuePayloads)
	})
	if err != nil {
		var enqueueErr error
		switch {
		case errors.Is(err, errExecutionStoppedBeforeEnqueue):
			enqueueErr = fleeterror.NewInternalError("command execution service stopped before enqueue")
		case fleeterror.IsFailedPreconditionError(err):
			// Ownership admission rejects the whole selected batch. Preserve the
			// actionable caller error rather than describing it as a server fault.
			enqueueErr = err
		case len(queuePayloads) == 0:
			enqueueErr = fleeterror.NewInternalErrorf("error enqueuing a batch of commands: %v", err)
		default:
			enqueueErr = fleeterror.NewInternalErrorf("error enqueuing per-device command payloads: %v", err)
		}
		// Batch, queue and caller bookkeeping share the ambient transaction.
		// A failed enqueue rolls all of them back; trying to reconcile via a
		// separate transaction would wait on our own uncommitted batch lock.
		if db.GetTxQueries(ctx) != nil {
			return nil, enqueueErr
		}
		if err := s.reconcileFailedEnqueue(ctx, batchLogIdentifier, len(deviceIDs), enqueueErr); err != nil {
			return nil, err
		}
	}

	return &CommandResult{
		BatchIdentifier:             batchLogIdentifier,
		DispatchedCount:             len(deviceIDs),
		Skipped:                     skipped,
		DispatchedDeviceIdentifiers: dispatchedIdentifiers,
	}, nil
}

// finalizeDispatch starts batch tracking for real dispatches and records any
// best-effort filter skips. Blocked external commands are audited in
// processCommand before this helper is reached.
func (s *Service) finalizeDispatch(ctx context.Context, result *CommandResult, eventType, description string) {
	if result.BatchIdentifier == "" {
		return
	}
	if db.AfterCommit(ctx, func() {
		s.finalizeDispatch(db.WithoutTransaction(ctx), result, eventType, description)
	}) {
		return
	}
	var completedCallback onFinishedCallbackFunc
	if !CommandActivitySuppressed(ctx) {
		s.logCommandActivity(ctx, eventType, description, result.DispatchedCount, result.BatchIdentifier)
		completedCallback = s.buildActivityCompletedCallback(ctx, result.BatchIdentifier, eventType, description)
	}
	s.initializeStatusUpdateRoutine(result.BatchIdentifier, completedCallback)
	if len(result.Skipped) > 0 && !CommandActivitySuppressed(ctx) {
		s.logFilterSkips(ctx, eventType, result.DispatchedCount, result.Skipped)
	}
}

func (s *Service) Reboot(ctx context.Context, deviceSelector *pb.DeviceSelector) (*CommandResult, error) {
	result, err := s.processCommand(ctx, &Command{commandType: commandtype.Reboot, deviceSelector: deviceSelector, payload: nil})
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "reboot", "Reboot")
	return result, nil
}

// StopMining stops mining on the specified miners
func (s *Service) StopMining(ctx context.Context, deviceSelector *pb.DeviceSelector) (*CommandResult, error) {
	result, err := s.processCommand(
		ctx,
		&Command{commandType: commandtype.StopMining, deviceSelector: deviceSelector, payload: nil},
	)
	if err != nil {
		return nil, err
	}
	// A schedule sends each container its own sleep, and records each container that it
	// cannot stop. Thus activity must not say that this command skipped them.
	logged := *result
	logged.Skipped = slices.DeleteFunc(slices.Clone(result.Skipped), func(device SkippedDevice) bool {
		return device.FilterName == ScheduleContainerFilterName
	})
	s.finalizeDispatch(ctx, &logged, "stop_mining", "Sleep")
	return result, nil
}

// StartMining starts mining on the specified miners
func (s *Service) StartMining(ctx context.Context, deviceSelector *pb.DeviceSelector) (*CommandResult, error) {
	result, err := s.processCommand(
		ctx,
		&Command{commandType: commandtype.StartMining, deviceSelector: deviceSelector, payload: nil},
	)
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "start_mining", "Wake up")
	return result, nil
}

func (s *Service) SetCoolingMode(ctx context.Context, deviceSelector *pb.DeviceSelector, modeType commonpb.CoolingMode) (*CommandResult, error) {
	cm := dto.CoolingModePayload{Mode: modeType}
	result, err := s.processCommand(
		ctx,
		&Command{commandType: commandtype.SetCoolingMode, deviceSelector: deviceSelector, payload: cm},
	)
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "set_cooling_mode", "Cooling mode changed")
	return result, nil
}

func (s *Service) SetPowerTarget(ctx context.Context, deviceSelector *pb.DeviceSelector, performanceMode pb.PerformanceMode) (*CommandResult, error) {
	pt := dto.PowerTargetPayload{
		PerformanceMode: performanceMode,
	}
	result, err := s.processCommand(
		ctx,
		&Command{commandType: commandtype.SetPowerTarget, deviceSelector: deviceSelector, payload: pt},
	)
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "set_power_target", fmt.Sprintf("Power target changed to %s", performanceMode.String()))
	return result, nil
}

func (s *Service) DownloadLogs(ctx context.Context, deviceSelector *pb.DeviceSelector) (*CommandResult, error) {
	result, err := s.processCommand(
		ctx,
		&Command{commandType: commandtype.DownloadLogs, deviceSelector: deviceSelector, payload: nil},
	)
	if err != nil {
		return nil, err
	}

	if result.BatchIdentifier != "" {
		s.finalizeDownloadLogs(ctx, result)
	}

	return result, nil
}

func (s *Service) finalizeDownloadLogs(ctx context.Context, result *CommandResult) {
	if db.AfterCommit(ctx, func() { s.finalizeDownloadLogs(db.WithoutTransaction(ctx), result) }) {
		return
	}
	// Bundle callback runs first so the ZIP is on disk before the activity
	// log marks the batch as completed; the activity finalizer then writes
	// the completion row. Both are chained through composeFinalizers.
	bundleCb := s.filesService.DownloadLogsOnFinishedCallback(result.BatchIdentifier)
	activityCb := s.buildActivityCompletedCallback(ctx, result.BatchIdentifier, "download_logs", "Download logs")
	s.logCommandActivity(ctx, "download_logs", "Download logs", result.DispatchedCount, result.BatchIdentifier)
	s.initializeStatusUpdateRoutine(result.BatchIdentifier, composeFinalizers(bundleCb, activityCb))
}

func (s *Service) BlinkLED(ctx context.Context, deviceSelector *pb.DeviceSelector) (*CommandResult, error) {
	result, err := s.processCommand(ctx, &Command{commandType: commandtype.BlinkLED, deviceSelector: deviceSelector, payload: nil})
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "blink_led", "Blink LEDs")
	return result, nil
}

func (s *Service) FirmwareUpdate(ctx context.Context, deviceSelector *pb.DeviceSelector, firmwareFileID string) (*CommandResult, error) {
	// Persist the canonical id so queued commands compare equal to the ids the
	// files service reports (release channels match pending updates by file).
	canonicalFileID, err := files.CanonicalFirmwareFileID(firmwareFileID)
	if err == nil {
		_, err = s.filesService.GetFirmwareFilePath(canonicalFileID)
	}
	if err != nil {
		return nil, fleeterror.NewInvalidArgumentError(fmt.Sprintf("invalid firmware_file_id: %v", err))
	}
	// The component a file updates cannot change after upload. It decides
	// which release-channel assignment this command would compete with and
	// whose deployment provenance its completion invalidates. Metadata that
	// cannot be read names no component, so the command is refused: sent as
	// main firmware, a PSU capsule would pass a channel's PSU assignment.
	metadata, err := s.filesService.GetFirmwareMetadata(canonicalFileID)
	if err != nil {
		return nil, err
	}
	component := metadata.ComponentKey()

	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("get firmware command session: %v", err)
	}
	if info.OrganizationID <= 0 {
		return nil, fleeterror.NewInternalError("cannot create command batch: session missing organization_id")
	}
	// Snapshot the selection before admission. Rich fleet filters use their
	// own database connection; ownership of this selected set is still checked
	// under the scope lock immediately before enqueue.
	identifiers, err := s.resolveSelectorIdentifiers(ctx, deviceSelector, commandtype.FirmwareUpdate)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error resolving device identifiers: %v", err)
	}
	// Keep the payload present until the queued reference is committed. A
	// processCommand metadata lease alone ends before an enclosing commit.
	reader, _, err := s.filesService.OpenFirmwareFileForExecution(canonicalFileID, "")
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	var result *CommandResult
	transactor := sqlstores.NewSQLTransactor(s.conn)
	err = transactor.RunInTxNoRetry(ctx, func(ctx context.Context) error {
		// Reuse the channel mutation lock so assignment/scope changes cannot
		// slip between ownership preflight and enqueue. This transaction only
		// admits work; it does not wait for miner delivery.
		if err := db.GetTxQueries(ctx).LockReleaseChannelScopes(ctx, info.OrganizationID); err != nil {
			return fleeterror.NewInternalErrorf("lock firmware command admission: %v", err)
		}
		var err error
		result, err = s.admitCommand(ctx, &Command{
			commandType: commandtype.FirmwareUpdate,
			deviceSelector: &pb.DeviceSelector{SelectionType: &pb.DeviceSelector_IncludeDevices{
				IncludeDevices: &commonpb.DeviceIdentifierList{DeviceIdentifiers: identifiers},
			}},
			payload: dto.FirmwareUpdatePayload{FirmwareFileID: canonicalFileID, FirmwareComponent: component},
		})
		return err
	})
	if err != nil {
		return nil, s.auditPreflightRejection(ctx, err)
	}
	s.finalizeDispatch(ctx, result, "firmware_update", "Update firmware")
	return result, nil
}

// FirmwareUpdateArtifact dispatches a release-channel assignment using its
// persisted checksum and metadata snapshot. Callers must supply that saved
// snapshot, never metadata from a current file sidecar or an RPC request.
func (s *Service) FirmwareUpdateArtifact(ctx context.Context, deviceSelector *pb.DeviceSelector, checksum string, metadata files.FirmwareMetadata) (*CommandResult, error) {
	if err := files.ValidateFirmwareAssignmentMetadata(metadata); err != nil {
		return nil, fleeterror.NewFailedPreconditionErrorf("invalid firmware assignment metadata: %v", err)
	}
	fileID, release, err := s.filesService.LeaseFirmwareArtifact(checksum)
	if err != nil {
		return nil, err
	}
	defer release()

	result, err := s.processCommand(ctx, &Command{
		commandType:      commandtype.FirmwareUpdate,
		deviceSelector:   deviceSelector,
		payload:          dto.FirmwareUpdatePayload{FirmwareFileID: fileID, FirmwareChecksum: checksum, FirmwareComponent: metadata.ComponentKey()},
		firmwareMetadata: &metadata,
	})
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "firmware_update", "Update firmware")
	return result, nil
}

func (s *Service) validateFirmwareUpdateTargets(
	ctx context.Context,
	organizationID int64,
	devices []resolvedDevice,
	metadata files.FirmwareMetadata,
) error {
	if err := files.ValidateFirmwareMetadata(metadata); err != nil {
		return fleeterror.NewFailedPreconditionError("firmware target metadata is unknown; repair its metadata before deploying it")
	}

	identifiers := make([]string, 0, len(devices))
	for _, device := range devices {
		identifiers = append(identifiers, device.identifier)
	}
	properties, err := s.deviceStore.GetDevicePropertiesForRename(ctx, organizationID, identifiers, false)
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to load device targets for firmware compatibility validation: %v", err)
	}
	propertiesByIdentifier := make(map[string]stores.DeviceRenameProperties, len(properties))
	for _, property := range properties {
		propertiesByIdentifier[property.DeviceIdentifier] = property
	}

	mismatchCount := 0
	for _, identifier := range identifiers {
		property, ok := propertiesByIdentifier[identifier]
		if !ok || !metadata.MatchesTarget(property.Manufacturer, property.Model) {
			mismatchCount++
		}
	}
	if mismatchCount > 0 {
		return fleeterror.NewFailedPreconditionErrorf(
			"firmware targets %s %s, but %d of %d selected device(s) have a different or unknown target",
			metadata.TargetManufacturer,
			metadata.TargetModel,
			mismatchCount,
			len(identifiers),
		)
	}
	return nil
}

func (s *Service) Unpair(ctx context.Context, deviceSelector *pb.DeviceSelector) (*CommandResult, error) {
	result, err := s.processCommand(ctx, &Command{commandType: commandtype.Unpair, deviceSelector: deviceSelector, payload: nil})
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "unpair", "Unpair")
	return result, nil
}

// Curtail enqueues a curtailment command at the given level. Reconciler
// callers must set session.Actor=ActorCurtailment so the curtailment-active
// filter bypasses self-blocking.
func (s *Service) Curtail(ctx context.Context, deviceSelector *pb.DeviceSelector, level sdk.CurtailLevel) (*CommandResult, error) {
	payload := dto.CurtailPayload{Level: int32(level)}
	result, err := s.processCommand(
		ctx,
		&Command{commandType: commandtype.Curtail, deviceSelector: deviceSelector, payload: payload},
	)
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "curtail", "Curtail")
	return result, nil
}

// Uncurtail restores a device to its pre-curtailment mining state.
func (s *Service) Uncurtail(ctx context.Context, deviceSelector *pb.DeviceSelector) (*CommandResult, error) {
	result, err := s.processCommand(
		ctx,
		&Command{commandType: commandtype.Uncurtail, deviceSelector: deviceSelector, payload: nil},
	)
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "uncurtail", "Uncurtail")
	return result, nil
}

// ApplyCurtailmentConfigToProtoRigs replaces the rig-local fallback config on
// every paired Proto rig in the caller's organization. Operators do not manage
// a separate coverage list.
func (s *Service) ApplyCurtailmentConfigToProtoRigs(ctx context.Context, config sdk.CurtailmentConfig) error {
	allProtoRigs := protoRigCurtailmentSelector()
	identifiers, err := s.resolveSelectorIdentifiers(ctx, allProtoRigs, commandtype.ApplyCurtailmentConfig)
	if err != nil {
		return err
	}
	return s.ApplyCurtailmentConfigToDevices(ctx, config, identifiers)
}

// ApplyCurtailmentConfigToDevices replaces fallback config only on the requested
// live, fully paired Proto rigs in the caller's organization. An empty or stale
// target list is a no-op, so pairing and delivery retries cannot widen coverage.
func (s *Service) ApplyCurtailmentConfigToDevices(ctx context.Context, config sdk.CurtailmentConfig, identifiers []string) error {
	if len(identifiers) == 0 {
		return nil
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		return fleeterror.NewInternalErrorf("error getting session info from context: %v", err)
	}
	// Hold the eligibility locks through queue insertion. A pairing, deletion,
	// or manufacturer change cannot invalidate a selected target mid-dispatch.
	return sqlstores.NewSQLTransactor(s.conn).RunInTxNoRetry(ctx, func(txCtx context.Context) error {
		eligible, err := db.GetTxQueries(txCtx).GetPairedProtoDeviceIdentifiersByIdentifiers(txCtx, sqlc.GetPairedProtoDeviceIdentifiersByIdentifiersParams{
			ContainerDeviceClass: int32(commonpb.DeviceClass_DEVICE_CLASS_CONTAINER),
			OrgID:                info.OrganizationID,
			DeviceIdentifiers:    identifiers,
		})
		if err != nil {
			return err
		}
		return s.applyCurtailmentConfigToIdentifiers(txCtx, config, eligible)
	})
}

func (s *Service) applyCurtailmentConfigToIdentifiers(ctx context.Context, config sdk.CurtailmentConfig, identifiers []string) error {
	if len(identifiers) == 0 {
		return nil
	}
	result, err := s.processCommand(ctx, &Command{
		commandType: commandtype.ApplyCurtailmentConfig,
		deviceSelector: &pb.DeviceSelector{
			SelectionType: &pb.DeviceSelector_IncludeDevices{
				IncludeDevices: &commonpb.DeviceIdentifierList{DeviceIdentifiers: identifiers},
			},
		},
		payload: dto.ApplyCurtailmentConfigPayload{Config: &config},
	})
	if err != nil {
		return err
	}
	s.finalizeDispatch(ctx, result, "apply_curtailment_config", "Applied rig curtailment fallback config")
	return nil
}

func protoRigCurtailmentSelector() *pb.DeviceSelector {
	return &pb.DeviceSelector{
		SelectionType: &pb.DeviceSelector_AllDevices{
			AllDevices: &pb.DeviceFilter{
				Manufacturers: []string{"Proto"},
				PairingStatus: []fleetpb.PairingStatus{
					fleetpb.PairingStatus_PAIRING_STATUS_PAIRED,
				},
			},
		},
	}
}

// verifyUserCredentials verifies the provided username and password match the current authenticated user
// This provides an additional security layer for sensitive operations
func (s *Service) verifyUserCredentials(ctx context.Context, username string, password string) error {
	// Validate required fields
	if username == "" {
		return fleeterror.NewInvalidArgumentError("user_username is required")
	}
	if password == "" {
		return fleeterror.NewInvalidArgumentError("user_password is required")
	}

	// Use auth service to verify credentials are valid
	if err := s.credentialsVerifier.VerifySessionCredentials(ctx, username, password); err != nil {
		return err
	}

	// Verify the username matches the current authenticated session user
	// This prevents a logged-in user from providing another user's credentials
	user, err := s.userStore.GetUserByUsername(ctx, username)
	if err != nil {
		return fleeterror.NewInternalErrorf("error getting user: %v", err)
	}

	info, err := session.GetInfo(ctx)
	if err != nil {
		return fleeterror.NewInternalErrorf("error getting session info: %v", err)
	}

	if user.ID != info.UserID {
		return fleeterror.NewForbiddenErrorf("username does not match authenticated user")
	}

	return nil
}

func (s *Service) UpdateMinerPassword(
	ctx context.Context,
	deviceSelector *pb.DeviceSelector,
	newPassword string,
	currentPassword string,
	userUsername string,
	userPassword string,
) (*CommandResult, error) {
	// Validate required fields
	if newPassword == "" {
		return nil, fleeterror.NewInvalidArgumentError("new_password is required")
	}
	if currentPassword == "" {
		return nil, fleeterror.NewInvalidArgumentError("current_password is required")
	}

	// Verify user credentials before allowing password change
	if err := s.verifyUserCredentials(ctx, userUsername, userPassword); err != nil {
		return nil, err
	}

	payload := dto.UpdateMinerPasswordPayload{
		NewPassword:     newPassword,
		CurrentPassword: currentPassword,
	}

	result, err := s.processCommand(
		ctx,
		&Command{
			commandType:    commandtype.UpdateMinerPassword,
			deviceSelector: deviceSelector,
			payload:        payload,
		},
	)
	if err != nil {
		return nil, err
	}
	s.finalizeDispatch(ctx, result, "update_miner_password", "Manage security")
	return result, nil
}

func (s *Service) StreamCommandBatchUpdates(ctx context.Context, msg *pb.StreamCommandBatchUpdatesRequest) (<-chan *pb.StreamCommandBatchUpdatesResponse, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, err
	}

	batchID := msg.GetBatchIdentifier()
	err = db.WithTransactionNoResult(ctx, s.conn, func(q sqlc.Querier) error {
		_, err := getBatchHeaderForOrg(ctx, q, batchID, info.OrganizationID)
		return err
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, fleeterror.NewCanceledError()
		}
		return nil, err
	}

	responseChan := make(chan *pb.StreamCommandBatchUpdatesResponse, 100)

	statusChan, err := s.statusService.StreamCommandBatchUpdates(ctx, batchID, info.OrganizationID)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error creating stream: %v", err)
	}

	// Start goroutine to handle the batch updates stream
	go func() {
		defer close(responseChan)

		for {
			select {
			case <-ctx.Done():
				return
			case status, ok := <-statusChan:
				if !ok {
					return
				}
				select {
				case <-ctx.Done():
					return
				case responseChan <- status:
				}
			}
		}

	}()

	return responseChan, nil
}

func getBatchHeaderForOrg(ctx context.Context, q sqlc.Querier, batchID string, organizationID int64) (sqlc.GetBatchHeaderForOrgRow, error) {
	header, err := q.GetBatchHeaderForOrg(ctx, sqlc.GetBatchHeaderForOrgParams{
		Uuid:           batchID,
		OrganizationID: sql.NullInt64{Int64: organizationID, Valid: true},
	})
	if errors.Is(err, sql.ErrNoRows) {
		return header, fleeterror.NewNotFoundErrorf("command batch %s not found", batchID)
	}
	return header, err
}

func (s *Service) GetCommandBatchLogBundle(ctx context.Context, batchUUID string) (*pb.GetCommandBatchLogBundleResponse, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error getting session info: %v", err)
	}

	batch, err := db.WithTransaction(ctx, s.conn, func(q sqlc.Querier) (sqlc.GetBatchHeaderForOrgRow, error) {
		return getBatchHeaderForOrg(ctx, q, batchUUID, info.OrganizationID)
	})
	if err != nil {
		if fleeterror.IsNotFoundError(err) {
			return nil, err
		}
		return nil, fleeterror.NewInternalErrorf("error reading command batch: %v", err)
	}
	downloadLogs := commandtype.DownloadLogs
	if batch.Type != downloadLogs.String() {
		return nil, fleeterror.NewNotFoundErrorf("command batch %s not found", batchUUID)
	}
	if batch.Status != sqlc.BatchStatusEnumFINISHED {
		return nil, fleeterror.NewInternalError("log bundle is not available yet, please try again later")
	}
	if err := s.filesService.EnsureBatchLogBundle(batchUUID); err != nil {
		return nil, fleeterror.NewInternalErrorf("error bundling logs: %v", err)
	}

	file, err := s.filesService.GetBatchLogBundleFile(batchUUID)
	if err != nil {
		return nil, err
	}

	s.filesService.ScheduleBatchLogCleanup(batchUUID, 30*time.Minute)

	return &pb.GetCommandBatchLogBundleResponse{
		Filename:  file.Filename,
		ChunkData: file.Data,
	}, nil
}

// CheckCommandCapabilities validates command support for selected devices.
// Returns capability check results with unsupported miners grouped by model/firmware.
func (s *Service) CheckCommandCapabilities(ctx context.Context, req *pb.CheckCommandCapabilitiesRequest) (*pb.CheckCommandCapabilitiesResponse, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error getting session info: %v", err)
	}

	return s.capabilityChecker.CheckCapabilities(ctx, req.DeviceSelector, req.CommandType, info.OrganizationID)
}

// maxBatchDeviceResults caps the number of per-device rows returned by
// GetCommandBatchDeviceResults. The activity-log drill-down only needs a
// bounded slice; larger batches can be fetched page-by-page in a follow-up.
const maxBatchDeviceResults = 5000

// GetCommandBatchDeviceResults returns the per-device outcome for a command
// batch so the activity-log UI can drill into which miners succeeded or
// failed. Org-scoped via command_batch_log.organization_id.
//
// details_pruned is true only when the batch is FINISHED with devices_count>0
// and no per-device rows remain. PENDING/PROCESSING batches keep it false so
// the UI knows to keep polling; empty-selector batches (devices_count=0) also
// keep it false because they never had details to prune.
func (s *Service) GetCommandBatchDeviceResults(ctx context.Context, req *pb.GetCommandBatchDeviceResultsRequest) (*pb.GetCommandBatchDeviceResultsResponse, error) {
	if req == nil || strings.TrimSpace(req.BatchIdentifier) == "" {
		return nil, fleeterror.NewInvalidArgumentError("batch_identifier is required")
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error getting session info: %v", err)
	}

	type resultsBundle struct {
		header sqlc.GetBatchHeaderForOrgRow
		counts sqlc.GetBatchStatusAndDeviceCountsRow
		rows   []sqlc.ListBatchDeviceResultsRow
	}
	// REPEATABLE READ + ReadOnly so header/counts/rows share one snapshot;
	// the default READ COMMITTED would let concurrent worker writes to
	// command_on_device_log produce inconsistent counts vs device_results.
	bundle, err := db.WithTransaction(ctx, s.conn, func(q sqlc.Querier) (resultsBundle, error) {
		var b resultsBundle
		header, hErr := getBatchHeaderForOrg(ctx, q, req.BatchIdentifier, info.OrganizationID)
		if hErr != nil {
			return b, hErr
		}
		b.header = header

		counts, cErr := q.GetBatchStatusAndDeviceCounts(ctx, sqlc.GetBatchStatusAndDeviceCountsParams{
			Uuid:           req.BatchIdentifier,
			OrganizationID: info.OrganizationID,
		})
		if cErr != nil {
			return b, cErr
		}
		b.counts = counts

		// Pass (cap + 1) so Go can detect truncation via len(rows) > cap
		// without pulling the full table through the driver first.
		rows, rErr := q.ListBatchDeviceResults(ctx, sqlc.ListBatchDeviceResultsParams{
			Uuid:    req.BatchIdentifier,
			MaxRows: int32(maxBatchDeviceResults + 1),
		})
		if rErr != nil {
			return b, rErr
		}
		b.rows = rows
		return b, nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		if fleeterror.IsNotFoundError(err) {
			return nil, err
		}
		return nil, fleeterror.NewInternalErrorf("error loading batch results: %v", err)
	}

	header := bundle.header
	counts := bundle.counts
	rows := bundle.rows

	truncated := len(rows) > maxBatchDeviceResults
	capped := rows
	if truncated {
		capped = capped[:maxBatchDeviceResults]
	}

	results := make([]*pb.CommandBatchDeviceResult, 0, len(capped))
	for _, row := range capped {
		entry := &pb.CommandBatchDeviceResult{
			Status:    deviceCommandStatusToProto(row.Status),
			UpdatedAt: timestamppb.New(row.UpdatedAt),
		}
		if row.DeviceIdentifier.Valid {
			entry.DeviceIdentifier = row.DeviceIdentifier.String
		}
		if row.ErrorInfo.Valid {
			msg := row.ErrorInfo.String
			entry.ErrorMessage = &msg
		}
		// Compose the display name from the raw captured fields using the same
		// rule the live fleet read path uses (see fleetmanagement.ComposeDeviceName).
		// Historical rows (pre-migration) have all three NULL → name is "" → leave
		// DeviceName unset so the frontend falls back to the UUID.
		if name := fleetmanagement.ComposeDeviceName(
			row.CustomName.String,
			row.Manufacturer.String,
			row.Model.String,
		); name != "" {
			entry.DeviceName = &name
		}
		if row.IpAddress.Valid {
			ip := row.IpAddress.String
			entry.IpAddress = &ip
		}
		if row.MacAddress.Valid {
			mac := row.MacAddress.String
			entry.MacAddress = &mac
		}
		results = append(results, entry)
	}

	// #nosec G115 -- counts come from SUM over command_on_device_log, bounded by
	// devices_count which itself fits in int32.
	successCount := int32(counts.SuccessfulDevices)
	// #nosec G115 -- same bound as successCount.
	failureCount := int32(counts.FailedDevices)

	detailsPruned := header.DevicesCount > 0 &&
		header.Status == sqlc.BatchStatusEnumFINISHED &&
		len(rows) == 0

	var origin *pb.CommandBatchOrigin
	if header.OriginKind.Valid {
		origin = &pb.CommandBatchOrigin{Kind: header.OriginKind.String, Identifier: header.OriginIdentifier.String}
	}
	return &pb.GetCommandBatchDeviceResultsResponse{
		BatchIdentifier: header.Uuid,
		CommandType:     header.Type,
		Status:          strings.ToLower(string(header.Status)),
		TotalCount:      header.DevicesCount,
		SuccessCount:    successCount,
		FailureCount:    failureCount,
		DeviceResults:   results,
		DetailsPruned:   detailsPruned,
		Truncated:       truncated,
		Origin:          origin,
	}, nil
}

func deviceCommandStatusToProto(s sqlc.DeviceCommandStatusEnum) string {
	switch s {
	case sqlc.DeviceCommandStatusEnumSUCCESS:
		return "success"
	case sqlc.DeviceCommandStatusEnumFAILED:
		return "failed"
	default:
		return strings.ToLower(string(s))
	}
}
