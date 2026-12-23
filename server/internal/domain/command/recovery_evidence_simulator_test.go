package command

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/authn"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/miner/remotenode"
	"github.com/block/proto-fleet/server/internal/domain/plugins"
	"github.com/block/proto-fleet/server/internal/domain/plugins/mappers"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil/ct1sim"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// evidenceSimulator is a running CT1 simulator and the Proto plugin's handle for it.
type evidenceSimulator struct {
	url    string
	info   sdk.DeviceInfo
	device sdk.Device
	caps   sdk.Capabilities
}

func startEvidenceSimulator(t *testing.T) evidenceSimulator {
	t.Helper()
	simulator, pluginDir := ct1sim.Build(t)
	process := exec.CommandContext(t.Context(), simulator)
	process.Env = append(os.Environ(), "HTTP_PORT=0", "GRPC_PORT=0", "LISTEN_ADDRESS=127.0.0.1", "SERVER_ID=ct1-evidence",
		"CT1_TANKS=1", "CT1_MODULES_PER_TANK=1", "CT1_DEMO_MODULE_STATES=false", "CT1_DEBUG_SCENARIOS=true")
	stderr, err := process.StderrPipe()
	require.NoError(t, err)
	require.NoError(t, process.Start())
	t.Cleanup(func() { _ = process.Process.Kill(); _ = process.Wait() })
	ports := make(chan [2]string, 2)
	go func() {
		for scanner := bufio.NewScanner(stderr); scanner.Scan(); {
			for _, kind := range []string{"HTTP", "gRPC"} {
				if _, address, ok := strings.Cut(scanner.Text(), kind+" server listening on "); ok {
					if _, port, err := net.SplitHostPort(address); err == nil {
						ports <- [2]string{kind, port}
					}
				}
			}
		}
	}()
	listening := map[string]int32{}
	for len(listening) < 2 {
		select {
		case port := <-ports:
			number, err := strconv.ParseInt(port[1], 10, 32)
			require.NoError(t, err)
			listening[port[0]] = int32(number)
		case <-time.After(15 * time.Second):
			t.Fatal("the simulator did not start both listeners")
		}
	}

	manager := plugins.NewManager(&plugins.Config{Enabled: true, PluginsDir: pluginDir, MaxStartupTimeSeconds: 10, ShutdownGracePeriodSeconds: 5, LogLevel: "error"})
	t.Cleanup(func() { require.NoError(t, manager.Shutdown(context.Background())) })
	require.NoError(t, manager.LoadPlugins(t.Context()))
	plugin, ok := manager.GetPluginByDriverName("proto")
	require.True(t, ok)
	provider, ok := plugin.Driver.(sdk.ModelCapabilitiesProvider)
	require.True(t, ok)
	info := sdk.DeviceInfo{DeviceClass: sdk.DeviceClassContainer, Host: "127.0.0.1", Port: listening["HTTP"], URLScheme: "http", RPCPort: listening["gRPC"], SerialNumber: "ct1-evidence"}
	handle, err := plugin.Driver.NewDevice(t.Context(), "ct1-evidence", info, sdk.SecretBundle{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = handle.Device.Close(context.Background()) })
	return evidenceSimulator{url: fmt.Sprintf("http://127.0.0.1:%d", info.Port), info: info, device: handle.Device, caps: provider.GetCapabilitiesForModel(t.Context(), "Proto", "CT1")}
}

// replaceBoard swaps new hardware into the first slot and returns its MAC address.
func (s evidenceSimulator) replaceBoard(t *testing.T) string {
	t.Helper()
	response, err := http.Post(s.url+"/api/v2/debug/boards/1/1/1", "application/json", strings.NewReader(`{"op":"replace"}`))
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	var board struct {
		MAC string `json:"mac"`
	}
	require.NoError(t, json.NewDecoder(response.Body).Decode(&board))
	return strings.ToLower(board.MAC)
}

// behindFleetNode returns Fleet's handle for the container behind a connected
// node. The node here only relays the read to the plugin; the tests in
// cmd/fleetnode cover the node's own command handler.
func (s evidenceSimulator) behindFleetNode(t *testing.T, f *containerMiningSiteTest, version gatewaypb.CommandProtocolVersion) interfaces.Miner {
	t.Helper()
	reader, ok := s.device.(sdk.DeviceControllerRecords)
	require.True(t, ok)
	node, registry := routeThroughFleetNode(t, f, version)
	stream, err := registry.RegisterAuthenticated(node, "session", version)
	require.NoError(t, err)
	t.Cleanup(stream.Unregister)
	run := func(command *gatewaypb.ControlCommand) ([]byte, error) {
		var wire gatewaypb.AgentCommand
		if err := proto.Unmarshal(command.GetPayload(), &wire); err != nil {
			return nil, err //nolint:wrapcheck // The stub reports the text only.
		}
		req, err := sdk.DecodeControllerRecordsRequest(wire.GetMinerCommand().GetControllerRecords().GetRequest())
		if err != nil {
			return nil, err //nolint:wrapcheck // The stub reports the text only.
		}
		result, err := reader.ControllerRecords(context.Background(), req)
		if err != nil {
			return nil, err //nolint:wrapcheck // The stub reports the text only.
		}
		return sdk.EncodeControllerRecords(result) //nolint:wrapcheck // The stub reports the text only.
	}
	go func() {
		for {
			select {
			case command := <-stream.Outgoing:
				ack := &gatewaypb.ControlAck{CommandId: command.GetCommandId(), Code: gatewaypb.AckCode_ACK_CODE_OK, Succeeded: true}
				var err error
				if ack.Payload, err = run(command); err != nil {
					ack.Code, ack.Succeeded, ack.ErrorMessage = gatewaypb.AckCode_ACK_CODE_INTERNAL, false, err.Error()
				}
				stream.PublishAck(ack)
			case <-stream.Done:
				return
			}
		}
	}()
	miner, err := remotenode.New(remotenode.Config{
		DeviceClass: commonpb.DeviceClass_DEVICE_CLASS_CONTAINER, DeviceIdentifier: f.identifier, DriverName: "proto", IPAddress: s.info.Host, Port: strconv.Itoa(int(s.info.Port)),
		URLScheme: "http", RPCPort: s.info.RPCPort, SerialNumber: s.info.SerialNumber, FleetNodeID: node, OrgID: f.orgID, Sender: registry,
	})
	require.NoError(t, err)
	return miner
}

// TestRecoveryEvidenceFollowsHardwareThroughTheSimulator moves a container to
// another site and replaces one of its boards. The simulator, the plugin and the
// inventory store are the real ones, so the recorded installations are what
// Fleet has in production.
func TestRecoveryEvidenceFollowsHardwareThroughTheSimulator(t *testing.T) {
	f := setupContainerMiningSiteTest(t)
	simulator := startEvidenceSimulator(t)
	store, err := timescaledb.NewTelemetryStore(f.conn, timescaledb.DefaultConfig())
	require.NoError(t, err)
	// poll stores the container's current boards and returns their MAC addresses by slot.
	poll := func() []string {
		t.Helper()
		observed, err := simulator.device.Status(t.Context())
		require.NoError(t, err)
		addresses := make([]string, sdk.CT1HashboardsPerModule)
		for _, board := range observed.Container.Tanks[0].Modules[0].Hashboards {
			addresses[board.Position-1] = strings.ToLower(board.MACAddress)
		}
		metrics := mappers.SDKDeviceMetricsToV2(observed)
		metrics.DeviceIdentifier = f.identifier
		require.NoError(t, store.StoreDeviceMetrics(t.Context(), metrics))
		return addresses
	}
	boardID := func(mac string) int64 {
		t.Helper()
		var id int64
		require.NoError(t, f.conn.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_identity WHERE org_id=$1 AND kind='mac' AND value=$2`, f.orgID, mac).Scan(&id))
		return id
	}
	installationAtSiteA := func(board int64) int64 {
		t.Helper()
		var id int64
		require.NoError(t, f.conn.QueryRowContext(t.Context(), `SELECT id FROM hashboard_installation WHERE hashboard_id=$1 AND site_id=$2 AND removed_at IS NOT NULL`, board, f.siteA).Scan(&id))
		return id
	}

	f.move(t, f.siteA)
	before := poll()
	// Fleet has polled the container for longer than a controller keeps snapshots.
	_, err = f.conn.ExecContext(t.Context(), `UPDATE hashboard_installation SET installed_at=installed_at-INTERVAL '31 days'`)
	require.NoError(t, err)
	f.move(t, f.siteB)
	moved := time.Now().UTC() // The next poll is the first one at site B.
	installedMAC := simulator.replaceBoard(t)
	after := poll()
	require.Equal(t, installedMAC, after[0])
	require.Equal(t, before[1:], after[1:])
	removed, installed, kept := boardID(before[0]), boardID(installedMAC), boardID(before[1])

	connection, err := networking.NewConnectionInfo(simulator.info.Host, strconv.Itoa(int(simulator.info.Port)), networking.ProtocolHTTP)
	require.NoError(t, err)
	paths := []struct {
		name  string
		miner interfaces.Miner
	}{
		{"direct", plugins.NewPluginMiner(f.orgID, f.siteB, "ct1-evidence", "proto", simulator.caps, simulator.info.SerialNumber, *connection, simulator.device, simulator.info, nil)},
		{"through a Fleet Node", simulator.behindFleetNode(t, f, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V23)},
	}
	ctx := authn.SetInfo(t.Context(), f.session)
	documents := map[string]string{}
	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			f.execution.minerService = containerMiningSiteGetter{miner: path.miner}
			list := func(board int64, sites ...int64) BoardRecoveryEvidenceList {
				t.Helper()
				got, err := f.svc.ListBoardRecoveryEvidence(ctx, f.identifier, board, canReadAt(sites...))
				require.NoError(t, err)
				require.Zero(t, got.UnknownSite)
				return got
			}

			// The removed board was only ever at site A.
			snapshots := list(removed, f.siteA).Snapshots
			require.NotEmpty(t, snapshots)
			partial := 0
			for _, snapshot := range snapshots {
				require.Equal(t, installationAtSiteA(removed), snapshot.InstallationID, "this installation has ended")
				if snapshot.Summary.Truncated {
					partial++
				}
				_, document, err := f.svc.GetBoardRecoveryEvidence(ctx, f.identifier, removed, snapshot.Summary.EvidenceID, canReadAt(f.siteA))
				require.NoError(t, err)
				require.Len(t, document, int(snapshot.Summary.PayloadBytes))
				if earlier, ok := documents[snapshot.Summary.EvidenceID]; ok {
					require.Equal(t, earlier, string(document), "both paths return the same bytes")
				}
				documents[snapshot.Summary.EvidenceID] = string(document)
			}
			require.Positive(t, partial)

			// Access to the container's current site does not reach them.
			_, err := f.svc.ListBoardRecoveryEvidence(ctx, f.identifier, removed, canReadAt(f.siteB))
			require.True(t, fleeterror.IsForbiddenError(err), "got %v", err)
			_, _, err = f.svc.GetBoardRecoveryEvidence(ctx, f.identifier, removed, snapshots[0].Summary.EvidenceID, canReadAt(f.siteB))
			require.True(t, fleeterror.IsForbiddenError(err), "got %v", err)

			// The new board has none, and cannot be used to read the old board's.
			require.Empty(t, list(installed, f.siteB).Snapshots)
			_, _, err = f.svc.GetBoardRecoveryEvidence(ctx, f.identifier, installed, snapshots[0].Summary.EvidenceID, canReadAt(f.siteA, f.siteB))
			require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)

			// A board that moved with the container keeps its snapshots at site A.
			require.NotEmpty(t, list(kept, f.siteA).Snapshots)
			require.Empty(t, list(kept, f.siteB).Snapshots)
			id := list(kept, f.siteA).Snapshots[0].Summary.EvidenceID
			_, _, err = f.svc.GetBoardRecoveryEvidence(ctx, f.identifier, kept, id, canReadAt(f.siteB))
			require.True(t, fleeterror.IsForbiddenError(err), "got %v", err)
		})
	}
	require.NotEmpty(t, documents)

	// The simulator's snapshots are older than the move. Fleet does not know the
	// site of one from between the move and the first poll at site B, for the board
	// that stayed in the container and for the one that left it.
	controller := &recoveryEvidenceTest{containerMiningSiteTest: f, reader: &controllerRecordsMiner{containerMiningSiteMiner: f.miner}}
	f.execution.minerService = containerMiningSiteGetter{miner: controller.reader}
	for mac, board := range map[string]int64{before[0]: removed, before[1]: kept} {
		controller.captured(mac, moved)
		got, err := f.svc.ListBoardRecoveryEvidence(ctx, f.identifier, board, canReadAt(f.siteA, f.siteB))
		require.NoError(t, err)
		require.Equal(t, BoardRecoveryEvidenceList{UnknownSite: 1}, got)
		got, err = f.svc.ListBoardRecoveryEvidence(ctx, f.identifier, board, canReadAt(0, f.siteA, f.siteB))
		require.NoError(t, err)
		require.Equal(t, BoardRecoveryEvidenceList{Snapshots: []BoardRecoveryEvidence{{Summary: controller.reader.result.Evidence.Snapshots[0]}}}, got)
	}
}
