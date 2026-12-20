package miner

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sync"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/deviceendpoints"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	telemetrypb "github.com/block/proto-fleet/server/generated/grpc/telemetry/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	diagnosticsModels "github.com/block/proto-fleet/server/internal/domain/diagnostics/models"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/miner/remotenode"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/id"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	remoteTelemetryStatusTTL          = 15 * time.Second
	remoteTelemetryAckSlack           = time.Second
	remoteTelemetryGateAcquireTimeout = 30 * time.Second
)

var remoteTelemetryDefaultCommandTimeout = 5 * time.Second

// A retry must leave the node most of its usual 4s fetch budget plus ack slack.
// With less, a slow but healthy device would fail the retry where a requeue
// gets the full budget next cycle.
var remoteTelemetryBusyRetryMinRemaining = 3*time.Second + remoteTelemetryAckSlack

var _ interfaces.Miner = (*RemoteFleetNodeMiner)(nil)
var _ interfaces.PoolClearVerifier = (*RemoteFleetNodeMiner)(nil)
var _ interfaces.FirmwareUpdateStatusProvider = (*RemoteFleetNodeMiner)(nil)
var _ interfaces.MinerCurtailmentConfigurator = (*RemoteFleetNodeMiner)(nil)

type remoteTelemetryRoute struct {
	endpoints          []*commonpb.DeviceEndpoint
	rpcPort            int32
	rpcTLS             bool
	deviceClass        commonpb.DeviceClass
	fleetNodeID        int64
	orgID              int64
	siteID             int64
	sessionScope       []byte
	deviceIdentifier   string
	driverName         string
	manufacturer       string
	model              string
	firmwareVersion    string
	serialNumber       string
	macAddress         string
	ipAddress          string
	port               string
	urlScheme          string
	credentialUsername []byte
	credentialPassword []byte
}

type cachedTelemetryStatus struct {
	status    models.MinerStatus
	fetchedAt time.Time
}

type RemoteFleetNodeMiner struct {
	route          remoteTelemetryRoute
	sender         remotenode.CommandSender
	gate           remotenode.Gate
	delegate       interfaces.Miner
	connectionInfo networking.ConnectionInfo

	mu     sync.Mutex
	latest *cachedTelemetryStatus
	now    func() time.Time
}

func (s *Service) remoteRouteFromRow(row sqlc.GetFleetNodeTelemetryRouteByDeviceIdentifierRow) (remoteTelemetryRoute, error) {
	controllers, err := deviceendpoints.Decode([]byte(row.Endpoints))
	if err != nil {
		return remoteTelemetryRoute{}, err
	}
	scope, err := fleetNodeSessionScope(row)
	if err != nil {
		return remoteTelemetryRoute{}, err
	}
	return remoteTelemetryRoute{
		sessionScope:       scope,
		endpoints:          controllers,
		deviceClass:        commonpb.DeviceClass(row.DeviceClass),
		fleetNodeID:        row.FleetNodeID,
		orgID:              row.OrgID,
		siteID:             row.SiteID.Int64,
		deviceIdentifier:   row.DeviceIdentifier,
		driverName:         row.DriverName,
		manufacturer:       row.Manufacturer.String,
		model:              row.Model.String,
		firmwareVersion:    row.FirmwareVersion.String,
		serialNumber:       row.SerialNumber.String,
		macAddress:         row.MacAddress,
		ipAddress:          row.IpAddress,
		port:               row.Port,
		urlScheme:          row.UrlScheme,
		rpcPort:            row.RpcPort,
		rpcTLS:             row.RpcTls,
		credentialUsername: fleetNodeCredentialBytes(row.UsernameEnc),
		credentialPassword: fleetNodeCredentialBytes(row.PasswordEnc),
	}, nil
}

func fleetNodeSessionScope(row sqlc.GetFleetNodeTelemetryRouteByDeviceIdentifierRow) ([]byte, error) {
	material, err := json.Marshal(struct {
		FleetNodeID int64
		DriverName  string
		DeviceClass int32
		IPAddress   string
		Port        string
		URLScheme   string
		RPCPort     int32
		RPCTLS      bool
		Endpoints   string

		DeviceID           int64
		DeviceIdentifier   string
		SerialNumber       sql.NullString
		MACAddress         string
		DiscoveredDeviceID int64

		UsernameEnc       sql.NullString
		PasswordEnc       sql.NullString
		CredentialVersion sql.NullTime
		PairedAt          sql.NullTime

		OrgID      int64
		SiteID     sql.NullInt64
		WriteEpoch int64
	}{
		FleetNodeID: row.FleetNodeID,
		DriverName:  row.DriverName,
		DeviceClass: row.DeviceClass,
		IPAddress:   row.IpAddress,
		Port:        row.Port,
		URLScheme:   row.UrlScheme,
		RPCPort:     row.RpcPort,
		RPCTLS:      row.RpcTls,
		Endpoints:   row.Endpoints,

		DeviceID:           row.ID,
		DeviceIdentifier:   row.DeviceIdentifier,
		SerialNumber:       row.SerialNumber,
		MACAddress:         row.MacAddress,
		DiscoveredDeviceID: row.DiscoveredDeviceID,

		UsernameEnc:       row.UsernameEnc,
		PasswordEnc:       row.PasswordEnc,
		CredentialVersion: row.CredentialVersion,
		PairedAt:          row.PairedAt,

		OrgID:      row.OrgID,
		SiteID:     row.SiteID,
		WriteEpoch: row.WriteEpoch,
	})
	if err != nil {
		return nil, fmt.Errorf("encode fleet node session binding: %w", err)
	}
	sum := sha256.Sum256(material)
	return sum[:], nil
}

func newRemoteFleetNodeMiner(route remoteTelemetryRoute, sender remotenode.CommandSender, gate remotenode.Gate, delegate interfaces.Miner) (*RemoteFleetNodeMiner, error) {
	scheme, err := networking.ProtocolFromString(route.urlScheme)
	if err != nil {
		return nil, err
	}
	conn, err := networking.NewConnectionInfo(route.ipAddress, route.port, scheme)
	if err != nil {
		return nil, err
	}
	return &RemoteFleetNodeMiner{
		route:          route,
		sender:         sender,
		gate:           gate,
		delegate:       delegate,
		connectionInfo: *conn,
		now:            time.Now,
	}, nil
}

func (m *RemoteFleetNodeMiner) GetDriverName() string {
	return m.route.driverName
}

func (m *RemoteFleetNodeMiner) GetID() models.DeviceIdentifier {
	return models.DeviceIdentifier(m.route.deviceIdentifier)
}

func (m *RemoteFleetNodeMiner) GetOrgID() int64 {
	return m.route.orgID
}

func (m *RemoteFleetNodeMiner) GetSiteID() int64 {
	return m.route.siteID
}

func (m *RemoteFleetNodeMiner) GetSerialNumber() string {
	return m.route.serialNumber
}

func (m *RemoteFleetNodeMiner) GetConnectionInfo() networking.ConnectionInfo {
	return m.connectionInfo
}

func (m *RemoteFleetNodeMiner) GetWebViewURL() *url.URL {
	return m.connectionInfo.GetURL()
}

func (m *RemoteFleetNodeMiner) GetDeviceMetrics(ctx context.Context) (modelsV2.DeviceMetrics, error) {
	requestStartedAt := m.now()
	result, decodedMetrics, err := m.fetchTelemetry(ctx)
	if err != nil {
		return modelsV2.DeviceMetrics{}, err
	}
	metrics := telemetryResultToDeviceMetrics(result, decodedMetrics, requestStartedAt)
	metrics.FreshnessSourceNodeID = m.route.fleetNodeID
	m.rememberStatus(result.GetDeviceStatus())
	return metrics, nil
}

func (m *RemoteFleetNodeMiner) GetDeviceStatus(ctx context.Context) (models.MinerStatus, error) {
	m.mu.Lock()
	if m.latest != nil && m.now().Sub(m.latest.fetchedAt) <= remoteTelemetryStatusTTL {
		status := m.latest.status
		m.mu.Unlock()
		return status, nil
	}
	m.mu.Unlock()

	result, _, err := m.fetchTelemetry(ctx)
	if err != nil {
		return models.MinerStatusOffline, err
	}
	status := deviceStatusToMinerStatus(result.GetDeviceStatus())
	m.rememberStatus(result.GetDeviceStatus())
	return status, nil
}

func (m *RemoteFleetNodeMiner) fetchTelemetry(ctx context.Context) (*telemetrypb.FleetNodeTelemetryResult, *modelsV2.DeviceMetrics, error) {
	if m.sender == nil {
		return nil, nil, fleeterror.NewConnectionError(m.route.deviceIdentifier, errors.New("fleet node control registry is not configured"))
	}
	commandTimeout := remoteTelemetryCommandTimeoutFromContext(ctx)
	release, err := m.acquireTelemetryGate(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, nil, fleeterror.NewPlainError(
			fmt.Sprintf("fleet node telemetry context ended before command send: %v", err),
			connect.CodeDeadlineExceeded,
		)
	}
	commandCtx, cancel := remoteTelemetryCommandContext(ctx, commandTimeout)
	defer cancel()
	ack, err := remotenode.RetryRejectedBusy(commandCtx, release, remoteTelemetryBusyRetryMinRemaining, m.acquireTelemetryGate, m.sendTelemetry,
		"fleet_node_id", m.route.fleetNodeID, "device_identifier", m.route.deviceIdentifier, "command", "telemetry")
	if err != nil {
		if errors.Is(err, control.ErrNoActiveStream) || errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, fleeterror.NewConnectionError(m.route.deviceIdentifier, err)
		}
		return nil, nil, err
	}
	if ack.GetCode() != gatewaypb.AckCode_ACK_CODE_OK || !ack.GetSucceeded() {
		return nil, nil, m.errorFromAck(ack)
	}
	if len(ack.GetPayload()) == 0 {
		return nil, nil, fleeterror.NewInternalError("fleet node telemetry ack missing payload")
	}
	result := &telemetrypb.FleetNodeTelemetryResult{}
	if err := proto.Unmarshal(ack.GetPayload(), result); err != nil {
		return nil, nil, fleeterror.NewInternalErrorf("unmarshal fleet node telemetry payload: %v", err)
	}
	if err := validateTelemetryResult(result); err != nil {
		return nil, nil, err
	}
	metrics, err := decodeTelemetryDeviceMetrics(result.GetDeviceMetricsJson())
	if err != nil {
		return nil, nil, err
	}
	if result.GetDeviceIdentifier() != m.route.deviceIdentifier {
		return nil, nil, fleeterror.NewInternalErrorf(
			"fleet node telemetry result device_identifier mismatch: got %q, want %q",
			result.GetDeviceIdentifier(),
			m.route.deviceIdentifier,
		)
	}
	return result, metrics, nil
}

func (m *RemoteFleetNodeMiner) acquireTelemetryGate(ctx context.Context) (func(), error) {
	if m.gate == nil {
		return func() {}, nil
	}
	gateCtx, cancel := remoteTelemetryGateContext(ctx)
	defer cancel()
	release, err := m.gate.Acquire(gateCtx, m.route.fleetNodeID)
	if err != nil {
		return nil, fleeterror.NewPlainError(
			fmt.Sprintf("timed out waiting for a fleet node telemetry command slot: %v", err),
			connect.CodeResourceExhausted,
		)
	}
	return release, nil
}

func (m *RemoteFleetNodeMiner) sendTelemetry(ctx context.Context) (*gatewaypb.ControlAck, error) {
	payload, err := proto.Marshal(&gatewaypb.AgentCommand{
		SessionScope: m.route.sessionScope,
		Command: &gatewaypb.AgentCommand_Telemetry{
			Telemetry: m.telemetryRequest(ctx),
		},
	})
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("marshal fleet node telemetry command: %v", err)
	}
	return m.sender.SendCommand(ctx, m.route.fleetNodeID, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1, &gatewaypb.ControlCommand{
		CommandId: id.GenerateID(),
		Payload:   payload,
	})
}

func (m *RemoteFleetNodeMiner) telemetryRequest(ctx context.Context) *telemetrypb.FleetNodeTelemetryRequest {
	req := &telemetrypb.FleetNodeTelemetryRequest{
		DeviceClass:        m.route.deviceClass,
		DeviceIdentifier:   m.route.deviceIdentifier,
		IpAddress:          m.route.ipAddress,
		Port:               m.route.port,
		UrlScheme:          m.route.urlScheme,
		RpcPort:            m.route.rpcPort,
		RpcTls:             m.route.rpcTLS,
		Endpoints:          m.route.endpoints,
		DriverName:         m.route.driverName,
		Manufacturer:       m.route.manufacturer,
		Model:              m.route.model,
		FirmwareVersion:    m.route.firmwareVersion,
		SerialNumber:       m.route.serialNumber,
		MacAddress:         m.route.macAddress,
		CredentialUsername: m.route.credentialUsername,
		CredentialPassword: m.route.credentialPassword,
	}
	if timeout := remoteTelemetryTimeoutFromContext(ctx); timeout > 0 {
		req.Timeout = durationpb.New(timeout)
	}
	return req
}

func remoteTelemetryCommandTimeoutFromContext(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	timeout := time.Until(deadline)
	if timeout <= 0 {
		return 0
	}
	return timeout
}

func remoteTelemetryGateContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, remoteTelemetryGateAcquireTimeout)
}

func remoteTelemetryCommandContext(ctx context.Context, commandTimeout time.Duration) (context.Context, context.CancelFunc) {
	if commandTimeout <= 0 {
		commandTimeout = remoteTelemetryDefaultCommandTimeout
	}
	return context.WithTimeout(ctx, commandTimeout)
}

func remoteTelemetryTimeoutFromContext(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0
	}
	if remaining > remoteTelemetryAckSlack {
		return remaining - remoteTelemetryAckSlack
	}
	return remaining
}

func (m *RemoteFleetNodeMiner) errorFromAck(ack *gatewaypb.ControlAck) error {
	msg := ack.GetErrorMessage()
	if msg == "" {
		msg = fmt.Sprintf("fleet node telemetry command failed with ack code %s", ack.GetCode().String())
	}
	switch ack.GetCode() {
	case gatewaypb.AckCode_ACK_CODE_AGENT_INCAPABLE,
		gatewaypb.AckCode_ACK_CODE_UNIMPLEMENTED:
		return fleeterror.NewUnimplementedError(msg)
	case gatewaypb.AckCode_ACK_CODE_BAD_REQUEST:
		return fleeterror.NewInvalidArgumentError(msg)
	case gatewaypb.AckCode_ACK_CODE_BUSY:
		return fleeterror.NewPlainError(
			fmt.Sprintf("fleet node busy; retry shortly: %s", msg),
			connect.CodeResourceExhausted,
		)
	case gatewaypb.AckCode_ACK_CODE_FORBIDDEN:
		return fleeterror.NewForbiddenError(msg)
	case gatewaypb.AckCode_ACK_CODE_UNAUTHENTICATED:
		return fleeterror.NewUnauthenticatedErrorf("fleet node telemetry authentication failed: %s", msg)
	case gatewaypb.AckCode_ACK_CODE_OK:
		return fleeterror.NewInternalError(msg)
	case gatewaypb.AckCode_ACK_CODE_SCAN_FAILED:
		connectionErr := fleeterror.NewConnectionError(m.route.deviceIdentifier, errors.New(msg))
		connectionErr.DeviceProbeFailed = ack.GetMinerProbeFailed() && !ack.GetSucceeded()
		return connectionErr
	case gatewaypb.AckCode_ACK_CODE_REPORT_FAILED,
		gatewaypb.AckCode_ACK_CODE_PARTIAL,
		gatewaypb.AckCode_ACK_CODE_FAILED_PRECONDITION, // only device writes send it
		gatewaypb.AckCode_ACK_CODE_INTERNAL,
		gatewaypb.AckCode_ACK_CODE_UNSPECIFIED:
		return fleeterror.NewInternalError(msg)
	default:
		return fleeterror.NewInternalError(msg)
	}
}

func validateTelemetryResult(result *telemetrypb.FleetNodeTelemetryResult) error {
	if err := protovalidate.Validate(result); err != nil {
		return fleeterror.NewInternalErrorf("invalid fleet node telemetry payload: %v", err)
	}
	if ts := result.GetTimestamp().AsTime(); ts.Before(time.Unix(0, 0)) || ts.After(time.Now().Add(5*time.Minute)) {
		return fleeterror.NewInternalErrorf("invalid fleet node telemetry timestamp: %s", ts.Format(time.RFC3339Nano))
	}
	for name, value := range map[string]*float64{
		"hashrate_hs":   result.HashrateHs,
		"temp_c":        result.TempC,
		"fan_rpm":       result.FanRpm,
		"power_w":       result.PowerW,
		"efficiency_jh": result.EfficiencyJh,
	} {
		if value != nil && (math.IsNaN(*value) || math.IsInf(*value, 0)) {
			return fleeterror.NewInternalErrorf("invalid fleet node telemetry %s: non-finite value", name)
		}
	}
	return nil
}

func decodeTelemetryDeviceMetrics(payload []byte) (*modelsV2.DeviceMetrics, error) {
	if len(payload) == 0 {
		return nil, nil
	}
	var metrics modelsV2.DeviceMetrics
	if err := json.Unmarshal(payload, &metrics); err != nil {
		return nil, fleeterror.NewInternalErrorf("invalid fleet node telemetry device metrics payload: %v", err)
	}
	return &metrics, nil
}

func (m *RemoteFleetNodeMiner) rememberStatus(status telemetrypb.DeviceStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.latest = &cachedTelemetryStatus{
		status:    deviceStatusToMinerStatus(status),
		fetchedAt: m.now(),
	}
}

func telemetryResultToDeviceMetrics(result *telemetrypb.FleetNodeTelemetryResult, metrics *modelsV2.DeviceMetrics, requestStartedAt time.Time) modelsV2.DeviceMetrics {
	var freshnessObservedAt time.Time
	if age := result.TelemetryObservationAge; age != nil && age.CheckValid() == nil && age.AsDuration() >= 0 && !requestStartedAt.IsZero() {
		freshnessObservedAt = requestStartedAt.Add(-age.AsDuration())
	}
	var uptimeSeconds *uint64
	var uptimeObservedAt time.Time
	if age := result.UptimeObservationAge; result.UptimeSeconds != nil && age != nil && age.CheckValid() == nil && age.AsDuration() >= 0 && !requestStartedAt.IsZero() {
		uptimeSeconds = result.UptimeSeconds
		// Subtracting the age at response assembly from our earlier request start
		// gives a conservative bound without comparing node and server wall clocks.
		uptimeObservedAt = requestStartedAt.Add(-age.AsDuration())
	}
	if metrics == nil {
		var healthReason *string
		if result.GetHealthReason() != "" {
			reason := result.GetHealthReason()
			healthReason = &reason
		}
		metrics = &modelsV2.DeviceMetrics{
			Health:                telemetryHealthToV2(result.GetHealthStatus(), result.GetDeviceStatus()),
			HealthReason:          healthReason,
			DefaultPasswordActive: result.DefaultPasswordActive,
			HashrateHS:            scalarMetricToV2(result.HashrateHs, modelsV2.MetricKindRate),
			TempC:                 scalarMetricToV2(result.TempC, modelsV2.MetricKindGauge),
			FanRPM:                scalarMetricToV2(result.FanRpm, modelsV2.MetricKindGauge),
			PowerW:                scalarMetricToV2(result.PowerW, modelsV2.MetricKindGauge),
			EfficiencyJH:          scalarMetricToV2(result.EfficiencyJh, modelsV2.MetricKindGauge),
		}
	}
	metrics.DeviceIdentifier = result.GetDeviceIdentifier()
	metrics.Timestamp = result.GetTimestamp().AsTime()
	metrics.FreshnessObservedAt = freshnessObservedAt
	metrics.FirmwareVersion = result.GetFirmwareVersion()
	metrics.UptimeSeconds = uptimeSeconds
	metrics.UptimeObservedAt = uptimeObservedAt
	return *metrics
}

func scalarMetricToV2(value *float64, kind modelsV2.MetricKind) *modelsV2.MetricValue {
	if value == nil {
		return nil
	}
	return &modelsV2.MetricValue{
		Value: *value,
		Kind:  kind,
	}
}

func telemetryHealthToV2(health telemetrypb.DeviceHealthStatus, status telemetrypb.DeviceStatus) modelsV2.HealthStatus {
	switch health {
	case telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_HEALTHY_ACTIVE:
		return modelsV2.HealthHealthyActive
	case telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_HEALTHY_INACTIVE:
		return modelsV2.HealthHealthyInactive
	case telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_WARNING:
		return modelsV2.HealthWarning
	case telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_CRITICAL:
		return modelsV2.HealthCritical
	case telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_UNKNOWN:
		return modelsV2.HealthUnknown
	case telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_UNSPECIFIED:
		return deviceStatusToHealth(status)
	default:
		return modelsV2.HealthUnknown
	}
}

func deviceStatusToHealth(status telemetrypb.DeviceStatus) modelsV2.HealthStatus {
	switch status {
	case telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE:
		return modelsV2.HealthHealthyActive
	case telemetrypb.DeviceStatus_DEVICE_STATUS_INACTIVE,
		telemetrypb.DeviceStatus_DEVICE_STATUS_MAINTENANCE,
		telemetrypb.DeviceStatus_DEVICE_STATUS_NEEDS_MINING_POOL:
		return modelsV2.HealthHealthyInactive
	case telemetrypb.DeviceStatus_DEVICE_STATUS_ERROR:
		return modelsV2.HealthCritical
	case telemetrypb.DeviceStatus_DEVICE_STATUS_OFFLINE,
		telemetrypb.DeviceStatus_DEVICE_STATUS_UPDATING,
		telemetrypb.DeviceStatus_DEVICE_STATUS_REBOOT_REQUIRED,
		telemetrypb.DeviceStatus_DEVICE_STATUS_UNSPECIFIED:
		return modelsV2.HealthUnknown
	default:
		return modelsV2.HealthUnknown
	}
}

func deviceStatusToMinerStatus(status telemetrypb.DeviceStatus) models.MinerStatus {
	switch status {
	case telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE:
		return models.MinerStatusActive
	case telemetrypb.DeviceStatus_DEVICE_STATUS_OFFLINE:
		return models.MinerStatusOffline
	case telemetrypb.DeviceStatus_DEVICE_STATUS_INACTIVE:
		return models.MinerStatusInactive
	case telemetrypb.DeviceStatus_DEVICE_STATUS_MAINTENANCE:
		return models.MinerStatusMaintenance
	case telemetrypb.DeviceStatus_DEVICE_STATUS_ERROR:
		return models.MinerStatusError
	case telemetrypb.DeviceStatus_DEVICE_STATUS_NEEDS_MINING_POOL:
		return models.MinerStatusNeedsMiningPool
	case telemetrypb.DeviceStatus_DEVICE_STATUS_UPDATING:
		return models.MinerStatusUpdating
	case telemetrypb.DeviceStatus_DEVICE_STATUS_REBOOT_REQUIRED:
		return models.MinerStatusRebootRequired
	case telemetrypb.DeviceStatus_DEVICE_STATUS_UNSPECIFIED:
		return models.MinerStatusUnknown
	default:
		return models.MinerStatusUnknown
	}
}

func (m *RemoteFleetNodeMiner) unsupported(operation string) error {
	return fleeterror.NewUnimplementedErrorf("fleet node remote %s is not implemented", operation)
}

func (m *RemoteFleetNodeMiner) Reboot(ctx context.Context) error {
	if m.delegate != nil {
		return m.delegate.Reboot(ctx)
	}
	return m.unsupported("reboot")
}

func (m *RemoteFleetNodeMiner) StartMining(ctx context.Context) error {
	if m.delegate != nil {
		return m.delegate.StartMining(ctx)
	}
	return m.unsupported("start mining")
}

func (m *RemoteFleetNodeMiner) StopMining(ctx context.Context) error {
	if m.delegate != nil {
		return m.delegate.StopMining(ctx)
	}
	return m.unsupported("stop mining")
}

func (m *RemoteFleetNodeMiner) Curtail(ctx context.Context, req sdk.CurtailRequest) error {
	if m.delegate != nil {
		return m.delegate.Curtail(ctx, req)
	}
	return m.unsupported("curtailment")
}

func (m *RemoteFleetNodeMiner) Uncurtail(ctx context.Context, req sdk.UncurtailRequest) error {
	if m.delegate != nil {
		return m.delegate.Uncurtail(ctx, req)
	}
	return m.unsupported("curtailment")
}

func (m *RemoteFleetNodeMiner) ApplyCurtailmentConfig(ctx context.Context, payload dto.ApplyCurtailmentConfigPayload) error {
	if configurator, ok := m.delegate.(interfaces.MinerCurtailmentConfigurator); ok {
		return configurator.ApplyCurtailmentConfig(ctx, payload)
	}
	return m.unsupported("apply curtailment config")
}

func (m *RemoteFleetNodeMiner) SetCoolingMode(ctx context.Context, payload dto.CoolingModePayload) error {
	if m.delegate != nil {
		return m.delegate.SetCoolingMode(ctx, payload)
	}
	return m.unsupported("set cooling mode")
}

func (m *RemoteFleetNodeMiner) GetCoolingMode(ctx context.Context) (commonpb.CoolingMode, error) {
	if m.delegate != nil {
		return m.delegate.GetCoolingMode(ctx)
	}
	return commonpb.CoolingMode_COOLING_MODE_UNSPECIFIED, m.unsupported("get cooling mode")
}

func (m *RemoteFleetNodeMiner) SetPowerTarget(ctx context.Context, payload dto.PowerTargetPayload) error {
	if m.delegate != nil {
		return m.delegate.SetPowerTarget(ctx, payload)
	}
	return m.unsupported("set power target")
}

func (m *RemoteFleetNodeMiner) UpdateMiningPools(ctx context.Context, payload dto.UpdateMiningPoolsPayload) error {
	if m.delegate != nil {
		return m.delegate.UpdateMiningPools(ctx, payload)
	}
	return m.unsupported("update mining pools")
}

func (m *RemoteFleetNodeMiner) UpdateMinerPassword(ctx context.Context, payload dto.UpdateMinerPasswordPayload) error {
	if m.delegate != nil {
		return m.delegate.UpdateMinerPassword(ctx, payload)
	}
	return m.unsupported("update miner password")
}

func (m *RemoteFleetNodeMiner) UpdateMinerPasswordWithCredentials(ctx context.Context, payload dto.UpdateMinerPasswordPayload) (*gatewaypb.EncryptedCredentials, error) {
	if updater, ok := m.delegate.(interfaces.MinerPasswordCredentialUpdater); ok {
		return updater.UpdateMinerPasswordWithCredentials(ctx, payload)
	}
	return nil, m.unsupported("update miner password with encrypted credentials")
}

func (m *RemoteFleetNodeMiner) BlinkLED(ctx context.Context) error {
	if m.delegate != nil {
		return m.delegate.BlinkLED(ctx)
	}
	return m.unsupported("blink LED")
}

func (m *RemoteFleetNodeMiner) DownloadLogs(ctx context.Context, outputPath string) error {
	if m.delegate != nil {
		return m.delegate.DownloadLogs(ctx, outputPath)
	}
	return m.unsupported("download logs")
}

func (m *RemoteFleetNodeMiner) FirmwareUpdate(ctx context.Context, firmware sdk.FirmwareFile) error {
	if m.delegate != nil {
		return m.delegate.FirmwareUpdate(ctx, firmware)
	}
	return m.unsupported("firmware update")
}

func (m *RemoteFleetNodeMiner) GetFirmwareUpdateStatus(ctx context.Context) (*sdk.FirmwareUpdateStatus, error) {
	provider, ok := m.delegate.(interfaces.FirmwareUpdateStatusProvider)
	if ok {
		return provider.GetFirmwareUpdateStatus(ctx)
	}
	return nil, m.unsupported("get firmware update status")
}

func (m *RemoteFleetNodeMiner) Unpair(ctx context.Context) error {
	if m.delegate != nil {
		return m.delegate.Unpair(ctx)
	}
	return m.unsupported("unpair")
}

func (m *RemoteFleetNodeMiner) GetErrors(ctx context.Context) (diagnosticsModels.DeviceErrors, error) {
	if m.delegate != nil {
		return m.delegate.GetErrors(ctx)
	}
	return diagnosticsModels.DeviceErrors{DeviceID: m.route.deviceIdentifier}, m.unsupported("get errors")
}

func (m *RemoteFleetNodeMiner) GetMiningPools(ctx context.Context) ([]interfaces.MinerConfiguredPool, error) {
	if m.delegate != nil {
		return m.delegate.GetMiningPools(ctx)
	}
	return nil, m.unsupported("get mining pools")
}

func (m *RemoteFleetNodeMiner) VerifyPoolsCleared(ctx context.Context) (bool, error) {
	if verifier, ok := m.delegate.(interfaces.PoolClearVerifier); ok {
		return verifier.VerifyPoolsCleared(ctx)
	}
	return false, m.unsupported("verify pool clearing")
}
