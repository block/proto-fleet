package miners_test

import (
	"context"
	"testing"

	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/block/proto-fleet/tests/plugin-contract/miners"
	"github.com/stretchr/testify/require"
)

type commandSetupCase struct {
	name            string
	commandRequests int
	run             func(*testing.T, sdk.Device, context.Context)
}

func observedCommand(name string, count func(string) int, command string, run func(sdk.Device, context.Context) error) commandSetupCase {
	return commandSetupCase{name: name, run: func(t *testing.T, dev sdk.Device, ctx context.Context) {
		t.Helper()
		before := count(command)
		require.NoError(t, run(dev, ctx))
		require.Equal(t, before+1, count(command), "firmware must receive the requested command once")
	}}
}

func assertCommandSetup(t *testing.T, tc miners.TestContext, roundTrips func() int, actions ...commandSetupCase) {
	t.Helper()
	ctx := miners.TestCtx(t)
	discovered, err := tc.Driver.DiscoverDevice(ctx, tc.MinerIP, tc.MinerPort)
	require.NoError(t, err)
	secret := miners.TestSecret()
	info, err := tc.Driver.PairDevice(ctx, discovered, secret)
	require.NoError(t, err)
	require.True(t, info.SerialNumber != "" || info.MacAddress != "")
	opener, ok := tc.Driver.(sdk.DeviceOpener)
	require.True(t, ok)
	options := sdk.DeviceOpenOptions{SessionScope: make([]byte, 32)}

	for _, action := range actions {
		t.Run(action.name, func(t *testing.T) {
			execute := func(id string, open func() (sdk.NewDeviceResult, error)) int {
				t.Helper()
				before := roundTrips()
				result, err := open()
				require.NoError(t, err, id)
				defer result.Device.Close(ctx)
				action.run(t, result.Device, ctx)
				return roundTrips() - before
			}

			legacy := execute("legacy", func() (sdk.NewDeviceResult, error) {
				return tc.Driver.NewDevice(ctx, "legacy", info, secret)
			})
			command := execute("command", func() (sdk.NewDeviceResult, error) {
				return opener.OpenDevice(ctx, "command", info, secret, options)
			})
			t.Logf("firmware requests: legacy %d, command %d", legacy, command)
			require.Less(t, command, legacy)
			if action.commandRequests > 0 {
				require.Equal(t, action.commandRequests, command, "command firmware request count")
			}
		})
	}
}
