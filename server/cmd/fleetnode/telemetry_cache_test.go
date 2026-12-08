package main

import (
	"context"
	"fmt"
	"net"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	telemetrypb "github.com/block/proto-fleet/server/generated/grpc/telemetry/v1"
	"github.com/block/proto-fleet/server/internal/domain/plugins"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

func TestTelemetryReusesDeviceAcrossPolls(t *testing.T) {
	impl := &cleanupTestDriver{}
	pool := newCleanupTestPool(t, 4)
	opened := make(chan sdk.DeviceOpenOptions, 2)
	driver := commandOpeningDriver{
		Driver: impl,
		open: func(ctx context.Context, id string, info sdk.DeviceInfo, secret sdk.SecretBundle, options sdk.DeviceOpenOptions) (sdk.NewDeviceResult, error) {
			opened <- options
			return impl.NewDevice(ctx, id, info, secret)
		},
	}
	fetcher := newHandleTestTelemetryFetcher(t, newHandleTestGRPCDriver(t, driver), pool)
	request := handleTestTelemetryRequest()
	request.SessionScope = make([]byte, 32)
	request.SessionScope[0] = 1
	for range 2 {
		result, err := fetcher.Fetch(t.Context(), request)
		require.NoError(t, err)
		requirePhysicalTelemetryIdentity(t, result)
	}
	require.Len(t, opened, 1)
	require.Equal(t, sdk.DeviceOpenOptions{Observe: true, SessionScope: request.SessionScope}, <-opened)
	require.EqualValues(t, 1, impl.created.Load(), "polls must reuse the authenticated SDK device")
	require.Zero(t, impl.closed.Load(), "a successful poll must keep the device alive")
	fetcher.clearCachedDevices()
	require.Eventually(t, func() bool { return impl.closed.Load() == 1 }, time.Second, time.Millisecond)
}

type telemetryTestSecrets struct{ nodeSecretProvider }

func (telemetryTestSecrets) SecretBundle(target *pb.MinerConnectionDescriptor) (sdk.SecretBundle, error) {
	return sdk.SecretBundle{Kind: sdk.UsernamePassword{Username: "user", Password: string(target.GetCredentialPassword())}}, nil
}

func TestTelemetryReplacesChangedDevice(t *testing.T) {
	for name, change := range map[string]func(*telemetrypb.FleetNodeTelemetryRequest){
		"address":            func(r *telemetrypb.FleetNodeTelemetryRequest) { r.IpAddress = "10.0.0.6" },
		"credentials":        func(r *telemetrypb.FleetNodeTelemetryRequest) { r.CredentialPassword = []byte("changed") },
		"new custody epoch":  func(r *telemetrypb.FleetNodeTelemetryRequest) { r.SessionScope = make([]byte, 32) },
		"alternate endpoint": func(r *telemetrypb.FleetNodeTelemetryRequest) { r.Endpoints[1].Host = "10.0.0.22" },
	} {
		t.Run(name, func(t *testing.T) {
			impl := &cleanupTestDriver{}
			fetcher := newHandleTestTelemetryFetcher(t, newHandleTestGRPCDriver(t, impl), newCleanupTestPool(t, 4))
			fetcher.minerSecrets = telemetryTestSecrets{}
			req := handleTestTelemetryRequest()
			req.Endpoints = []*commonpb.DeviceEndpoint{
				{Id: "a", DeviceKey: "opaque", Host: req.IpAddress, Port: 8080, UrlScheme: "http", RpcPort: 9095},
				{Id: "b", DeviceKey: "opaque", Host: "10.0.0.12", Port: 8080, UrlScheme: "http", RpcPort: 9095},
			}
			_, err := fetcher.Fetch(t.Context(), req)
			require.NoError(t, err)
			change(req)
			result, err := fetcher.Fetch(t.Context(), req)
			require.NoError(t, err)
			requirePhysicalTelemetryIdentity(t, result)
			require.EqualValues(t, 2, impl.created.Load())
			require.Eventually(t, func() bool { return impl.closed.Load() == 1 }, time.Second, time.Millisecond)
			fetcher.clearCachedDevices()
			require.Eventually(t, func() bool { return impl.closed.Load() == 2 }, time.Second, time.Millisecond)
		})
	}
}

func TestTelemetryReplacesChangedPlugin(t *testing.T) {
	first, second := &cleanupTestDriver{}, &cleanupTestDriver{}
	fetcher := newHandleTestTelemetryFetcher(t, newHandleTestGRPCDriver(t, first), newCleanupTestPool(t, 4))
	require.NoError(t, fetcher.manager.RegisterPluginForTest(&plugins.LoadedPlugin{
		Name: "other", Identifier: sdk.DriverIdentifier{DriverName: "other"},
		Driver: newHandleTestGRPCDriver(t, second), Caps: sdk.Capabilities{sdk.CapabilityRealtimeTelemetry: true},
	}))
	req := handleTestTelemetryRequest()
	_, err := fetcher.Fetch(t.Context(), req)
	require.NoError(t, err)
	// DriverName is not part of DeviceInfo: the credential/address key is unchanged.
	req.DriverName = "other"
	result, err := fetcher.Fetch(t.Context(), req)
	require.NoError(t, err)
	requirePhysicalTelemetryIdentity(t, result)
	require.EqualValues(t, 1, first.created.Load())
	require.EqualValues(t, 1, second.created.Load())
	require.Eventually(t, func() bool { return first.closed.Load() == 1 }, time.Second, time.Millisecond)
	fetcher.clearCachedDevices()
	require.Eventually(t, func() bool { return second.closed.Load() == 1 }, time.Second, time.Millisecond)
}

func TestTelemetryCacheExpiresWithoutPollingAndBoundsRetainedHandles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		impl := &cleanupTestDriver{}
		pool := newCleanupTestPool(t, maxOwnedDeviceHandles)
		fetcher := newHandleTestTelemetryFetcher(t, impl, pool)
		for i := range maxCachedTelemetryDevices + 1 {
			req := handleTestTelemetryRequest()
			req.DeviceIdentifier = fmt.Sprintf("dev-%d", i)
			_, err := fetcher.Fetch(t.Context(), req)
			require.NoError(t, err)
		}
		synctest.Wait()
		require.Len(t, pool.slots, maxCachedTelemetryDevices)
		require.EqualValues(t, 1, impl.closed.Load())
		// A full cache must leave the original active/cleanup allowance available,
		// including a slot for an operator command when other leases are retained.
		var retained []*deviceHandleLease
		for range 2*commandPoolSize - 1 {
			lease, err := pool.acquire()
			require.NoError(t, err)
			retained = append(retained, lease)
		}
		run := &RunCmd{driverGetter: fakeDriverGetter{d: impl}, minerSecrets: nodeSecretProvider{}, deviceHandles: pool}
		require.Equal(t, pb.AckCode_ACK_CODE_OK, runCleanupTestOperation(t, t.Context(), "command", run, fetcher))
		for _, lease := range retained {
			lease.release()
		}
		// Reuse must not extend the absolute lifetime.
		time.Sleep(telemetryDeviceTTL - 15*time.Second)
		created := impl.created.Load()
		_, err := fetcher.Fetch(t.Context(), handleTestTelemetryRequest())
		require.NoError(t, err)
		require.Equal(t, created, impl.created.Load())
		time.Sleep(16 * time.Second)
		synctest.Wait()
		require.Empty(t, pool.slots)
		require.Equal(t, impl.created.Load(), impl.closed.Load())
	})
}

type failingTelemetryDriver struct {
	cleanupTestDriver
	status         func(context.Context) error
	verifyOnCreate bool
}

func (d *failingTelemetryDriver) NewDevice(ctx context.Context, id string, _ sdk.DeviceInfo, _ sdk.SecretBundle) (sdk.NewDeviceResult, error) {
	if d.verifyOnCreate {
		if err := d.status(ctx); err != nil {
			return sdk.NewDeviceResult{}, fmt.Errorf("verify device communication: %w", err)
		}
	}
	d.created.Add(1)
	return sdk.NewDeviceResult{Device: &failingTelemetryDevice{
		cleanupTestDevice: cleanupTestDevice{id: id, owner: &d.cleanupTestDriver},
		status:            func(ctx context.Context) error { return d.status(ctx) },
	}}, nil
}

func TestTelemetryAckPreservesDialEvidenceAcrossHandleRecreation(t *testing.T) {
	for _, startOffline := range []bool{false, true} {
		t.Run(fmt.Sprintf("startOffline=%t", startOffline), func(t *testing.T) {
			offline := startOffline
			impl := &failingTelemetryDriver{verifyOnCreate: true, status: func(ctx context.Context) error {
				if !offline {
					return nil
				}
				err := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
				return sdk.WithDeviceDialFailure(ctx, err)
			}}
			fetcher := newHandleTestTelemetryFetcher(t, newHandleTestGRPCDriver(t, impl), newCleanupTestPool(t, 4))
			req := handleTestTelemetryRequest()
			if !startOffline {
				_, err := fetcher.Fetch(t.Context(), req)
				require.NoError(t, err)
				offline = true
			}
			for range 3 {
				cmd := &RunCmd{telemetry: fetcher}
				fake := &controlFakeGateway{}
				fake.queue(telemetryCmd(t, req))
				runControlLoopOnce(t, cmd, fake)
				acks := fake.acksCopy()
				require.Len(t, acks, 1)
				require.Equal(t, pb.AckCode_ACK_CODE_SCAN_FAILED, acks[0].GetCode())
				require.True(t, acks[0].GetMinerProbeFailed())
			}
			if !startOffline {
				require.EqualValues(t, 1, impl.created.Load())
				require.Eventually(t, func() bool { return impl.closed.Load() == 1 }, time.Second, time.Millisecond)
			}
		})
	}
}

type failingTelemetryDevice struct {
	cleanupTestDevice
	status func(context.Context) error
}

func (d *failingTelemetryDevice) Status(ctx context.Context) (sdk.DeviceMetrics, error) {
	if err := d.status(ctx); err != nil {
		return sdk.DeviceMetrics{}, err
	}
	return d.cleanupTestDevice.Status(ctx)
}

func TestTelemetryEvictsFailedAndAbandonedDevices(t *testing.T) {
	for _, mode := range []string{"auth failure", "canceled", "abandoned"} {
		t.Run(mode, func(t *testing.T) {
			impl := &failingTelemetryDriver{status: func(context.Context) error { return nil }}
			fetcher := newHandleTestTelemetryFetcher(t, impl, newCleanupTestPool(t, 4))
			_, err := fetcher.Fetch(t.Context(), handleTestTelemetryRequest())
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			impl.status = func(context.Context) error {
				switch mode {
				case "auth failure":
					return grpcstatus.Error(codes.Unauthenticated, "expired credentials")
				case "canceled":
					cancel()
				case "abandoned":
					require.True(t, fetcher.AbandonTelemetryFetch("dev-1"))
					_, duplicateErr := fetcher.Fetch(t.Context(), handleTestTelemetryRequest())
					require.ErrorContains(t, duplicateErr, "telemetry already in progress")
				}
				return nil
			}
			_, _ = fetcher.Fetch(ctx, handleTestTelemetryRequest())
			require.Eventually(t, func() bool { return impl.closed.Load() == 1 }, time.Second, time.Millisecond)
			impl.status = func(context.Context) error { return nil }
			_, err = fetcher.Fetch(t.Context(), handleTestTelemetryRequest())
			require.NoError(t, err)
			require.EqualValues(t, 2, impl.created.Load())
			fetcher.clearCachedDevices()
			require.Eventually(t, func() bool { return impl.closed.Load() == 2 }, time.Second, time.Millisecond)
		})
	}
}

func TestTelemetryFingerprintIncludesRPCEndpoint(t *testing.T) {
	info := sdk.DeviceInfo{Host: "10.0.0.2", Port: 8080, URLScheme: "http", RPCPort: 9095}
	first, err := telemetryClientFingerprint(info, sdk.SecretBundle{}, nil)
	require.NoError(t, err)
	info.RPCPort = 9443
	second, err := telemetryClientFingerprint(info, sdk.SecretBundle{}, nil)
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	info.RPCTLS = true
	third, err := telemetryClientFingerprint(info, sdk.SecretBundle{}, nil)
	require.NoError(t, err)
	require.NotEqual(t, second, third)
}
