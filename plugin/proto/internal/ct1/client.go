package ct1

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

const DefaultRPCPort int32 = 9095
const maxReceiveBytes = 8 << 20

// Client owns one controller connection. Independent reads share it; controls
// retain their serialized read/write/readback sequence.
type Client struct {
	closeOnce    sync.Once
	closeErr     error
	conn         *grpc.ClientConn
	endpoint     sdk.DeviceInfo
	memberID     string
	system       mdk.SystemServiceClient
	boards       mdk.HashboardServiceClient
	mining       mdk.MiningServiceClient
	telemetry    mdk.TelemetryServiceClient
	power        mdk.PowerServiceClient
	serverUpdate mdk.ServerUpdateServiceClient
	firmware     mdk.FirmwareServiceClient
	psu          mdk.PSUFirmwareServiceClient
	pollMu       sync.Mutex
}

// NewClient opens one controller connection. A stored controller token is sent
// only on connections to the paired endpoints; discovery passes no credentials.
func NewClient(info sdk.DeviceInfo, access sdk.UsernamePassword) (*Client, error) {
	conn, err := openControllerConn(info, access)
	if err != nil {
		return nil, err
	}
	return newClient(info, "", conn), nil
}

func openControllerConn(info sdk.DeviceInfo, access sdk.UsernamePassword) (*grpc.ClientConn, error) {
	if info.Host == "" || info.Port <= 0 || info.Port > 65535 || (info.URLScheme != "http" && info.URLScheme != "https") {
		return nil, fmt.Errorf("invalid CT1 web endpoint")
	}
	port := info.RPCPort
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid CT1 RPC port")
	}
	if os.Getenv("CT1_RPC_TOKEN_FILE") != "" {
		// A process-wide token would reach every scanned host. Tokens are per controller.
		return nil, fmt.Errorf("CT1_RPC_TOKEN_FILE is unsupported; enter each controller's token in Fleet")
	}
	token, err := controllerToken(access)
	if err != nil {
		return nil, err
	}
	var transport credentials.TransportCredentials = insecure.NewCredentials()
	if info.RPCTLS {
		transport = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12, ServerName: info.Host})
	}
	// Disable configured application retry policies. gRPC's transparent retries
	// are limited to attempts known not to have reached application processing.
	// Keep the reconnect delay, including jitter, below the socket evidence window.
	reconnect := backoff.DefaultConfig
	reconnect.MaxDelay = 3 * time.Second
	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(transport),
		grpc.WithDisableRetry(),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxReceiveBytes)),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: reconnect, MinConnectTimeout: 20 * time.Second}),
	}
	address := net.JoinHostPort(info.Host, strconv.Itoa(int(port)))
	target := "dns:///" + address
	var lastFailedDial atomic.Pointer[time.Time]
	// Leave configured proxy routes to gRPC. For direct connections, resolve
	// inside the TCP dialer so it sees DNS and address fallback before TLS starts.
	proxy, proxyErr := http.ProxyFromEnvironment(&http.Request{URL: &url.URL{Scheme: "https", Host: address}})
	if proxyErr == nil && proxy == nil {
		target = "passthrough:///" + address
		dialer := net.Dialer{KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: -1, Interval: -1, Count: -1}}
		opts = append(opts, grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
			lastFailedDial.Store(nil)
			conn, err := dialer.DialContext(ctx, "tcp", address)
			if err != nil {
				if sdk.DeviceDialFailed(ctx, err) {
					failedAt := time.Now()
					lastFailedDial.Store(&failedAt)
				}
				return nil, fmt.Errorf("dial CT1 controller: %w", err)
			}
			return conn, nil
		}))
	}
	// Preserve Frigate audit attribution across the transport change. This is not authentication.
	opts = append(opts, grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, options ...grpc.CallOption) error {
		var controller peer.Peer
		err := invoke(outgoingActor(ctx), method, req, reply, cc, append(options, grpc.Peer(&controller))...)
		// Unavailable can also come from TLS setup or a controller response.
		// Require recent socket evidence for calls that never acquired a peer.
		if controller.Addr == nil && ctx.Err() == nil && status.Code(err) == codes.Unavailable {
			if failedAt := lastFailedDial.Load(); failedAt != nil && time.Since(*failedAt) <= controllerProbeTimeout {
				return &controllerConnectionError{err}
			}
		}
		return err
	}), grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, options ...grpc.CallOption) (grpc.ClientStream, error) {
		return streamer(outgoingActor(ctx), desc, cc, method, options...)
	}))
	if token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(newBearerCredential(token)))
	}
	conn, err := grpc.NewClient(target, opts...)
	if err != nil {
		return nil, fmt.Errorf("create CT1 connection: %w", err)
	}
	return conn, nil
}

func newClient(info sdk.DeviceInfo, memberID string, conn *grpc.ClientConn) *Client {
	return &Client{
		endpoint: info, memberID: memberID, conn: conn,
		system: mdk.NewSystemServiceClient(conn), boards: mdk.NewHashboardServiceClient(conn),
		mining: mdk.NewMiningServiceClient(conn), telemetry: mdk.NewTelemetryServiceClient(conn),
		power: mdk.NewPowerServiceClient(conn), serverUpdate: mdk.NewServerUpdateServiceClient(conn),
		firmware: mdk.NewFirmwareServiceClient(conn), psu: mdk.NewPSUFirmwareServiceClient(conn),
	}
}

type controllerConnectionError struct{ error }

func (e *controllerConnectionError) Unwrap() error { return e.error }

func isControllerConnectionFailure(err error) bool {
	var connectionErr *controllerConnectionError
	return errors.As(err, &connectionErr)
}

func (c *Client) Close() error {
	c.closeOnce.Do(func() { c.closeErr = c.conn.Close() })
	return c.closeErr
}

func (c *Client) Discover(ctx context.Context, info sdk.DeviceInfo) (sdk.DeviceInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := c.system.GetSystemInfo(ctx, &mdk.GetSystemInfoRequest{})
	if err != nil {
		if status.Code(err) == codes.Unauthenticated {
			return sdk.DeviceInfo{}, fmt.Errorf("%w: %w", ErrIdentityRequiresToken, err)
		}
		return sdk.DeviceInfo{}, err
	}
	v := result.GetInfo()
	if v == nil || strings.TrimSpace(v.Id) == "" || (!strings.EqualFold(v.Product, "Frigate") && !strings.EqualFold(v.Product, "CT1") && !strings.EqualFold(v.Model, "CT1")) {
		return sdk.DeviceInfo{}, fmt.Errorf("endpoint is not a CT1 container")
	}
	if info.SerialNumber != "" && info.SerialNumber != v.Id {
		return sdk.DeviceInfo{}, ErrControllerIdentityMismatch
	}
	report, key, err := c.readHA(ctx, v.Id, "")
	if err != nil {
		return sdk.DeviceInfo{}, err
	}
	if key != "" {
		if strings.TrimSpace(report.PeerServerId) == "" || report.PeerServerId == v.Id {
			return sdk.DeviceInfo{}, fmt.Errorf("invalid CT1 HA membership")
		}
		info.Endpoints = []sdk.DeviceEndpoint{{ID: v.Id, DeviceKey: key, MemberIDs: []string{v.Id, report.PeerServerId}, Host: c.endpoint.Host, Port: c.endpoint.Port, URLScheme: c.endpoint.URLScheme, RPCPort: c.endpoint.RPCPort, RPCTLS: c.endpoint.RPCTLS}}
		if _, err := sdk.DeviceEndpointKey(info.Endpoints); err != nil {
			return sdk.DeviceInfo{}, err
		}
	}
	info.DeviceClass = sdk.DeviceClassContainer
	if info.SerialNumber == "" {
		info.SerialNumber = v.Id
	}
	info.Model = "CT1"
	info.Manufacturer = "Proto"
	info.FirmwareVersion = v.Version
	info.RPCPort = c.endpoint.RPCPort
	return info, nil
}

// containerStopped reports a container in which no board mines, except for boards
// under individual test. The controller still counts those boards as mining. If Fleet
// did too, curtailment could select a container that an operator stopped, and the
// restore would then start all of it. isolatedMine reports that such boards mine.
//
// Neither the board map nor the status is sufficient alone, because each can be
// incomplete. An error means that this evidence is not available.
func (c *Client) containerStopped(ctx context.Context, container *mdk.ContainerMap, mining *mdk.GetMiningStatusResponse, statusErr error) (stopped, isolatedMine bool, err error) {
	isolated := 0
	var peerBoards []string
	for _, tank := range container.GetTanks() {
		for _, module := range tank.GetModules() {
			for _, slot := range module.GetSlots() {
				board := slot.GetHashboard()
				switch {
				case board.GetMiningState() != mdk.MiningState_MINING_STATE_MINING:
				case board.GetIsolated():
					isolated++
				case board.GetSource() == mdk.HashboardSource_HASHBOARD_SOURCE_REMOTE:
					peerBoards = append(peerBoards, board.GetMacAddress())
				default:
					return false, false, nil
				}
			}
		}
	}
	if statusErr != nil {
		return false, false, fmt.Errorf("mining status unavailable: %w", statusErr)
	}
	if len(peerBoards) > 0 {
		if all, err := c.peerBoardsIsolated(ctx, peerBoards); err != nil || !all {
			return false, false, err
		}
		isolated += len(peerBoards)
	}
	if int(mining.GetBoardsByState()[mdk.MiningState_MINING_STATE_MINING.String()]) > isolated {
		return false, false, nil
	}
	return isolated > 0 || !mining.GetMining(), isolated > 0, nil
}

// peerBoardsIsolated reads the isolation list that both controllers share. The
// board map never reports a board of the other controller as isolated.
func (c *Client) peerBoardsIsolated(ctx context.Context, macs []string) (bool, error) {
	ctx, cancel := supplementContext(ctx)
	defer cancel()
	response, err := c.mining.ListIsolation(ctx, &mdk.ListIsolationRequest{})
	if err != nil {
		return false, fmt.Errorf("read isolation list: %w", err)
	}
	isolated := make(map[string]bool, len(response.GetBoards()))
	for _, board := range response.GetBoards() {
		isolated[board.GetMacAddress()] = true
	}
	return !slices.ContainsFunc(macs, func(mac string) bool { return !isolated[mac] }), nil
}

func (c *Client) Collect(ctx context.Context, id string) (sdk.DeviceMetrics, error) {
	metrics, _, err := c.collect(ctx, id)
	return metrics, err
}

// collect also returns the poll's error evidence, so error polling can reuse
// these reads instead of repeating them.
func (c *Client) collect(ctx context.Context, id string) (sdk.DeviceMetrics, *errorEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c.pollMu.Lock()
	defer c.pollMu.Unlock()
	var wire *mdk.GetContainerMapResponse
	var mining *mdk.GetMiningStatusResponse
	var plantWire *mdk.GetContainerHealthResponse
	var controlsWire *mdk.GetContainerControlsResponse
	var err, miningErr, plantErr, controlsErr error
	var reads sync.WaitGroup
	reads.Add(4)
	go func() { defer reads.Done(); wire, err = c.boards.GetContainerMap(ctx, &mdk.GetContainerMapRequest{}) }()
	go func() {
		defer reads.Done()
		sub, done := supplementContext(ctx)
		defer done()
		mining, miningErr = c.mining.GetMiningStatus(sub, &mdk.GetMiningStatusRequest{})
	}()
	go func() {
		defer reads.Done()
		sub, done := supplementContext(ctx)
		defer done()
		plantWire, plantErr = c.telemetry.GetContainerHealth(sub, &mdk.GetContainerHealthRequest{})
	}()
	go func() {
		defer reads.Done()
		sub, done := supplementContext(ctx)
		defer done()
		controlsWire, controlsErr = c.power.GetContainerControls(sub, &mdk.GetContainerControlsRequest{})
	}()
	reads.Wait()
	if err != nil {
		if connectionErr, ok := err.(*controllerConnectionError); ok &&
			!(isControllerConnectionFailure(miningErr) && isControllerConnectionFailure(plantErr) && isControllerConnectionFailure(controlsErr)) {
			err = connectionErr.error
		}
		return sdk.DeviceMetrics{}, nil, err
	}
	observed := time.Now().UTC()
	collector := newErrorCollector(observed)
	topology, err := snapshotEvidence(mapResponse(wire), observed, collector)
	if err != nil {
		return sdk.DeviceMetrics{}, nil, err
	}
	collector.plant(plantWire, plantErr, observed)
	topology.HashboardFirmwareVersion, topology.HashboardFirmwareMixed = observedHashboardFirmware(wire, topology, observed)
	topology.PSUFirmwareVersion, topology.PSUFirmwareMixed = observedPSUFirmware(wire, topology, observed)
	stopped, isolatedMine, stoppedErr := c.containerStopped(ctx, wire.GetContainerMap(), mining, miningErr)
	if stoppedErr != nil {
		// Report that boards mine. An event can then select the container, but the
		// driver does not stop it until it can read the state.
		slog.WarnContext(ctx, "CT1 stopped state unavailable", "device_id", id, "error", stoppedErr)
	}
	result := sdk.DeviceMetrics{DeviceID: id, Timestamp: observed, Container: topology, Health: sdk.HealthHealthyActive}
	if err := miningErr; err != nil {
		slog.WarnContext(ctx, "CT1 mining totals unavailable", "device_id", id, "error", err)
		result.Health = sdk.HealthWarning
	}
	if !topology.TopologyComplete {
		result.Health = sdk.HealthWarning
	}
	for _, tank := range topology.Tanks {
		for _, m := range tank.Modules {
			if m.State != sdk.MinerStatusActive && m.State != sdk.MinerStatusInactive && m.State != sdk.MinerStatusMaintenance {
				result.Health = sdk.HealthWarning
			}
		}
	}
	plant := plantObservation(plantWire)
	if err := plantErr; err != nil {
		plant = plantResponse{}
		slog.WarnContext(ctx, "CT1 plant observation unavailable", "device_id", id, "error", err)
	} else if topology.Plant = plant.observation(time.Now().UTC()); topology.Plant != nil {
		p := topology.Plant
		if (p.AlarmActive != nil && *p.AlarmActive) || (p.CriticalAlarmActive != nil && *p.CriticalAlarmActive) {
			result.Health = sdk.HealthWarning
		}
	}
	// Fans have their own source observation time and do not depend on plant
	// aggregate availability. A failed read leaves them absent.
	topology.Fans = plant.fanObservations(time.Now().UTC())
	if err := controlsErr; err != nil {
		slog.WarnContext(ctx, "CT1 equipment controls unavailable", "device_id", id, "error", err)
	} else {
		topology.Controls = controlObservation(controlsWire).observation(time.Now().UTC())
	}
	collectRollups(topology, plantWire, plantErr == nil)
	sdk.CalculateContainerRollups(topology)
	result.HashrateHS = metric(topology.Metrics.HashrateHS)
	result.PowerW = metric(topology.Metrics.PowerW)
	result.TempC = metric(topology.Metrics.TemperatureC)
	result.EfficiencyJH = metric(topology.Metrics.EfficiencyJH)
	// A stopped container must not become Active via the server's Warning
	// mapping. Detailed module, plant and coverage warnings remain available. But a
	// stop without a hashrate tells the server that no board mines, at any power. Do
	// not report that while isolated boards mine without a fresh reading.
	if stopped && (!isolatedMine || result.HashrateHS != nil && result.HashrateHS.Value > 0) {
		result.Health = sdk.HealthHealthyInactive
	}
	if err := ctx.Err(); err != nil {
		return sdk.DeviceMetrics{}, nil, fmt.Errorf("collect CT1: %w", err)
	}
	return result, collector.result(), nil
}

// collectErrorEvidence reads only what error polling needs: the required map
// and the plant snapshot as a bounded supplement. It is used when no recent
// telemetry poll supplied evidence.
func (c *Client) collectErrorEvidence(ctx context.Context) (*errorEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c.pollMu.Lock()
	defer c.pollMu.Unlock()
	var wire *mdk.GetContainerMapResponse
	var plantWire *mdk.GetContainerHealthResponse
	var err, plantErr error
	var reads sync.WaitGroup
	reads.Add(2)
	go func() { defer reads.Done(); wire, err = c.boards.GetContainerMap(ctx, &mdk.GetContainerMapRequest{}) }()
	go func() {
		defer reads.Done()
		sub, done := supplementContext(ctx)
		defer done()
		plantWire, plantErr = c.telemetry.GetContainerHealth(sub, &mdk.GetContainerHealthRequest{})
	}()
	reads.Wait()
	if err != nil {
		return nil, err
	}
	observed := time.Now().UTC()
	collector := newErrorCollector(observed)
	if _, err := snapshotEvidence(mapResponse(wire), observed, collector); err != nil {
		return nil, err
	}
	if plantErr != nil {
		// Controllers without plant health still report board and PSU errors.
		slog.WarnContext(ctx, "CT1 plant alarms unavailable", "error", plantErr)
	}
	collector.plant(plantWire, plantErr, observed)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("collect CT1 errors: %w", err)
	}
	return collector.result(), nil
}

// Reserve time for the accepted core result to cross the plugin RPC.
func supplementContext(ctx context.Context) (context.Context, context.CancelFunc) {
	budget := time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)-500*time.Millisecond)
	}
	return context.WithTimeout(ctx, max(budget, 0))
}

func metric(value *float64) *sdk.MetricValue {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return nil
	}
	return &sdk.MetricValue{Value: *value, Kind: sdk.MetricKindGauge}
}
