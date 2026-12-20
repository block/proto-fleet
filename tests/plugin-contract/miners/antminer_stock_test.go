package miners_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/block/proto-fleet/tests/plugin-contract/harness"
	"github.com/block/proto-fleet/tests/plugin-contract/miners"
	"github.com/block/proto-fleet/tests/plugin-contract/mockapi/antminer"
)

const antminerTestdataDir = "../testdata/antminer-stock"

func TestAntminerStock(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping contract test in short mode")
	}

	// Arrange
	mock := antminer.NewServer(t, antminerTestdataDir)
	manifest := miners.LoadManifest(t, antminerTestdataDir+"/manifest.json")
	driver := harness.StartAntminer(t, mock.WebPort())

	func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		id, err := driver.Handshake(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, id.DriverName)
	}()

	tc := miners.TestContext{
		Driver:    driver,
		Manifest:  manifest,
		MinerIP:   mock.Host(),
		MinerPort: fmt.Sprintf("%d", manifest.Ports["rpc"]),
	}

	t.Run("Discovery", func(t *testing.T) { miners.AssertDiscovery(t, tc) })
	t.Run("Pairing", func(t *testing.T) { miners.AssertPairing(t, tc) })
	t.Run("IdentityFreeRecoveryProbe", func(t *testing.T) {
		info, err := driver.DiscoverDevice(t.Context(), tc.MinerIP, tc.MinerPort)
		require.NoError(t, err)
		require.Empty(t, info.MacAddress)
		require.Empty(t, info.SerialNumber)
		result, err := driver.NewDevice(t.Context(), "stock-recovery-probe", info,
			miners.TestSecret())
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, result.Device.Close(context.Background())) })
		identity, _, err := result.Device.DescribeDevice(t.Context())
		require.NoError(t, err)
		require.Equal(t, "02:B3:B9:8C:1E:C8", identity.MacAddress)
	})

	t.Run("CommandSetup", func(t *testing.T) {
		assertCommandSetup(t, tc, mock.RoundTrips,
			commandSetupCase{name: "pools", commandRequests: 1, run: func(t *testing.T, d sdk.Device, ctx context.Context) {
				pools, err := d.GetMiningPools(ctx)
				require.NoError(t, err)
				require.Contains(t, pools, sdk.ConfiguredPool{
					Priority: 0, URL: "stratum+tcp://pool.example.com:3333", Username: "worker.001",
				})
			}},
			observedCommand("reboot", mock.CommandCount, "reboot", sdk.Device.Reboot),
		)
	})

	t.Run("CommandWithoutSavedIdentity", func(t *testing.T) {
		ctx := miners.TestCtx(t)
		info, err := driver.DiscoverDevice(ctx, tc.MinerIP, tc.MinerPort)
		require.NoError(t, err)
		require.Empty(t, info.SerialNumber)
		require.Empty(t, info.MacAddress)

		opener, ok := driver.(sdk.DeviceOpener)
		require.True(t, ok)
		before := mock.RoundTrips()
		result, err := opener.OpenDevice(ctx, "command-without-identity", info, miners.TestSecret(), sdk.DeviceOpenOptions{
			SessionScope: make([]byte, 32),
		})
		require.NoError(t, err)
		defer result.Device.Close(ctx)
		require.Equal(t, before, mock.RoundTrips(), "opening a command handle must not probe the miner")

		pools, err := result.Device.GetMiningPools(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, pools)
		require.Equal(t, before+1, mock.RoundTrips(), "reading pools requires only the pool RPC")

		err = result.Device.StopMining(ctx)
		require.ErrorContains(t, err, "Saved miner identity is missing. Re-pair the miner.")
		require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
		require.Equal(t, before+1, mock.RoundTrips(), "the write must stop before calling the miner")
	})

	t.Run("CommandSetupRejectsIdentityMismatch", func(t *testing.T) {
		ctx := miners.TestCtx(t)
		discovered, err := driver.DiscoverDevice(ctx, tc.MinerIP, tc.MinerPort)
		require.NoError(t, err)
		secret := miners.TestSecret()
		info, err := driver.PairDevice(ctx, discovered, secret)
		require.NoError(t, err)
		info.MacAddress = "02:00:00:00:00:01"

		opener, ok := driver.(sdk.DeviceOpener)
		require.True(t, ok)
		result, err := opener.OpenDevice(ctx, "command-wrong-mac", info, secret, sdk.DeviceOpenOptions{
			SessionScope: make([]byte, 32),
		})
		require.NoError(t, err)
		defer result.Device.Close(ctx)

		writes := mock.CommandCount("set_miner_conf")
		err = result.Device.StopMining(ctx)
		require.ErrorContains(t, err, "device unavailable")
		require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
		require.Equal(t, writes, mock.CommandCount("set_miner_conf"))
	})

	t.Run("DeviceLifecycle", func(t *testing.T) {
		device, caps := miners.SetupDevice(t, tc, "test-antminer-001")

		// --- Happy-path contract assertions ---
		t.Run("Telemetry", func(t *testing.T) { miners.AssertTelemetry(t, tc, device) })
		t.Run("Control", func(t *testing.T) { miners.AssertControl(t, tc, device, caps) })
		t.Run("Configuration", func(t *testing.T) { miners.AssertConfiguration(t, tc, device, caps) })
		t.Run("Errors", func(t *testing.T) { miners.AssertErrors(t, tc, device) })
		t.Run("Capabilities", func(t *testing.T) { miners.AssertCapabilities(t, tc, device) })

		// --- Edge-case assertions using mock overrides ---
		t.Run("EdgeCases", func(t *testing.T) {
			miners.AssertEdgeCases(t, device, mock, []byte(`{
				"STATUS": [{"STATUS": "S", "When": 1741500000, "Code": 11, "Msg": "Summary", "Description": "bmminer"}],
				"SUMMARY": [{
					"Elapsed": 100,
					"GHS 5s": 0, "GHS av": 0, "GHS 30m": 0,
					"Found Blocks": 0, "Getwork": 0,
					"Accepted": 0, "Rejected": 0,
					"Hardware Errors": 0, "Utility": 0,
					"Discarded": 0, "Stale": 0,
					"Get Failures": 0, "Local Work": 0,
					"Remote Failures": 0, "Network Blocks": 0,
					"Total MH": 0, "Work Utility": 0,
					"Difficulty Accepted": 0, "Difficulty Rejected": 0,
					"Difficulty Stale": 0, "Best Share": 0,
					"Device Hardware%": 0, "Device Rejected%": 0,
					"Pool Rejected%": 0, "Pool Stale%": 0,
					"Last getwork": 0
				}],
				"id": 1
			}`))
		})
	})
}
