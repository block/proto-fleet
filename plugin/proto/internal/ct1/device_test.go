package ct1

import (
	"testing"

	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestCloseReleasesLeaseAndKeepsSharedConnectionUsable(t *testing.T) {
	ctx := t.Context()
	controller := startHAServer(t, "a", "b")
	controller.primary.Store(true)
	info := sdk.DeviceInfo{Endpoints: []sdk.DeviceEndpoint{controller.endpoint}}
	connections, closeConnections, err := OpenControllerConnections(info, sdk.UsernamePassword{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeConnections()) })

	releases := 0
	command := OpenWithConnections("command", info, connections, func() error {
		releases++
		return nil
	})
	telemetry := OpenWithConnections("telemetry", info, connections, closeConnections)
	_, _, err = command.DescribeDevice(ctx)
	require.NoError(t, err)

	require.NoError(t, command.Close(ctx))
	require.Equal(t, 1, releases)

	observed, _, err := telemetry.DescribeDevice(ctx)
	require.NoError(t, err)
	require.Equal(t, "v1-a", observed.FirmwareVersion)
}
