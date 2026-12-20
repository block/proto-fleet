package miner

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	telemetrypb "github.com/block/proto-fleet/server/generated/grpc/telemetry/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/curtailmentconfig"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/miner/remotenode"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

func TestFleetNodeSessionScopeTracksBindingChanges(t *testing.T) {
	type routeRow = sqlc.GetFleetNodeTelemetryRouteByDeviceIdentifierRow
	row := routeRow{DeviceIdentifier: "miner", IpAddress: "192.0.2.1"}
	want, err := fleetNodeSessionScope(row)
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		change func(*routeRow)
	}{
		{"node assignment", func(r *routeRow) { r.FleetNodeID = 1 }},
		{"driver", func(r *routeRow) { r.DriverName = "proto" }},
		{"device class", func(r *routeRow) { r.DeviceClass = 1 }},
		{"IP address", func(r *routeRow) { r.IpAddress = "192.0.2.2" }},
		{"port", func(r *routeRow) { r.Port = "80" }},
		{"URL scheme", func(r *routeRow) { r.UrlScheme = "http" }},
		{"RPC port", func(r *routeRow) { r.RpcPort = 443 }},
		{"RPC TLS", func(r *routeRow) { r.RpcTls = true }},
		{"controller endpoints", func(r *routeRow) { r.Endpoints = `[{"host":"192.0.2.2","port":443}]` }},
		{"device row", func(r *routeRow) { r.ID = 1 }},
		{"device identifier", func(r *routeRow) { r.DeviceIdentifier = "replacement" }},
		{"serial number", func(r *routeRow) { r.SerialNumber = sql.NullString{String: "SN123", Valid: true} }},
		{"MAC address", func(r *routeRow) { r.MacAddress = "02:00:00:00:00:01" }},
		{"discovered device", func(r *routeRow) { r.DiscoveredDeviceID = 1 }},
		{"credential username", func(r *routeRow) { r.UsernameEnc = sql.NullString{String: "user", Valid: true} }},
		{"credential password", func(r *routeRow) { r.PasswordEnc = sql.NullString{String: "password", Valid: true} }},
		{"credential version", func(r *routeRow) { r.CredentialVersion = sql.NullTime{Time: time.Unix(1, 0), Valid: true} }},
		{"pairing time", func(r *routeRow) { r.PairedAt = sql.NullTime{Time: time.Unix(1, 0), Valid: true} }},
		{"organization", func(r *routeRow) { r.OrgID = 1 }},
		{"site", func(r *routeRow) { r.SiteID = sql.NullInt64{Int64: 1, Valid: true} }},
		{"write epoch", func(r *routeRow) { r.WriteEpoch = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			updated := row
			tc.change(&updated)
			got, err := fleetNodeSessionScope(updated)
			require.NoError(t, err)
			require.NotEqual(t, want, got)
		})
	}

	row.Manufacturer = sql.NullString{String: "Bitmain", Valid: true}
	row.Model = sql.NullString{String: "S19", Valid: true}
	row.FirmwareVersion = sql.NullString{String: "fw-1", Valid: true}
	got, err := fleetNodeSessionScope(row)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestRemoteFleetNodeMinerApplyCurtailmentConfigForwardsToDelegate(t *testing.T) {
	delegate := &recordingCurtailmentConfigMiner{}
	miner := &RemoteFleetNodeMiner{delegate: delegate}
	payload := dto.ApplyCurtailmentConfigPayload{
		EncryptedConfig: &dto.NodeEncryptedPayload{
			Algorithm:       curtailmentconfig.Algorithm,
			EphemeralPubkey: []byte("ephemeral-public-key"),
			Nonce:           []byte("nonce"),
			Ciphertext:      []byte("ciphertext"),
		},
	}

	require.NoError(t, miner.ApplyCurtailmentConfig(t.Context(), payload))
	assert.Equal(t, payload, delegate.payload)
}

type recordingCurtailmentConfigMiner struct {
	interfaces.Miner
	payload dto.ApplyCurtailmentConfigPayload
}

func (m *recordingCurtailmentConfigMiner) ApplyCurtailmentConfig(_ context.Context, payload dto.ApplyCurtailmentConfigPayload) error {
	m.payload = payload
	return nil
}

func TestRemoteFleetNodeMinerGetDeviceMetricsHappyPath(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	assertTelemetryRequest(t, cmd, "node-device")
	publishTelemetryAck(t, stream, cmd.GetCommandId(), telemetryResult("node-device"))

	got := receiveMetricsResult(t, results)
	require.NoError(t, got.err)
	assert.Equal(t, "node-device", got.metrics.DeviceIdentifier)
	assert.EqualValues(t, 12, got.metrics.FreshnessSourceNodeID)
	assert.Equal(t, 100.0, got.metrics.HashrateHS.Value)
	assert.Equal(t, "fw-1", got.metrics.FirmwareVersion)
}

func TestRemoteFleetNodeMinerGetDeviceMetricsRequiresCommandProtocolV1(t *testing.T) {
	registry := control.NewRegistry()
	stream, err := registry.RegisterAuthenticated(12, "legacy", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_UNSPECIFIED)
	require.NoError(t, err)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	_, err = miner.GetDeviceMetrics(t.Context())

	assert.True(t, fleeterror.IsFailedPreconditionError(err))
	select {
	case cmd := <-stream.Outgoing:
		t.Fatalf("legacy node received telemetry command %q", cmd.GetCommandId())
	default:
	}
}

func TestRemoteFleetNodeMinerGetDeviceMetricsPreservesComponentPayload(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	result := telemetryResult("node-device")
	payloadMetrics := modelsV2.DeviceMetrics{
		DeviceIdentifier: "plugin-reported-id",
		Timestamp:        result.GetTimestamp().AsTime(),
		FirmwareVersion:  "plugin-fw",
		Health:           modelsV2.HealthHealthyActive,
		HashBoards: []modelsV2.HashBoardMetrics{{
			ComponentInfo: modelsV2.ComponentInfo{Index: 0, Name: "board-0"},
			TempC:         &modelsV2.MetricValue{Value: 72, Kind: modelsV2.MetricKindGauge},
			ASICs: []modelsV2.ASICMetrics{{
				ComponentInfo: modelsV2.ComponentInfo{Index: 2, Name: "asic-2"},
				TempC:         &modelsV2.MetricValue{Value: 83, Kind: modelsV2.MetricKindGauge},
			}},
		}},
	}
	payload, err := json.Marshal(payloadMetrics)
	require.NoError(t, err)
	result.DeviceMetricsJson = payload
	publishTelemetryAck(t, stream, cmd.GetCommandId(), result)

	got := receiveMetricsResult(t, results)
	require.NoError(t, got.err)
	assert.Equal(t, "node-device", got.metrics.DeviceIdentifier)
	assert.Equal(t, "fw-1", got.metrics.FirmwareVersion)
	require.Len(t, got.metrics.HashBoards, 1)
	require.Len(t, got.metrics.HashBoards[0].ASICs, 1)
	assert.Equal(t, 83.0, got.metrics.HashBoards[0].ASICs[0].TempC.Value)
}

func BenchmarkRemoteFleetNodeMinerGetDeviceMetrics(b *testing.B) {
	miner := newTestRemoteFleetNodeMiner(b, control.NewRegistry())
	result := telemetryResult("node-device")
	metrics := modelsV2.DeviceMetrics{
		DeviceIdentifier: result.GetDeviceIdentifier(),
		Timestamp:        result.GetTimestamp().AsTime(),
		FirmwareVersion:  result.GetFirmwareVersion(),
		Health:           modelsV2.HealthHealthyActive,
		HashrateHS:       &modelsV2.MetricValue{Value: 100e12, Kind: modelsV2.MetricKindRate},
	}
	for index := range 3 {
		metrics.HashBoards = append(metrics.HashBoards, modelsV2.HashBoardMetrics{
			ComponentInfo: modelsV2.ComponentInfo{Index: index, Name: fmt.Sprintf("board-%d", index)},
			HashRateHS:    &modelsV2.MetricValue{Value: 33e12, Kind: modelsV2.MetricKindRate},
			TempC:         &modelsV2.MetricValue{Value: 72, Kind: modelsV2.MetricKindGauge},
		})
	}
	for index := range 4 {
		metrics.FanMetrics = append(metrics.FanMetrics, modelsV2.FanMetrics{
			ComponentInfo: modelsV2.ComponentInfo{Index: index, Name: fmt.Sprintf("fan-%d", index)},
			RPM:           &modelsV2.MetricValue{Value: 2500, Kind: modelsV2.MetricKindGauge},
		})
	}
	deviceMetricsJSON, err := json.Marshal(metrics)
	require.NoError(b, err)
	result.DeviceMetricsJson = deviceMetricsJSON
	payload, err := proto.Marshal(result)
	require.NoError(b, err)
	ack := &gatewaypb.ControlAck{Succeeded: true, Code: gatewaypb.AckCode_ACK_CODE_OK, Payload: payload}
	miner.sender = telemetryRetrySender(func(context.Context, *gatewaypb.ControlCommand) (*gatewaypb.ControlAck, error) {
		return ack, nil
	})
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := miner.GetDeviceMetrics(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRemoteFleetNodeMinerGetDeviceMetricsUsesNodeLimiter(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	gate := &recordingTelemetryGate{}
	miner := newTestRemoteFleetNodeMinerWithGate(t, registry, gate)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	assert.Equal(t, []int64{12}, gate.acquired)
	assert.Empty(t, gate.released)
	publishTelemetryAck(t, stream, cmd.GetCommandId(), telemetryResult("node-device"))

	require.NoError(t, receiveMetricsResult(t, results).err)
	assert.Equal(t, []int64{12}, gate.released)
}

func TestRemoteFleetNodeMinerGetDeviceMetricsStopsWaitingForLimiterWhenCallerExpires(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	gate := newBlockingTelemetryGate()
	miner := newTestRemoteFleetNodeMinerWithGate(t, registry, gate)

	results := make(chan metricsResult, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	go func() {
		metrics, err := miner.GetDeviceMetrics(ctx)
		results <- metricsResult{metrics: metrics, err: err}
	}()

	require.Equal(t, int64(12), gate.waitForAcquire(t))
	got := receiveMetricsResult(t, results)

	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "timed out waiting for a fleet node telemetry command slot")
	select {
	case cmd := <-stream.Outgoing:
		t.Fatalf("caller deadline should prevent sending command after limiter wait, got command %q", cmd.GetCommandId())
	default:
	}
}

func TestRemoteFleetNodeMinerGetDeviceMetricsSendsContextTimeoutWithSlack(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	go func() {
		metrics, err := miner.GetDeviceMetrics(ctx)
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	env := &gatewaypb.AgentCommand{}
	require.NoError(t, proto.Unmarshal(cmd.GetPayload(), env))
	req := env.GetTelemetry()
	require.NotNil(t, req)
	require.NotNil(t, req.GetTimeout())
	assert.Greater(t, req.GetTimeout().AsDuration(), 5*time.Second)
	assert.LessOrEqual(t, req.GetTimeout().AsDuration(), 7*time.Second)
	publishTelemetryAck(t, stream, cmd.GetCommandId(), telemetryResult("node-device"))

	require.NoError(t, receiveMetricsResult(t, results).err)
}

func TestRemoteFleetNodeMinerGetDeviceMetricsSendsDefaultTimeoutWithoutCallerDeadline(t *testing.T) {
	oldTimeout := remoteTelemetryDefaultCommandTimeout
	remoteTelemetryDefaultCommandTimeout = 3 * time.Second
	defer func() { remoteTelemetryDefaultCommandTimeout = oldTimeout }()

	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	env := &gatewaypb.AgentCommand{}
	require.NoError(t, proto.Unmarshal(cmd.GetPayload(), env))
	req := env.GetTelemetry()
	require.NotNil(t, req)
	require.NotNil(t, req.GetTimeout())
	assert.InDelta(t, 2, req.GetTimeout().AsDuration().Seconds(), 0.5)
	publishTelemetryAck(t, stream, cmd.GetCommandId(), telemetryResult("node-device"))

	require.NoError(t, receiveMetricsResult(t, results).err)
}

func TestRemoteFleetNodeMinerGetDeviceMetricsNoActiveStream(t *testing.T) {
	miner := newTestRemoteFleetNodeMiner(t, control.NewRegistry())

	_, err := miner.GetDeviceMetrics(context.Background())

	require.Error(t, err)
	var connectionErr fleeterror.ConnectionError
	require.ErrorAs(t, err, &connectionErr)
	require.False(t, connectionErr.DeviceProbeFailed)
}

func TestRemoteFleetNodeMinerGetDeviceStatusPreservesProbeFailureFromAck(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		t.Run(fmt.Sprintf("confirmed=%t", confirmed), func(t *testing.T) {
			registry := control.NewRegistry()
			stream := registry.Register(12)
			defer stream.Unregister()
			miner := newTestRemoteFleetNodeMiner(t, registry)
			type result struct {
				status models.MinerStatus
				err    error
			}
			results := make(chan result, 1)
			go func() {
				status, err := miner.GetDeviceStatus(t.Context())
				results <- result{status, err}
			}()
			command := receiveRemoteCommand(t, stream)
			stream.PublishAck(&gatewaypb.ControlAck{
				CommandId: command.GetCommandId(), Code: gatewaypb.AckCode_ACK_CODE_SCAN_FAILED,
				ErrorMessage: "connection refused", MinerProbeFailed: confirmed,
			})
			select {
			case got := <-results:
				require.Equal(t, models.MinerStatusOffline, got.status)
				var connectionErr fleeterror.ConnectionError
				require.ErrorAs(t, got.err, &connectionErr)
				require.Equal(t, confirmed, connectionErr.DeviceProbeFailed)
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for status")
			}
		})
	}
}

func TestRemoteFleetNodeMinerGetDeviceMetricsTimesOutWithoutCallerDeadline(t *testing.T) {
	oldTimeout := remoteTelemetryDefaultCommandTimeout
	remoteTelemetryDefaultCommandTimeout = 20 * time.Millisecond
	defer func() { remoteTelemetryDefaultCommandTimeout = oldTimeout }()

	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	_ = receiveRemoteCommand(t, stream)
	got := receiveMetricsResult(t, results)

	require.Error(t, got.err)
	assert.True(t, fleeterror.IsConnectionError(got.err))
}

func TestRemoteFleetNodeMinerGetDeviceMetricsMapsAckTimeoutToConnectionError(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	go func() {
		metrics, err := miner.GetDeviceMetrics(ctx)
		results <- metricsResult{metrics: metrics, err: err}
	}()

	_ = receiveRemoteCommand(t, stream)
	got := receiveMetricsResult(t, results)

	require.Error(t, got.err)
	assert.True(t, fleeterror.IsConnectionError(got.err))
}

func TestRemoteFleetNodeMinerGetDeviceMetricsMapsUnsupportedAck(t *testing.T) {
	for _, code := range []gatewaypb.AckCode{
		gatewaypb.AckCode_ACK_CODE_AGENT_INCAPABLE,
		gatewaypb.AckCode_ACK_CODE_UNIMPLEMENTED,
	} {
		t.Run(code.String(), func(t *testing.T) {
			registry := control.NewRegistry()
			stream := registry.Register(12)
			defer stream.Unregister()
			miner := newTestRemoteFleetNodeMiner(t, registry)

			results := make(chan metricsResult, 1)
			go func() {
				metrics, err := miner.GetDeviceMetrics(context.Background())
				results <- metricsResult{metrics: metrics, err: err}
			}()

			cmd := receiveRemoteCommand(t, stream)
			stream.PublishAck(&gatewaypb.ControlAck{
				CommandId:    cmd.GetCommandId(),
				Code:         code,
				ErrorMessage: "driver missing",
			})

			got := receiveMetricsResult(t, results)
			require.Error(t, got.err)
			assert.True(t, fleeterror.IsUnimplementedError(got.err))
		})
	}
}

func TestRemoteFleetNodeMinerGetDeviceMetricsMapsBusyAckToResourceExhausted(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	for range 3 {
		cmd := receiveRemoteCommand(t, stream)
		stream.PublishAck(&gatewaypb.ControlAck{
			CommandId:    cmd.GetCommandId(),
			Code:         gatewaypb.AckCode_ACK_CODE_BUSY,
			ErrorMessage: "retry shortly",
		})
	}

	got := receiveMetricsResult(t, results)
	require.Error(t, got.err)
	assert.True(t, fleeterror.IsResourceExhaustedError(got.err))
}

func TestRemoteFleetNodeMinerGetDeviceMetricsRejectsFailedOKAck(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	stream.PublishAck(&gatewaypb.ControlAck{
		CommandId:    cmd.GetCommandId(),
		Succeeded:    false,
		Code:         gatewaypb.AckCode_ACK_CODE_OK,
		ErrorMessage: "agent rejected telemetry command",
	})

	got := receiveMetricsResult(t, results)
	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "agent rejected telemetry command")
}

func TestRemoteFleetNodeMinerGetDeviceMetricsMapsUnauthenticatedAck(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	stream.PublishAck(&gatewaypb.ControlAck{
		CommandId:    cmd.GetCommandId(),
		Code:         gatewaypb.AckCode_ACK_CODE_UNAUTHENTICATED,
		ErrorMessage: "bad credentials",
	})

	got := receiveMetricsResult(t, results)
	require.Error(t, got.err)
	assert.True(t, fleeterror.IsAuthenticationError(got.err))
}

func TestRemoteFleetNodeMinerGetDeviceMetricsMapsForbiddenAck(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	stream.PublishAck(&gatewaypb.ControlAck{
		CommandId:    cmd.GetCommandId(),
		Code:         gatewaypb.AckCode_ACK_CODE_FORBIDDEN,
		ErrorMessage: "default password must be changed",
	})

	got := receiveMetricsResult(t, results)
	require.Error(t, got.err)
	assert.True(t, fleeterror.IsForbiddenError(got.err))
}

func TestRemoteFleetNodeMinerGetDeviceMetricsMapsScanFailedAckToConnectionError(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	stream.PublishAck(&gatewaypb.ControlAck{
		CommandId:    cmd.GetCommandId(),
		Code:         gatewaypb.AckCode_ACK_CODE_SCAN_FAILED,
		ErrorMessage: "miner unreachable",
	})

	got := receiveMetricsResult(t, results)
	require.Error(t, got.err)
	assert.True(t, fleeterror.IsConnectionError(got.err))
}

func TestRemoteFleetNodeMinerGetDeviceMetricsRejectsMalformedPayload(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	stream.PublishAck(&gatewaypb.ControlAck{
		CommandId: cmd.GetCommandId(),
		Succeeded: true,
		Code:      gatewaypb.AckCode_ACK_CODE_OK,
		Payload:   []byte{0xff},
	})

	got := receiveMetricsResult(t, results)
	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "unmarshal fleet node telemetry payload")
}

func TestRemoteFleetNodeMinerGetDeviceMetricsRejectsInvalidPayload(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	result := telemetryResult("node-device")
	result.Timestamp = nil
	publishTelemetryAck(t, stream, cmd.GetCommandId(), result)

	got := receiveMetricsResult(t, results)
	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "invalid fleet node telemetry payload")
}

func TestRemoteFleetNodeMinerRejectsInvalidDeviceMetricsJSON(t *testing.T) {
	miner := newTestRemoteFleetNodeMiner(t, control.NewRegistry())
	for _, deviceMetricsJSON := range []string{`{`, `{"hashrate_hs": []}`} {
		result := telemetryResult("node-device")
		result.DeviceMetricsJson = []byte(deviceMetricsJSON)
		payload, err := proto.Marshal(result)
		require.NoError(t, err)
		miner.sender = telemetryRetrySender(func(context.Context, *gatewaypb.ControlCommand) (*gatewaypb.ControlAck, error) {
			return &gatewaypb.ControlAck{Succeeded: true, Code: gatewaypb.AckCode_ACK_CODE_OK, Payload: payload}, nil
		})

		_, err = miner.GetDeviceMetrics(t.Context())
		require.ErrorContains(t, err, "invalid fleet node telemetry device metrics payload")
		status, err := miner.GetDeviceStatus(t.Context())
		require.ErrorContains(t, err, "invalid fleet node telemetry device metrics payload")
		require.Equal(t, models.MinerStatusOffline, status)
	}
}

func TestRemoteFleetNodeMinerGetDeviceMetricsRejectsNonFiniteMetric(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	result := telemetryResult("node-device")
	result.HashrateHs = ptrFloat64(math.NaN())
	publishTelemetryAck(t, stream, cmd.GetCommandId(), result)

	got := receiveMetricsResult(t, results)
	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "non-finite")
}

func TestRemoteFleetNodeMinerGetDeviceMetricsRejectsMismatchedIdentifier(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	result := telemetryResult("other-device")
	result.DeviceMetricsJson = []byte(`{"device_identifier":"node-device"}`)
	publishTelemetryAck(t, stream, cmd.GetCommandId(), result)

	got := receiveMetricsResult(t, results)
	require.Error(t, got.err)
	assert.Contains(t, got.err.Error(), "device_identifier mismatch")
}

func TestRemoteFleetNodeMinerGetDeviceStatusReusesFreshTelemetryResult(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	publishTelemetryAck(t, stream, cmd.GetCommandId(), telemetryResult("node-device"))
	require.NoError(t, receiveMetricsResult(t, results).err)

	status, err := miner.GetDeviceStatus(context.Background())

	require.NoError(t, err)
	assert.Equal(t, models.MinerStatusActive, status)
	select {
	case cmd := <-stream.Outgoing:
		t.Fatalf("status should have reused cached telemetry result, got extra command %q", cmd.GetCommandId())
	default:
	}
}

func TestRemoteFleetNodeMinerGetDeviceMetricsCarriesDefaultPasswordActive(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	active := true
	result := telemetryResult("node-device")
	result.DefaultPasswordActive = &active
	publishTelemetryAck(t, stream, cmd.GetCommandId(), result)

	got := receiveMetricsResult(t, results)
	require.NoError(t, got.err)
	require.NotNil(t, got.metrics.DefaultPasswordActive)
	assert.True(t, *got.metrics.DefaultPasswordActive)
}

func TestRemoteFleetNodeMinerGetDeviceMetricsPreservesTelemetryHealthWarning(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	result := telemetryResult("node-device")
	result.DeviceStatus = telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE
	result.HealthStatus = telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_WARNING
	publishTelemetryAck(t, stream, cmd.GetCommandId(), result)

	got := receiveMetricsResult(t, results)
	require.NoError(t, got.err)
	assert.Equal(t, modelsV2.HealthWarning, got.metrics.Health)
}

func TestRemoteFleetNodeMinerGetDeviceMetricsFallsBackToStatusForLegacyHealth(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	result := telemetryResult("node-device")
	result.DeviceStatus = telemetrypb.DeviceStatus_DEVICE_STATUS_NEEDS_MINING_POOL
	result.HealthStatus = telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_UNSPECIFIED
	publishTelemetryAck(t, stream, cmd.GetCommandId(), result)

	got := receiveMetricsResult(t, results)
	require.NoError(t, got.err)
	assert.Equal(t, modelsV2.HealthHealthyInactive, got.metrics.Health)
}

func TestRemoteFleetNodeMinerNeedsMiningPoolKeepsExactStatus(t *testing.T) {
	registry := control.NewRegistry()
	stream := registry.Register(12)
	defer stream.Unregister()
	miner := newTestRemoteFleetNodeMiner(t, registry)

	results := make(chan metricsResult, 1)
	go func() {
		metrics, err := miner.GetDeviceMetrics(context.Background())
		results <- metricsResult{metrics: metrics, err: err}
	}()

	cmd := receiveRemoteCommand(t, stream)
	result := telemetryResult("node-device")
	result.DeviceStatus = telemetrypb.DeviceStatus_DEVICE_STATUS_NEEDS_MINING_POOL
	result.HealthStatus = telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_HEALTHY_INACTIVE
	result.DeviceMetricsJson = []byte(`{"health":"health_healthy_inactive"}`)
	publishTelemetryAck(t, stream, cmd.GetCommandId(), result)

	got := receiveMetricsResult(t, results)
	require.NoError(t, got.err)
	assert.Equal(t, modelsV2.HealthHealthyInactive, got.metrics.Health)

	status, err := miner.GetDeviceStatus(context.Background())

	require.NoError(t, err)
	assert.Equal(t, models.MinerStatusNeedsMiningPool, status)
	select {
	case cmd := <-stream.Outgoing:
		t.Fatalf("status should have reused cached telemetry result, got extra command %q", cmd.GetCommandId())
	default:
	}
}

type metricsResult struct {
	metrics modelsV2.DeviceMetrics
	err     error
}

func newTestRemoteFleetNodeMiner(t testing.TB, registry *control.Registry) *RemoteFleetNodeMiner {
	t.Helper()
	return newTestRemoteFleetNodeMinerWithGate(t, registry, nil)
}

func newTestRemoteFleetNodeMinerWithGate(t testing.TB, registry *control.Registry, gate remotenode.Gate) *RemoteFleetNodeMiner {
	t.Helper()
	miner, err := newRemoteFleetNodeMiner(remoteTelemetryRoute{
		fleetNodeID:        12,
		orgID:              7,
		deviceIdentifier:   "node-device",
		driverName:         "antminer",
		manufacturer:       "Bitmain",
		model:              "S19",
		firmwareVersion:    "fw-0",
		serialNumber:       "SN123",
		macAddress:         "aa:bb:cc:dd:ee:ff",
		ipAddress:          "10.0.0.5",
		port:               "80",
		urlScheme:          "http",
		credentialUsername: []byte("node-encrypted-user"),
		credentialPassword: []byte("node-encrypted-pass"),
	}, registry, gate, nil)
	require.NoError(t, err)
	return miner
}

type recordingTelemetryGate struct {
	acquired []int64
	released []int64
}

func (g *recordingTelemetryGate) Acquire(_ context.Context, fleetNodeID int64) (func(), error) {
	g.acquired = append(g.acquired, fleetNodeID)
	return func() { g.released = append(g.released, fleetNodeID) }, nil
}

type blockingTelemetryGate struct {
	acquired chan int64
	release  chan struct{}
}

func newBlockingTelemetryGate() *blockingTelemetryGate {
	return &blockingTelemetryGate{
		acquired: make(chan int64, 1),
		release:  make(chan struct{}),
	}
}

func (g *blockingTelemetryGate) Acquire(ctx context.Context, fleetNodeID int64) (func(), error) {
	g.acquired <- fleetNodeID
	select {
	case <-g.release:
		return func() {}, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for test limiter release: %w", ctx.Err())
	}
}

func (g *blockingTelemetryGate) waitForAcquire(t *testing.T) int64 {
	t.Helper()
	select {
	case fleetNodeID := <-g.acquired:
		return fleetNodeID
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for limiter acquire")
		return 0
	}
}

func receiveRemoteCommand(t *testing.T, stream *control.Stream) *gatewaypb.ControlCommand {
	t.Helper()
	select {
	case cmd := <-stream.Outgoing:
		return cmd
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for remote command")
		return nil
	}
}

func receiveMetricsResult(t *testing.T, ch <-chan metricsResult) metricsResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for metrics result")
		return metricsResult{}
	}
}

func assertTelemetryRequest(t *testing.T, cmd *gatewaypb.ControlCommand, wantDeviceID string) {
	t.Helper()
	env := &gatewaypb.AgentCommand{}
	require.NoError(t, proto.Unmarshal(cmd.GetPayload(), env))
	req := env.GetTelemetry()
	require.NotNil(t, req)
	assert.Equal(t, wantDeviceID, req.GetDeviceIdentifier())
	assert.Equal(t, "10.0.0.5", req.GetIpAddress())
	assert.Equal(t, []byte("node-encrypted-user"), req.GetCredentialUsername())
	assert.Equal(t, []byte("node-encrypted-pass"), req.GetCredentialPassword())
}

func publishTelemetryAck(t *testing.T, stream *control.Stream, commandID string, result *telemetrypb.FleetNodeTelemetryResult) {
	t.Helper()
	payload, err := proto.Marshal(result)
	require.NoError(t, err)
	stream.PublishAck(&gatewaypb.ControlAck{
		CommandId: commandID,
		Succeeded: true,
		Code:      gatewaypb.AckCode_ACK_CODE_OK,
		Payload:   payload,
	})
}

func telemetryResult(deviceID string) *telemetrypb.FleetNodeTelemetryResult {
	return &telemetrypb.FleetNodeTelemetryResult{
		DeviceIdentifier: deviceID,
		Timestamp:        timestamppb.New(time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC)),
		FirmwareVersion:  "fw-1",
		DeviceStatus:     telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE,
		HealthStatus:     telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_HEALTHY_ACTIVE,
		HashrateHs:       ptrFloat64(100),
	}
}

func ptrFloat64(v float64) *float64 {
	return &v
}

func TestContainerClassSurvivesFleetNodeRouting(t *testing.T) {
	s := &Service{}
	route, err := s.remoteRouteFromRow(sqlc.GetFleetNodeTelemetryRouteByDeviceIdentifierRow{DeviceClass: 2})
	require.NoError(t, err)
	m := &RemoteFleetNodeMiner{route: route}
	require.Equal(t, commonpb.DeviceClass_DEVICE_CLASS_CONTAINER, m.telemetryRequest(t.Context()).DeviceClass)
}

func TestFleetNodeEquipmentTelemetryRoundTrip(t *testing.T) {
	now := time.Now().UTC()
	snapshot := &sdk.ContainerSnapshot{ObservedAt: now, Fans: []sdk.ContainerFan{{ComponentID: "fan", ObservedAt: now.Add(-time.Minute), SpeedPercent: new(0.0)}}, Controls: &sdk.ContainerControls{ObservedAt: now, Supported: new(true), Controls: []sdk.ContainerControl{{Name: "dry_cooler", Enabled: new(false)}, {Name: "coolant_pump"}}}}
	data, err := json.Marshal(modelsV2.DeviceMetrics{Container: snapshot})
	require.NoError(t, err)
	result := telemetryResult("ct1")
	result.DeviceMetricsJson = data
	result.Timestamp = timestamppb.New(now)
	wire, err := proto.Marshal(result)
	require.NoError(t, err)
	decoded := &telemetrypb.FleetNodeTelemetryResult{}
	require.NoError(t, proto.Unmarshal(wire, decoded))
	require.NoError(t, validateTelemetryResult(decoded))
	decodedMetrics, err := decodeTelemetryDeviceMetrics(decoded.GetDeviceMetricsJson())
	require.NoError(t, err)
	metrics := telemetryResultToDeviceMetrics(decoded, decodedMetrics, now)
	require.Equal(t, snapshot, metrics.Container)
	require.Equal(t, "ct1", metrics.DeviceIdentifier)
}

type poolClearDelegate struct {
	interfaces.Miner
	cleared bool
	err     error
}

func (d poolClearDelegate) VerifyPoolsCleared(context.Context) (bool, error) { return d.cleared, d.err }
func TestRemoteFleetNodeMinerForwardsPoolClearingObservation(t *testing.T) {
	for _, tc := range []poolClearDelegate{{cleared: true}, {}, {err: fleeterror.NewUnimplementedError("unsupported")}} {
		m := &RemoteFleetNodeMiner{delegate: tc}
		cleared, err := m.VerifyPoolsCleared(t.Context())
		require.Equal(t, tc.cleared, cleared)
		require.Equal(t, tc.err, err)
	}
	_, err := (&RemoteFleetNodeMiner{}).VerifyPoolsCleared(t.Context())
	require.True(t, fleeterror.IsUnimplementedError(err))
}
