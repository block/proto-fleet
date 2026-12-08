package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	telemetrypb "github.com/block/proto-fleet/server/generated/grpc/telemetry/v1"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

func telemetryCmd(t *testing.T, req *telemetrypb.FleetNodeTelemetryRequest) []byte {
	t.Helper()
	return mustMarshal(t, &pb.AgentCommand{Command: &pb.AgentCommand_Telemetry{Telemetry: req}})
}

type stubTelemetryFetcher struct {
	result *telemetrypb.FleetNodeTelemetryResult
	err    error
	seen   *telemetrypb.FleetNodeTelemetryRequest
	scope  []byte
}

func (s *stubTelemetryFetcher) Fetch(_ context.Context, req *telemetrypb.FleetNodeTelemetryRequest, scope []byte) (*telemetrypb.FleetNodeTelemetryResult, error) {
	s.seen = req
	s.scope = scope
	if s.err != nil {
		return nil, s.err
	}
	return s.result, nil
}

type waitingTelemetryFetcher struct{}

func (waitingTelemetryFetcher) Fetch(ctx context.Context, _ *telemetrypb.FleetNodeTelemetryRequest, _ []byte) (*telemetrypb.FleetNodeTelemetryResult, error) {
	<-ctx.Done()
	return nil, fmt.Errorf("wait for telemetry timeout: %w", ctx.Err())
}

type stuckTelemetryFetcher struct {
	started   chan struct{}
	release   chan struct{}
	abandoned chan string
}

func (f *stuckTelemetryFetcher) Fetch(_ context.Context, _ *telemetrypb.FleetNodeTelemetryRequest, _ []byte) (*telemetrypb.FleetNodeTelemetryResult, error) {
	close(f.started)
	<-f.release
	return nil, errors.New("released stuck telemetry fetch")
}

func (f *stuckTelemetryFetcher) AbandonTelemetryFetch(deviceIdentifier string) bool {
	if f.abandoned != nil {
		f.abandoned <- deviceIdentifier
	}
	return true
}

type delayedTelemetryFetcher struct {
	delay  time.Duration
	result *telemetrypb.FleetNodeTelemetryResult
}

func (f delayedTelemetryFetcher) Fetch(ctx context.Context, _ *telemetrypb.FleetNodeTelemetryRequest, _ []byte) (*telemetrypb.FleetNodeTelemetryResult, error) {
	timer := time.NewTimer(f.delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return f.result, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for delayed telemetry: %w", ctx.Err())
	}
}

func TestControlLoop_TelemetryAckCarriesPayload(t *testing.T) {
	fetcher := &stubTelemetryFetcher{result: &telemetrypb.FleetNodeTelemetryResult{
		DeviceIdentifier: "node-device",
		Timestamp:        timestamppb.New(time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC)),
		FirmwareVersion:  "fw-1",
		DeviceStatus:     telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE,
		HashrateHs:       ptrFloat64(42),
	}}
	cmd := &RunCmd{telemetry: fetcher}
	fake := &controlFakeGateway{}
	scope := make([]byte, 32)
	scope[0] = 1
	fake.queue(mustMarshal(t, &pb.AgentCommand{
		SessionScope: scope,
		Command:      &pb.AgentCommand_Telemetry{Telemetry: validTelemetryRequest()},
	}))

	runControlLoopOnce(t, cmd, fake)

	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.True(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, acks[0].GetCode())
	require.NotEmpty(t, acks[0].GetPayload())
	got := &telemetrypb.FleetNodeTelemetryResult{}
	require.NoError(t, proto.Unmarshal(acks[0].GetPayload(), got))
	assert.Equal(t, "node-device", got.GetDeviceIdentifier())
	assert.Equal(t, 42.0, got.GetHashrateHs())
	assert.Equal(t, "node-device", fetcher.seen.GetDeviceIdentifier())
	assert.Equal(t, scope, fetcher.scope)
}

func TestDecodeAgentCommandRejectsInvalidSessionScope(t *testing.T) {
	payload := mustMarshal(t, &pb.AgentCommand{
		SessionScope: []byte{1},
		Command:      &pb.AgentCommand_Telemetry{Telemetry: validTelemetryRequest()},
	})
	env, err := decodeAgentCommand(payload)
	require.ErrorContains(t, err, "session_scope")
	ack := &captureAcker{}
	(&RunCmd{}).handleCommand(t.Context(), nil, ack, &pb.ControlCommand{CommandId: "command", Payload: payload}, env, err, discardLogger(t))
	require.Equal(t, sdk.WriteNotDispatched, ack.only(t).GetWriteOutcome().GetOutcome())

	_, err = decodeAgentCommand(mustMarshal(t, &pb.AgentCommand{
		SessionScope: make([]byte, 32),
		Command:      &pb.AgentCommand_Discover{},
	}))
	require.ErrorContains(t, err, "session_scope requires a miner command or telemetry request")
}

func TestControlLoop_TelemetryAgentIncapableWithoutFetcher(t *testing.T) {
	cmd := &RunCmd{}
	fake := &controlFakeGateway{}
	fake.queue(telemetryCmd(t, validTelemetryRequest()))

	runControlLoopOnce(t, cmd, fake)

	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.False(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_AGENT_INCAPABLE, acks[0].GetCode())
}

func TestControlLoop_TelemetryUsesShortCommandTimeout(t *testing.T) {
	oldTelemetryTimeout := telemetryCommandTimeout
	oldCommandTimeout := commandTimeout
	telemetryCommandTimeout = 10 * time.Millisecond
	commandTimeout = time.Second
	t.Cleanup(func() {
		telemetryCommandTimeout = oldTelemetryTimeout
		commandTimeout = oldCommandTimeout
	})

	cmd := &RunCmd{telemetry: waitingTelemetryFetcher{}}
	fake := &controlFakeGateway{}
	fake.queue(telemetryCmd(t, validTelemetryRequest()))

	start := time.Now()
	runControlLoopOnce(t, cmd, fake)

	require.Less(t, time.Since(start), 500*time.Millisecond)
	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.False(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_INTERNAL, acks[0].GetCode())
}

func TestControlLoop_TelemetrySupervisorReturnsAckForStuckFetcher(t *testing.T) {
	oldTelemetryTimeout := telemetryCommandTimeout
	oldSupervisorGrace := telemetrySupervisorGrace
	telemetryCommandTimeout = 20 * time.Millisecond
	telemetrySupervisorGrace = 10 * time.Millisecond
	t.Cleanup(func() {
		telemetryCommandTimeout = oldTelemetryTimeout
		telemetrySupervisorGrace = oldSupervisorGrace
	})

	fetcher := &stuckTelemetryFetcher{
		started:   make(chan struct{}),
		release:   make(chan struct{}),
		abandoned: make(chan string, 1),
	}
	t.Cleanup(func() { close(fetcher.release) })
	cmd := &RunCmd{telemetry: fetcher}
	fake := &controlFakeGateway{}
	fake.queue(telemetryCmd(t, validTelemetryRequest()))

	start := time.Now()
	runControlLoopOnce(t, cmd, fake)

	require.Less(t, time.Since(start), 500*time.Millisecond)
	select {
	case <-fetcher.started:
	default:
		t.Fatal("telemetry fetch did not start")
	}
	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.False(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_SCAN_FAILED, acks[0].GetCode())
	assert.Contains(t, acks[0].GetErrorMessage(), "supervisor budget exceeded")
	assert.Equal(t, "node-device", <-fetcher.abandoned)
}

func TestControlLoop_TelemetryUsesRequestTimeout(t *testing.T) {
	oldTelemetryTimeout := telemetryCommandTimeout
	telemetryCommandTimeout = time.Second
	t.Cleanup(func() { telemetryCommandTimeout = oldTelemetryTimeout })

	cmd := &RunCmd{telemetry: waitingTelemetryFetcher{}}
	fake := &controlFakeGateway{}
	req := validTelemetryRequest()
	req.Timeout = durationpb.New(10 * time.Millisecond)
	fake.queue(telemetryCmd(t, req))

	start := time.Now()
	runControlLoopOnce(t, cmd, fake)

	require.Less(t, time.Since(start), 500*time.Millisecond)
	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.False(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_INTERNAL, acks[0].GetCode())
}

func TestControlLoop_TelemetryReturnsAckNearNodeTimeout(t *testing.T) {
	oldTelemetryTimeout := telemetryCommandTimeout
	telemetryCommandTimeout = 50 * time.Millisecond
	t.Cleanup(func() { telemetryCommandTimeout = oldTelemetryTimeout })

	cmd := &RunCmd{telemetry: delayedTelemetryFetcher{
		delay: 40 * time.Millisecond,
		result: &telemetrypb.FleetNodeTelemetryResult{
			DeviceIdentifier: "node-device",
			Timestamp:        timestamppb.New(time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC)),
			DeviceStatus:     telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE,
		},
	}}
	fake := &controlFakeGateway{}
	fake.queue(telemetryCmd(t, validTelemetryRequest()))

	runControlLoopOnce(t, cmd, fake)

	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.True(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_OK, acks[0].GetCode())
	assert.NotEmpty(t, acks[0].GetPayload())
}

func ptrFloat64(v float64) *float64 {
	return &v
}

func TestControlLoop_TelemetryValidationError(t *testing.T) {
	cmd := &RunCmd{telemetry: &stubTelemetryFetcher{}}
	fake := &controlFakeGateway{}
	req := validTelemetryRequest()
	req.Port = "0"
	fake.queue(telemetryCmd(t, req))

	runControlLoopOnce(t, cmd, fake)

	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.False(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_BAD_REQUEST, acks[0].GetCode())
}

func TestControlLoop_TelemetryFetcherCommandError(t *testing.T) {
	cmd := &RunCmd{telemetry: &stubTelemetryFetcher{err: cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "auth failed")}}
	fake := &controlFakeGateway{}
	fake.queue(telemetryCmd(t, validTelemetryRequest()))

	runControlLoopOnce(t, cmd, fake)

	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.False(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_BAD_REQUEST, acks[0].GetCode())
	assert.Contains(t, acks[0].GetErrorMessage(), "auth failed")
}

func TestControlLoop_TelemetryAckCarriesOnlyConfirmedProbeFailure(t *testing.T) {
	for _, test := range []struct {
		name  string
		probe bool
	}{
		{name: "miner connection refused", probe: true},
		{name: "plugin transport unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var err error = grpcstatus.Error(codes.Unavailable, "connection refused")
			if test.probe {
				err = sdk.WithDeviceProbeFailure(err)
			}
			cmd := &RunCmd{telemetry: &stubTelemetryFetcher{err: telemetryCommandError("fetch telemetry", err)}}
			fake := &controlFakeGateway{}
			fake.queue(telemetryCmd(t, validTelemetryRequest()))
			runControlLoopOnce(t, cmd, fake)

			acks := fake.acksCopy()
			require.Len(t, acks, 1)
			wire, err := proto.Marshal(acks[0])
			require.NoError(t, err)
			var ack pb.ControlAck
			require.NoError(t, proto.Unmarshal(wire, &ack))
			require.False(t, ack.GetSucceeded())
			require.Equal(t, pb.AckCode_ACK_CODE_SCAN_FAILED, ack.GetCode())
			require.Equal(t, test.probe, ack.GetMinerProbeFailed())
		})
	}
}

func TestControlLoop_TelemetryFetcherAuthError(t *testing.T) {
	cmd := &RunCmd{telemetry: &stubTelemetryFetcher{err: cmdErr(pb.AckCode_ACK_CODE_UNAUTHENTICATED, "auth failed")}}
	fake := &controlFakeGateway{}
	fake.queue(telemetryCmd(t, validTelemetryRequest()))

	runControlLoopOnce(t, cmd, fake)

	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.False(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_UNAUTHENTICATED, acks[0].GetCode())
	assert.Contains(t, acks[0].GetErrorMessage(), "auth failed")
}

func TestControlLoop_TelemetryFetcherGenericError(t *testing.T) {
	cmd := &RunCmd{telemetry: &stubTelemetryFetcher{err: errors.New("plugin exploded")}}
	fake := &controlFakeGateway{}
	fake.queue(telemetryCmd(t, validTelemetryRequest()))

	runControlLoopOnce(t, cmd, fake)

	acks := fake.acksCopy()
	require.Len(t, acks, 1)
	assert.False(t, acks[0].GetSucceeded())
	assert.Equal(t, pb.AckCode_ACK_CODE_INTERNAL, acks[0].GetCode())
}

func TestTelemetryDialTargetRejectsPublicAddress(t *testing.T) {
	req := validTelemetryRequest()
	req.IpAddress = "8.8.8.8"

	err := validateDialTarget(telemetryDialTarget(req))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a private or loopback address")
}

func TestTelemetryDialTargetRejectsUnsupportedScheme(t *testing.T) {
	req := validTelemetryRequest()
	req.UrlScheme = "ftp"

	err := validateDialTarget(telemetryDialTarget(req))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported url_scheme")
}

func TestTelemetryDialTargetCarriesEncryptedCredentials(t *testing.T) {
	req := validTelemetryRequest()
	req.CredentialUsername = []byte("node-encrypted-user")
	req.CredentialPassword = []byte("node-encrypted-pass")

	target := telemetryDialTarget(req)

	assert.Equal(t, []byte("node-encrypted-user"), target.GetCredentialUsername())
	assert.Equal(t, []byte("node-encrypted-pass"), target.GetCredentialPassword())
}

func TestTelemetryResultFromV2CarriesWarningHealthSeparatelyFromStatus(t *testing.T) {
	result, err := telemetryResultFromV2("node-device", modelsV2.DeviceMetrics{
		Timestamp: time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC),
		Health:    modelsV2.HealthWarning,
	}, telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE)
	require.NoError(t, err)

	assert.Equal(t, telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE, result.GetDeviceStatus())
	assert.Equal(t, telemetrypb.DeviceHealthStatus_DEVICE_HEALTH_STATUS_WARNING, result.GetHealthStatus())
}

func TestTelemetryResultFromV2TruncatesFirmwareVersion(t *testing.T) {
	result, err := telemetryResultFromV2("node-device", modelsV2.DeviceMetrics{
		Timestamp:       time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC),
		Health:          modelsV2.HealthHealthyActive,
		FirmwareVersion: strings.Repeat("v", maxTelemetryFirmwareVersionBytes+1),
	}, telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE)
	require.NoError(t, err)

	assert.Len(t, result.GetFirmwareVersion(), maxTelemetryFirmwareVersionBytes)
}

func TestTelemetryResultFromV2CarriesComponentMetricsPayload(t *testing.T) {
	result, err := telemetryResultFromV2("node-device", modelsV2.DeviceMetrics{
		DeviceIdentifier: "node-device",
		Timestamp:        time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC),
		Health:           modelsV2.HealthHealthyActive,
		HashBoards: []modelsV2.HashBoardMetrics{{
			ComponentInfo: modelsV2.ComponentInfo{Index: 0, Name: "board-0"},
			TempC:         &modelsV2.MetricValue{Value: 72, Kind: modelsV2.MetricKindGauge},
			ASICs: []modelsV2.ASICMetrics{{
				ComponentInfo: modelsV2.ComponentInfo{Index: 1, Name: "asic-1"},
				TempC:         &modelsV2.MetricValue{Value: 80, Kind: modelsV2.MetricKindGauge},
			}},
		}},
	}, telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE)

	require.NoError(t, err)
	require.NotEmpty(t, result.GetDeviceMetricsJson())
	var decoded modelsV2.DeviceMetrics
	require.NoError(t, json.Unmarshal(result.GetDeviceMetricsJson(), &decoded))
	require.Len(t, decoded.HashBoards, 1)
	require.Len(t, decoded.HashBoards[0].ASICs, 1)
	assert.Equal(t, 80.0, decoded.HashBoards[0].ASICs[0].TempC.Value)
}

func TestTelemetryDeviceMetricsPayloadLimit(t *testing.T) {
	const limit = 8*1024*1024 - 64*1024
	for _, size := range []int{limit, limit + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			reason := ""
			metrics := modelsV2.DeviceMetrics{Timestamp: time.Now().UTC(), HealthReason: &reason, Container: &sdk.ContainerSnapshot{}}
			emptyJSON, err := json.Marshal(metrics)
			require.NoError(t, err)
			reason = strings.Repeat("x", size-len(emptyJSON))
			metricsJSON, err := json.Marshal(metrics)
			require.NoError(t, err)
			require.Len(t, metricsJSON, size)
			result, err := telemetryResultFromV2("node-device", metrics, telemetrypb.DeviceStatus_DEVICE_STATUS_ONLINE)
			if size > limit {
				require.ErrorContains(t, err, "device metrics payload is")
			} else {
				require.NoError(t, err)
				require.NoError(t, protovalidate.Validate(result))
				require.LessOrEqual(t, proto.Size(result), maxAckPayloadBytes)
			}
			// Exercise the receiver's generated validation independently of the encoder.
			wireResult := &telemetrypb.FleetNodeTelemetryResult{
				DeviceIdentifier: strings.Repeat("n", 255), Timestamp: timestamppb.New(metrics.Timestamp),
				FirmwareVersion: strings.Repeat("v", 255), HealthReason: strings.Repeat("h", 4096),
				ErrorMessage: strings.Repeat("e", 4096), DeviceMetricsJson: metricsJSON,
			}
			if size > limit {
				require.Error(t, protovalidate.Validate(wireResult))
			} else {
				require.NoError(t, protovalidate.Validate(wireResult))
				require.LessOrEqual(t, proto.Size(wireResult), maxAckPayloadBytes)
			}
		})
	}
}

func TestPluginTelemetryFetcherAcquireTelemetrySlotRejectsDuplicate(t *testing.T) {
	fetcher := &pluginTelemetryFetcher{}
	slot, err := fetcher.acquireTelemetrySlot("node-device")
	require.NoError(t, err)

	_, err = fetcher.acquireTelemetrySlot("node-device")

	require.Error(t, err)
	var ce *commandError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, pb.AckCode_ACK_CODE_BUSY, ce.code)
	slot.releaseWorker()
	retry, err := fetcher.acquireTelemetrySlot("node-device")
	require.NoError(t, err)
	retry.releaseWorker()
}

func TestPluginTelemetryFetcherAbandonKeepsDeviceSlotUntilWorkerReturns(t *testing.T) {
	fetcher := &pluginTelemetryFetcher{}
	slot, err := fetcher.acquireTelemetrySlot("node-device")
	require.NoError(t, err)

	assert.True(t, fetcher.AbandonTelemetryFetch("node-device"))
	_, err = fetcher.acquireTelemetrySlot("node-device")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "telemetry already in progress")

	slot.releaseWorker()
	retry, err := fetcher.acquireTelemetrySlot("node-device")
	require.NoError(t, err)

	retry.releaseWorker()
}

func TestPluginTelemetryFetcherAbandonedWorkersAreBounded(t *testing.T) {
	fetcher := &pluginTelemetryFetcher{}
	var slots []*telemetrySlot
	for i := range commandPoolSize {
		deviceIdentifier := fmt.Sprintf("node-device-%d", i)
		slot, err := fetcher.acquireTelemetrySlot(deviceIdentifier)
		require.NoError(t, err)
		slots = append(slots, slot)
		assert.True(t, fetcher.AbandonTelemetryFetch(deviceIdentifier))
	}

	_, err := fetcher.acquireTelemetrySlot("extra-device")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "telemetry worker capacity exhausted")
	slots[0].releaseWorker()
	slot, err := fetcher.acquireTelemetrySlot("extra-device")
	require.NoError(t, err)
	slot.releaseWorker()
	for _, abandoned := range slots[1:] {
		abandoned.releaseWorker()
	}
}

type blockingTelemetryCloser struct {
	started chan struct{}
	release chan struct{}
}

func (c blockingTelemetryCloser) Close(ctx context.Context) error {
	close(c.started)
	select {
	case <-c.release:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("close telemetry device: %w", ctx.Err())
	}
}

func TestTelemetryDeviceHandleCleanupDoesNotBlock(t *testing.T) {
	pool := newDeviceHandlePool(t.Context(), 1)
	t.Cleanup(pool.shutdown)
	lease, err := pool.acquire()
	require.NoError(t, err)
	closer := blockingTelemetryCloser{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	t.Cleanup(func() { close(closer.release) })

	start := time.Now()
	lease.close(closer)

	require.Less(t, time.Since(start), 50*time.Millisecond)
	select {
	case <-closer.started:
	case <-time.After(time.Second):
		t.Fatal("close did not start")
	}
}

func TestTelemetryDeviceHandleCapacityStaysReservedDuringCleanup(t *testing.T) {
	pool := newDeviceHandlePool(t.Context(), 1)
	t.Cleanup(pool.shutdown)
	lease, err := pool.acquire()
	require.NoError(t, err)
	closer := blockingTelemetryCloser{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	t.Cleanup(func() { close(closer.release) })
	lease.close(closer)

	_, err = pool.acquire()

	require.Error(t, err)
	var ce *commandError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, pb.AckCode_ACK_CODE_BUSY, ce.code)
}

func TestValidateTelemetryMetricsIdentity(t *testing.T) {
	t.Run("allows registration identifier", func(t *testing.T) {
		err := validateTelemetryMetricsIdentity("node-device", "telemetry-handle", modelsV2.DeviceMetrics{DeviceIdentifier: "telemetry-handle"})
		require.NoError(t, err)
	})

	t.Run("allows matching identifier", func(t *testing.T) {
		err := validateTelemetryMetricsIdentity("node-device", "telemetry-handle", modelsV2.DeviceMetrics{DeviceIdentifier: "node-device"})
		require.NoError(t, err)
	})

	t.Run("allows empty plugin identifier", func(t *testing.T) {
		err := validateTelemetryMetricsIdentity("node-device", "telemetry-handle", modelsV2.DeviceMetrics{})
		require.NoError(t, err)
	})

	t.Run("rejects mismatched identifier", func(t *testing.T) {
		err := validateTelemetryMetricsIdentity("node-device", "telemetry-handle", modelsV2.DeviceMetrics{DeviceIdentifier: "other-device"})

		require.Error(t, err)
		var ce *commandError
		require.True(t, errors.As(err, &ce))
		assert.Equal(t, pb.AckCode_ACK_CODE_SCAN_FAILED, ce.code)
		assert.Contains(t, err.Error(), "device_identifier mismatch")
	})
}

func TestTelemetryErrorClassificationRedactsSecrets(t *testing.T) {
	code, msg := classifyTelemetryError("fetch telemetry", errors.New("bearer token abc123 failed"), "abc123")

	assert.Equal(t, pb.AckCode_ACK_CODE_INTERNAL, code)
	assert.NotContains(t, msg, "abc123")
	assert.Contains(t, msg, "[REDACTED]")
}

func TestClassifyTelemetryError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want pb.AckCode
	}{
		{
			name: "auth failure",
			err:  sdk.NewErrorAuthenticationFailed("node-device"),
			want: pb.AckCode_ACK_CODE_UNAUTHENTICATED,
		},
		{
			name: "default password lockout",
			err:  grpcstatus.Error(codes.PermissionDenied, "default password must be changed"),
			want: pb.AckCode_ACK_CODE_FORBIDDEN,
		},
		{
			name: "sdk unavailable",
			err:  sdk.NewErrorDeviceUnavailable("node-device"),
			want: pb.AckCode_ACK_CODE_SCAN_FAILED,
		},
		{
			name: "grpc deadline exceeded",
			err:  grpcstatus.Error(codes.DeadlineExceeded, "timed out"),
			want: pb.AckCode_ACK_CODE_SCAN_FAILED,
		},
		{
			name: "generic connection refused",
			err:  errors.New("dial tcp 10.0.0.5:80: connection refused"),
			want: pb.AckCode_ACK_CODE_SCAN_FAILED,
		},
		{
			name: "grpc unknown connection refused",
			err:  grpcstatus.Error(codes.Unknown, "failed to connect: connection refused"),
			want: pb.AckCode_ACK_CODE_SCAN_FAILED,
		},
		{
			name: "generic failure",
			err:  errors.New("plugin exploded"),
			want: pb.AckCode_ACK_CODE_INTERNAL,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, msg := classifyTelemetryError("fetch telemetry", tc.err)

			assert.Equal(t, tc.want, code)
			assert.Contains(t, msg, "fetch telemetry")
		})
	}
}

func validTelemetryRequest() *telemetrypb.FleetNodeTelemetryRequest {
	return &telemetrypb.FleetNodeTelemetryRequest{
		DeviceIdentifier: "node-device",
		IpAddress:        "10.0.0.5",
		Port:             "80",
		UrlScheme:        "http",
		DriverName:       "antminer",
	}
}
