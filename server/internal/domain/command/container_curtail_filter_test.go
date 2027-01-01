package command_test

import (
	"strings"
	"testing"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/curtailment/models"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/stretchr/testify/require"
)

func TestContainerCurtailFilterRefusesOnlyWhatFleetCannotRestore(t *testing.T) {
	const (
		v23 = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V23
		v24 = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V24
		v25 = gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V25
	)
	conn, dbs, user := setupRetentionTest(t)
	var protocolResults []bool
	registry := control.NewRegistry().WithProtocolObserver(func(compatible bool) { protocolResults = append(protocolResults, compatible) })
	filter := command.NewContainerCurtailFilter(conn, registry)
	for name, tc := range map[string]struct {
		groups       bool
		version      string
		remote       bool
		disconnected bool
		node         gatewaypb.CommandProtocolVersion
		standby      gatewaypb.CommandProtocolVersion
		notReady     bool
		refusal      string
	}{
		"direct":                            {version: "0.2.30"},
		"groups on the first safe release":  {groups: true, version: "0.2.36"},
		"groups on an unknown version":      {groups: true},
		"groups on an older release":        {groups: true, version: "0.2.35", refusal: "the controller software needs an update to 0.2.36 or later before the next event"},
		"current node":                      {remote: true, node: v25},
		"older node":                        {remote: true, node: v24, refusal: "the Fleet Node needs an update before the next event"},
		"disconnected node stays retryable": {remote: true, disconnected: true},
		"standby that can restore":          {remote: true, node: v25, standby: v24},
		"standby that cannot restore":       {remote: true, node: v25, standby: v23, refusal: "the standby Fleet Node needs an update before the next event"},
		"standby that cannot take over":     {remote: true, node: v25, standby: v23, notReady: true},
	} {
		t.Run(name, func(t *testing.T) {
			protocolResults = nil
			identifier, deviceID, _ := seedTankController(t, conn, dbs, user.OrganizationID)
			_, err := conn.ExecContext(t.Context(), `UPDATE discovered_device SET firmware_version=$2 WHERE device_identifier=$1`, identifier, tc.version)
			require.NoError(t, err)
			_, err = conn.ExecContext(t.Context(), `UPDATE device SET custom_name='CT1 North' WHERE id=$1`, deviceID)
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
				if tc.standby != 0 {
					_, other, _ := seedTankController(t, conn, dbs, user.OrganizationID)
					standby := bindTankControllerToFleetNode(t, conn, user.OrganizationID, other)
					_, err := conn.ExecContext(t.Context(), `INSERT INTO fleet_node_ha_pair(org_id,active_node_id,standby_node_id,standby_ready) VALUES($1,$2,$3,$4)`, user.OrganizationID, node, standby, !tc.notReady)
					require.NoError(t, err)
					stream, err := registry.RegisterAuthenticated(standby, "standby", tc.standby)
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
			require.Equal(t, strings.Contains(tc.refusal, "Fleet Node"), len(protocolResults) == 1)
			protocolResults = nil
			containers, err := filter.ContainerCurtailReadiness(t.Context(), in.OrganizationID, in.DeviceIdentifiers)
			require.NoError(t, err)
			require.Equal(t, map[string]models.ContainerCurtailReadiness{identifier: {Name: "CT1 North", Refusal: tc.refusal}}, containers)
			require.Empty(t, protocolResults, "a preview is not a refused command")
			// A container that is already off must always be able to restart.
			in.CommandType = commandtype.Uncurtail
			out, err = filter.Apply(t.Context(), in)
			require.NoError(t, err)
			require.Equal(t, in.DeviceIdentifiers, out.Kept)
		})
	}
}
