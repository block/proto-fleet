package miners_test

import (
	"context"
	"testing"

	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/block/proto-fleet/tests/plugin-contract/miners"
	"github.com/stretchr/testify/require"
)

type commandSetupCase struct {
	name string
	run  func(sdk.Device, context.Context) error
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
				require.NoError(t, action.run(result.Device, ctx), id)
				return roundTrips() - before
			}

			legacy := execute("legacy", func() (sdk.NewDeviceResult, error) {
				return tc.Driver.NewDevice(ctx, "legacy", info, secret)
			})
			first := execute("first command", func() (sdk.NewDeviceResult, error) {
				return opener.OpenDevice(ctx, "first", info, secret, options)
			})
			next := execute("next command", func() (sdk.NewDeviceResult, error) {
				return opener.OpenDevice(ctx, "next", info, secret, options)
			})
			t.Logf("firmware requests: legacy %d, first command %d, next command %d", legacy, first, next)
			require.Less(t, first, legacy)
			require.Less(t, next, legacy)
		})
	}
}
