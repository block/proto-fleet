package command_test

import (
	"testing"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/stretchr/testify/require"
)

func TestContainerCurtailFilterRefusesOnlyWhatFleetCannotRestore(t *testing.T) {
	const (
		v23 = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V23
		v24 = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V24
	)
	conn, dbs, user := setupRetentionTest(t)
	registry := control.NewRegistry()
	filter := command.NewContainerCurtailFilter(conn, registry)
	for name, tc := range map[string]struct {
		groups       bool
		version      string
		remote       bool
		disconnected bool
		node         gatewaypb.CommandProtocolVersion
		refusal      string
	}{
		"direct":                            {version: "0.2.30"},
		"groups on the first safe release":  {groups: true, version: "0.2.36"},
		"groups on a later release":         {groups: true, version: "v0.2.43"},
		"groups on a development build":     {groups: true, version: "dev"},
		"groups on an unknown version":      {groups: true},
		"groups on an older release":        {groups: true, version: "0.2.35", refusal: "update the controller software to 0.2.36"},
		"groups on a release candidate":     {groups: true, version: "0.2.36-rc.1", refusal: "update the controller software"},
		"current node":                      {remote: true, node: v24},
		"older node":                        {remote: true, node: v23, refusal: "update the Fleet Node"},
		"disconnected node stays retryable": {remote: true, disconnected: true},
	} {
		t.Run(name, func(t *testing.T) {
			identifier, deviceID, _ := seedTankController(t, conn, dbs, user.OrganizationID)
			_, err := conn.ExecContext(t.Context(), `UPDATE discovered_device SET firmware_version=$2 WHERE device_identifier=$1`, identifier, tc.version)
			require.NoError(t, err)
			_, err = conn.ExecContext(t.Context(), `INSERT INTO container_mining_group_state(device_id,organization_id,observed) VALUES($1,$2,jsonb_build_object('enabled',$3::boolean))
				ON CONFLICT(device_id) DO UPDATE SET observed=EXCLUDED.observed`, deviceID, user.OrganizationID, tc.groups)
			require.NoError(t, err)
			if tc.remote {
				node := bindTankControllerToFleetNode(t, conn, user.OrganizationID, deviceID)
				if !tc.disconnected {
					stream, err := registry.RegisterAuthenticated(node, "session", tc.node)
					require.NoError(t, err)
					defer stream.Unregister()
				}
			}
			rig := dbs.CreateDevice(user.OrganizationID, "proto").ID
			in := command.CommandFilterInput{CommandType: commandtype.Curtail, OrganizationID: user.OrganizationID, DeviceIdentifiers: []string{rig, identifier}}
			out, err := filter.Apply(t.Context(), in)
			require.NoError(t, err)
			if tc.refusal == "" {
				require.Equal(t, in.DeviceIdentifiers, out.Kept)
				require.Empty(t, out.Skipped)
			} else {
				require.Equal(t, []string{rig}, out.Kept)
				require.Len(t, out.Skipped, 1)
				require.Equal(t, command.CurtailUnsupportedFilterName, out.Skipped[0].FilterName, "the reconciler must not retry this")
				require.Contains(t, out.Skipped[0].Reason, tc.refusal)
			}
			// A container that is already off must always be able to restart.
			in.CommandType = commandtype.Uncurtail
			out, err = filter.Apply(t.Context(), in)
			require.NoError(t, err)
			require.Equal(t, in.DeviceIdentifiers, out.Kept)
		})
	}
}
