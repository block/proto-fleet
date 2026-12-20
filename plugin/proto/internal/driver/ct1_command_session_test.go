package driver

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

const commandClusterID = "7900e1a3-5be9-4a6b-b640-eaf3d959333b"

type ct1CommandListener struct {
	net.Listener
	accepted atomic.Int32
}

func (l *ct1CommandListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, fmt.Errorf("accept fixture connection: %w", err)
	}
	l.accepted.Add(1)
	return conn, nil
}

type commandController struct {
	mdk.UnimplementedSystemServiceServer
	mdk.UnimplementedPowerServiceServer
	mdk.UnimplementedHashboardServiceServer
	endpoint      sdk.DeviceEndpoint
	listener      *ct1CommandListener
	primary       atomic.Bool
	wrongIdentity atomic.Bool
	writes        atomic.Int32
	onMap         func(context.Context) error
}

func startCommandController(t *testing.T, id string, onMap func(context.Context) error, options ...grpc.ServerOption) *commandController {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := sdk.ParsePort(portText)
	require.NoError(t, err)
	fixture := &commandController{
		endpoint: sdk.DeviceEndpoint{ID: id, DeviceKey: "ct1:" + commandClusterID, Host: host, Port: 8080, URLScheme: "http", RPCPort: port},
		listener: &ct1CommandListener{Listener: listener},
		onMap:    onMap,
	}
	server := grpc.NewServer(options...)
	mdk.RegisterSystemServiceServer(server, fixture)
	mdk.RegisterPowerServiceServer(server, fixture)
	if onMap != nil {
		mdk.RegisterHashboardServiceServer(server, fixture)
	}
	go func() { _ = server.Serve(fixture.listener) }()
	t.Cleanup(server.Stop)
	return fixture
}

func (c *commandController) GetHAStatus(context.Context, *mdk.GetHAStatusRequest) (*mdk.GetHAStatusResponse, error) {
	clusterID := commandClusterID
	if c.wrongIdentity.Load() {
		clusterID = "c65ead9b-bb17-4c07-8e71-ea7b7fc2acf4"
	}
	return &mdk.GetHAStatusResponse{Status: &mdk.HAStatus{
		Enabled: true, ReportingServerId: c.endpoint.ID, ClusterId: clusterID,
		IdentityState: mdk.HAIdentityState_HA_IDENTITY_STATE_CONFIRMED,
	}}, nil
}

func (c *commandController) GetSystemStatus(context.Context, *mdk.GetSystemStatusRequest) (*mdk.GetSystemStatusResponse, error) {
	primary := c.primary.Load()
	role := mdk.HARole_HA_ROLE_STANDBY
	if primary {
		role = mdk.HARole_HA_ROLE_PRIMARY
	}
	return &mdk.GetSystemStatusResponse{Status: &mdk.SystemStatus{
		ServerId: c.endpoint.ID, HaRole: role, ContainerWritePrimary: primary, DatabaseConnected: true,
		HaRecovery: &mdk.HARecoveryStatus{State: mdk.HARecoveryState_HA_RECOVERY_STATE_STEADY},
	}}, nil
}

func (c *commandController) GetContainerMap(ctx context.Context, _ *mdk.GetContainerMapRequest) (*mdk.GetContainerMapResponse, error) {
	return nil, c.onMap(ctx)
}

func (c *commandController) GetContainerControls(context.Context, *mdk.GetContainerControlsRequest) (*mdk.GetContainerControlsResponse, error) {
	return &mdk.GetContainerControlsResponse{MainCircuitBreakerSupported: new(true), MainCircuitBreakerClosed: new(false)}, nil
}

func (c *commandController) SetMainCircuitBreakerState(_ context.Context, req *mdk.SetMainCircuitBreakerStateRequest) (*mdk.SetMainCircuitBreakerStateResponse, error) {
	c.writes.Add(1)
	return &mdk.SetMainCircuitBreakerStateResponse{Closed: req.Closed}, nil
}

func openCT1CommandHandles(t *testing.T, a, b *commandController) (sdk.Device, sdk.Device) {
	t.Helper()
	driver, err := New(0)
	require.NoError(t, err)
	ctx := t.Context()
	info := sdk.DeviceInfo{
		DeviceClass: sdk.DeviceClassContainer, SerialNumber: a.endpoint.ID,
		Host: a.endpoint.Host, Port: a.endpoint.Port, URLScheme: a.endpoint.URLScheme, RPCPort: a.endpoint.RPCPort,
		Endpoints: []sdk.DeviceEndpoint{a.endpoint, b.endpoint},
	}
	scope := make([]byte, 32)
	telemetry, err := driver.OpenDevice(ctx, "telemetry", info, sdk.SecretBundle{}, sdk.DeviceOpenOptions{Observe: true, SessionScope: scope})
	require.NoError(t, err)
	command, err := driver.OpenDevice(ctx, "command", info, sdk.SecretBundle{}, sdk.DeviceOpenOptions{SessionScope: scope})
	require.NoError(t, err)
	return telemetry.Device, command.Device
}

func TestOpenCT1SharesConnectionsAndChecksLiveAuthority(t *testing.T) {
	a, b := startCommandController(t, "a", nil), startCommandController(t, "b", nil)
	a.primary.Store(true)
	telemetry, command := openCT1CommandHandles(t, a, b)
	ctx := t.Context()
	_, _, err := telemetry.DescribeDevice(ctx)
	require.NoError(t, err)
	require.NoError(t, telemetry.Close(ctx))

	controller, ok := command.(sdk.DeviceContainerController)
	require.True(t, ok)
	request := sdk.ContainerControlRequest{Name: "main_circuit_breaker", Enabled: new(true)}
	b.primary.Store(true)
	require.ErrorContains(t, controller.SetContainerControl(ctx, request), "both CT1 controllers report write authority")
	require.Zero(t, a.writes.Load())
	require.Zero(t, b.writes.Load())
	a.primary.Store(false)
	require.NoError(t, controller.SetContainerControl(ctx, request))
	require.Zero(t, a.writes.Load())
	require.EqualValues(t, 1, b.writes.Load())
	b.wrongIdentity.Store(true)
	require.Error(t, controller.SetContainerControl(ctx, request))
	require.Zero(t, a.writes.Load())
	require.EqualValues(t, 1, b.writes.Load(), "a different cluster must receive no write")
	require.NoError(t, command.Close(ctx))

	for _, fixture := range []*commandController{a, b} {
		require.EqualValues(t, 1, fixture.listener.accepted.Load(), "two handles share one connection per member")
	}
}

func TestOpenCT1SharedConnectionAllowsIndependentPolls(t *testing.T) {
	started := make(chan struct{}, 2)
	a := startCommandController(t, "a", func(ctx context.Context) error {
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	})
	b := startCommandController(t, "b", nil)
	a.primary.Store(true)
	telemetry, command := openCT1CommandHandles(t, a, b)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{}, 2)
	for _, handle := range []sdk.Device{telemetry, command} {
		go func() {
			_, _ = handle.Status(ctx)
			done <- struct{}{}
		}()
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("poll could not reach the shared connection while another handle was polling")
		}
	}
	cancel()
	<-done
	<-done
	require.NoError(t, telemetry.Close(t.Context()))
	require.NoError(t, command.Close(t.Context()))
	require.EqualValues(t, 1, a.listener.accepted.Load())
}

func TestOpenCT1IsolatesConnectionsByBinding(t *testing.T) {
	type observedController struct {
		*commandController
		mu      sync.Mutex
		headers [][]string
	}
	start := func(id string) *observedController {
		fixture := &observedController{}
		fixture.commandController = startCommandController(t, id, nil, grpc.UnaryInterceptor(
			func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
				fixture.mu.Lock()
				fixture.headers = append(fixture.headers, metadata.ValueFromIncomingContext(ctx, "authorization"))
				fixture.mu.Unlock()
				return handler(ctx, req)
			},
		))
		return fixture
	}
	a, b, replacement := start("a"), start("b"), start("b")
	a.primary.Store(true)

	d, err := New(0)
	require.NoError(t, err)
	info := sdk.DeviceInfo{
		DeviceClass: sdk.DeviceClassContainer, SerialNumber: a.endpoint.ID,
		Host: a.endpoint.Host, Port: a.endpoint.Port, URLScheme: a.endpoint.URLScheme, RPCPort: a.endpoint.RPCPort,
		Endpoints: []sdk.DeviceEndpoint{a.endpoint, b.endpoint},
	}
	moved := info
	moved.Endpoints = []sdk.DeviceEndpoint{a.endpoint, replacement.endpoint}

	for _, step := range []struct {
		name       string
		info       sdk.DeviceInfo
		scope      byte
		token      string
		opened     [3]int32
		activePeer *observedController
	}{
		{"first", info, 1, "initial-fixture-token", [3]int32{1, 1, 0}, b},
		{"same binding", info, 1, "initial-fixture-token", [3]int32{1, 1, 0}, b},
		{"different scope", info, 2, "initial-fixture-token", [3]int32{2, 2, 0}, b},
		{"rotated token", info, 2, "rotated-fixture-token", [3]int32{3, 3, 0}, b},
		{"changed peer address", moved, 2, "rotated-fixture-token", [3]int32{4, 3, 1}, replacement},
		{"original binding", info, 1, "initial-fixture-token", [3]int32{4, 3, 1}, b},
	} {
		t.Run(step.name, func(t *testing.T) {
			scope := [32]byte{step.scope}
			secret := sdk.SecretBundle{Kind: sdk.UsernamePassword{Password: step.token}}
			result, err := d.OpenDevice(t.Context(), step.name, step.info, secret, sdk.DeviceOpenOptions{SessionScope: scope[:]})
			require.NoError(t, err)
			_, _, err = result.Device.DescribeDevice(t.Context())
			require.NoError(t, err)
			require.NoError(t, result.Device.Close(t.Context()))

			for i, fixture := range []*observedController{a, b, replacement} {
				require.Equal(t, step.opened[i], fixture.listener.accepted.Load())
				fixture.mu.Lock()
				headers := fixture.headers
				fixture.headers = nil
				fixture.mu.Unlock()
				if fixture != a && fixture != step.activePeer {
					require.Empty(t, headers, "unbound endpoint received a request")
					continue
				}
				require.NotEmpty(t, headers, "bound endpoint received no requests")
				for _, auth := range headers {
					require.Equal(t, []string{"Bearer " + step.token}, auth)
				}
			}
		})
	}
}
