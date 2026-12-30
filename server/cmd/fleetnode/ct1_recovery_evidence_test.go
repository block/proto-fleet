package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2/mdkv2connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/plugins"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// Recovery evidence must read the same whether Fleet reaches the controller
// directly or through a Fleet Node. These tests join the CT1 simulator and the
// Proto plugin process to both of Fleet's handles for one container.

const (
	directPath = "direct"
	nodePath   = "through a Fleet Node"
)

var evidencePaths = []string{directPath, nodePath}

// recordsReaders returns Fleet's two handles for the container. caps are the
// capabilities that the installed plugin advertises.
func (c *ct1BehindNode) recordsReaders(t *testing.T, caps sdk.Capabilities) map[string]sdk.DeviceControllerRecords {
	t.Helper()
	handle, err := c.driver.NewDevice(t.Context(), "ct1-direct", c.info, sdk.SecretBundle{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = handle.Device.Close(context.Background()) })
	connection, err := networking.NewConnectionInfo(c.info.Host, fmt.Sprint(c.info.Port), networking.ProtocolHTTP)
	require.NoError(t, err)
	direct := plugins.NewPluginMiner(1, 0, "ct1-direct", "proto", caps, c.info.SerialNumber, *connection, handle.Device, c.info, nil)
	c.link.run.driverGetter = fakeDriverGetter{d: recordsCapabilityDriver{Driver: c.driver, caps: caps}}
	return map[string]sdk.DeviceControllerRecords{directPath: direct, nodePath: c.miner}
}

func (c *ct1BehindNode) pluginCapabilities(t *testing.T) sdk.Capabilities {
	t.Helper()
	provider, ok := c.driver.(sdk.ModelCapabilitiesProvider)
	require.True(t, ok)
	return provider.GetCapabilitiesForModel(t.Context(), "Proto", "CT1")
}

func (c *ct1BehindNode) webURL() string {
	return fmt.Sprintf("http://%s:%d", c.info.Host, c.info.Port)
}

// boardAddresses returns the MAC addresses in the container's first module, by slot.
func (c *ct1BehindNode) boardAddresses(t *testing.T) []string {
	t.Helper()
	handle, err := c.driver.NewDevice(t.Context(), "ct1-inventory", c.info, sdk.SecretBundle{})
	require.NoError(t, err)
	defer handle.Device.Close(context.Background())
	metrics, err := handle.Device.Status(t.Context())
	require.NoError(t, err)
	addresses := make([]string, sdk.CT1HashboardsPerModule)
	for _, board := range metrics.Container.Tanks[0].Modules[0].Hashboards {
		addresses[board.Position-1] = strings.ToLower(board.MACAddress)
	}
	return addresses
}

func readEvidence(ctx context.Context, reader sdk.DeviceControllerRecords, kind, mac, id string) (sdk.RecoveryEvidenceResult, error) {
	result, err := reader.ControllerRecords(ctx, sdk.ControllerRecordsRequest{Kind: kind, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: mac, EvidenceID: id}})
	if err != nil {
		return sdk.RecoveryEvidenceResult{}, err //nolint:wrapcheck // The test checks the error itself.
	}
	return *result.Evidence, nil
}

func evidenceList(t *testing.T, reader sdk.DeviceControllerRecords, mac string) []sdk.RecoveryEvidenceSummary {
	t.Helper()
	list, err := readEvidence(t.Context(), reader, sdk.ControllerRecordsKindEvidenceList, mac, "")
	require.NoError(t, err)
	require.Equal(t, sdk.RecoveryEvidenceRead, list.Outcome, list.Code)
	require.False(t, list.LimitReached)
	return list.Snapshots
}

func evidenceSnapshot(t *testing.T, reader sdk.DeviceControllerRecords, mac, id string) sdk.RecoveryEvidenceResult {
	t.Helper()
	result, err := readEvidence(t.Context(), reader, sdk.ControllerRecordsKindEvidence, mac, id)
	require.NoError(t, err)
	return result
}

func TestCT1SimulatorRecoveryEvidence(t *testing.T) {
	for _, pair := range []bool{false, true} {
		t.Run(map[bool]string{false: "one controller", true: "HA pair"}[pair], func(t *testing.T) {
			container := startCT1BehindNode(t, pair, "CT1_TANKS=1", "CT1_MODULES_PER_TANK=1")
			boards := container.boardAddresses(t)
			readers := container.recordsReaders(t, container.pluginCapabilities(t))
			controller := mdkv2connect.NewHashboardServiceClient(http.DefaultClient, container.webURL())

			for _, path := range evidencePaths {
				t.Run(path, func(t *testing.T) {
					reader := readers[path]
					snapshots := evidenceList(t, reader, boards[0])
					require.NotEmpty(t, snapshots)
					require.True(t, slices.IsSortedFunc(snapshots, func(a, b sdk.RecoveryEvidenceSummary) int { return b.CapturedAt.Compare(a.CapturedAt) }), "newest first")
					truncated := 0
					for _, summary := range snapshots {
						require.NotEmpty(t, summary.Trigger)
						require.NotEmpty(t, summary.Causes)
						result := evidenceSnapshot(t, reader, boards[0], summary.EvidenceID)
						require.Equal(t, sdk.RecoveryEvidenceRead, result.Outcome)
						require.Equal(t, summary, result.Snapshot.Summary)
						want, err := controller.GetRecoveryEvidence(t.Context(), connect.NewRequest(&mdk.GetRecoveryEvidenceRequest{EvidenceId: summary.EvidenceID}))
						require.NoError(t, err)
						require.Equal(t, want.Msg.GetEvidenceJson(), string(result.Snapshot.Document), "the document is the controller's, byte for byte")

						var document struct {
							Omitted []string `json:"omitted"`
							Sources map[string]struct {
								Status string `json:"status"`
							} `json:"sources"`
						}
						require.NoError(t, json.Unmarshal(result.Snapshot.Document, &document))
						if summary.Truncated {
							// Partial data arrives as the controller recorded it.
							truncated++
							require.Equal(t, []string{"asic_frames"}, document.Omitted)
							require.Equal(t, "error", document.Sources["asic_frames"].Status)
							require.Equal(t, "ok", document.Sources["health"].Status)
						}
					}
					require.Positive(t, truncated, "the simulator truncates some snapshots")
					require.Less(t, truncated, len(snapshots))

					require.Empty(t, evidenceList(t, reader, "02:00:00:00:00:99"), "a board without snapshots has an empty list")
					require.Equal(t, sdk.RecoveryEvidenceNotFound, evidenceSnapshot(t, reader, boards[0], "00000000-0000-0000-0000-000000000000").Outcome)
					require.Equal(t, sdk.RecoveryEvidenceNotFound, evidenceSnapshot(t, reader, boards[1], snapshots[0].EvidenceID).Outcome, "another board's snapshot")
				})
			}
			require.Empty(t, container.link.gatedWrites(), "a read never takes the write gate")
		})
	}
}

func TestCT1SimulatorRecoveryEvidenceSurvivesHardwareReplacement(t *testing.T) {
	container := startCT1BehindNode(t, false, "CT1_TANKS=1", "CT1_MODULES_PER_TANK=1", "CT1_DEBUG_SCENARIOS=true")
	removed := container.boardAddresses(t)[0]
	readers := container.recordsReaders(t, container.pluginCapabilities(t))
	before := evidenceList(t, readers[directPath], removed)
	require.NotEmpty(t, before)
	document := evidenceSnapshot(t, readers[directPath], removed, before[0].EvidenceID).Snapshot.Document

	response, err := http.Post(container.webURL()+"/api/v2/debug/boards/1/1/1", "application/json", strings.NewReader(`{"op":"replace"}`))
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	installed := container.boardAddresses(t)[0]
	require.NotEqual(t, removed, installed)

	for _, path := range evidencePaths {
		t.Run(path, func(t *testing.T) {
			reader := readers[path]
			require.Equal(t, before, evidenceList(t, reader, removed), "the controller keeps a removed board's snapshots")
			require.Equal(t, document, evidenceSnapshot(t, reader, removed, before[0].EvidenceID).Snapshot.Document)
			require.Empty(t, evidenceList(t, reader, installed), "the new board does not inherit them")
			require.Equal(t, sdk.RecoveryEvidenceNotFound, evidenceSnapshot(t, reader, installed, before[0].EvidenceID).Outcome)
		})
	}
}

func TestCT1SimulatorRecoveryEvidenceUnavailable(t *testing.T) {
	const board = "02:00:00:00:00:99"
	container := startCT1BehindNode(t, false, "CT1_TANKS=1", "CT1_MODULES_PER_TANK=1", "CT1_BOARD_HISTORY_SCENARIO=evidence-unavailable")
	readers := container.recordsReaders(t, container.pluginCapabilities(t))
	for _, path := range evidencePaths {
		for _, read := range []struct{ kind, id string }{{sdk.ControllerRecordsKindEvidenceList, ""}, {sdk.ControllerRecordsKindEvidence, "snapshot-1"}} {
			result, err := readEvidence(t.Context(), readers[path], read.kind, board, read.id)
			require.NoError(t, err)
			require.Equal(t, sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceUnavailable, Code: "Unavailable"}, result, "%s %s", path, read.kind)
		}
	}

	container.stop()
	result, err := readEvidence(t.Context(), readers[directPath], sdk.ControllerRecordsKindEvidenceList, board, "")
	require.NoError(t, err)
	require.Equal(t, sdk.RecoveryEvidenceUnavailable, result.Outcome)
	// The node opens a new device handle for each command, so an offline
	// controller fails before the read. Fleet reports that as unavailable too.
	_, err = readEvidence(t.Context(), readers[nodePath], sdk.ControllerRecordsKindEvidenceList, board, "")
	require.ErrorContains(t, err, "connect to miner")
	require.False(t, fleeterror.IsUnimplementedError(err))
}

func TestCT1SimulatorRecoveryEvidenceNeedsNewerNodeAndPlugin(t *testing.T) {
	container := startCT1BehindNode(t, false, "CT1_TANKS=1", "CT1_MODULES_PER_TANK=1")
	board := container.boardAddresses(t)[0]
	logs := sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindLogs, Logs: &sdk.ControllerLogQuery{Limit: 5}}
	requireLogs := func(reader sdk.DeviceControllerRecords) {
		t.Helper()
		result, err := reader.ControllerRecords(t.Context(), logs)
		require.NoError(t, err, "log reads keep working")
		require.Len(t, result.Logs.Entries, 5)
	}

	readers := container.recordsReaders(t, container.pluginCapabilities(t))
	container.link.version = pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22
	_, err := readEvidence(t.Context(), readers[nodePath], sdk.ControllerRecordsKindEvidenceList, board, "")
	require.ErrorIs(t, err, control.ErrCommandProtocolUpgradeRequired)
	requireLogs(readers[nodePath])
	container.link.version = latestCommandProtocolVersion

	older := container.pluginCapabilities(t)
	delete(older, sdk.CapabilityRecoveryEvidence)
	readers = container.recordsReaders(t, older)
	for _, path := range evidencePaths {
		_, err := readEvidence(t.Context(), readers[path], sdk.ControllerRecordsKindEvidenceList, board, "")
		require.True(t, fleeterror.IsUnimplementedError(err), "%s: got %v", path, err)
		requireLogs(readers[path])
	}
}
