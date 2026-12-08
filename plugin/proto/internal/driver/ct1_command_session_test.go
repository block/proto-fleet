package driver

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"
	"testing"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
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
	endpoint sdk.DeviceEndpoint
	listener *ct1CommandListener
	primary  atomic.Bool
	haReads  atomic.Int32
	writes   atomic.Int32
}

func startCommandController(t *testing.T, id string) *commandController {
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
	}
	server := grpc.NewServer()
	mdk.RegisterSystemServiceServer(server, fixture)
	mdk.RegisterPowerServiceServer(server, fixture)
	go func() { _ = server.Serve(fixture.listener) }()
	t.Cleanup(server.Stop)
	return fixture
}

func (c *commandController) GetHAStatus(context.Context, *mdk.GetHAStatusRequest) (*mdk.GetHAStatusResponse, error) {
	c.haReads.Add(1)
	return &mdk.GetHAStatusResponse{Status: &mdk.HAStatus{
		Enabled: true, ReportingServerId: c.endpoint.ID, ClusterId: commandClusterID,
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

func (c *commandController) GetContainerControls(context.Context, *mdk.GetContainerControlsRequest) (*mdk.GetContainerControlsResponse, error) {
	return &mdk.GetContainerControlsResponse{MainCircuitBreakerSupported: new(true), MainCircuitBreakerClosed: new(false)}, nil
}

func (c *commandController) SetMainCircuitBreakerState(_ context.Context, req *mdk.SetMainCircuitBreakerStateRequest) (*mdk.SetMainCircuitBreakerStateResponse, error) {
	c.writes.Add(1)
	return &mdk.SetMainCircuitBreakerStateResponse{Closed: req.Closed}, nil
}

func TestOpenCT1SharesConnectionsAndChecksLiveAuthority(t *testing.T) {
	a, b := startCommandController(t, "a"), startCommandController(t, "b")
	a.primary.Store(true)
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
	_, _, err = telemetry.Device.DescribeDevice(ctx)
	require.NoError(t, err)
	require.NoError(t, telemetry.Device.Close(ctx))

	controller, ok := command.Device.(sdk.DeviceContainerController)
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
	require.NoError(t, command.Device.Close(ctx))

	for _, fixture := range []*commandController{a, b} {
		require.EqualValues(t, 1, fixture.listener.accepted.Load(), "two handles share one connection per member")
		require.EqualValues(t, 3, fixture.haReads.Load(), "each operation verifies live HA identity")
	}
}
