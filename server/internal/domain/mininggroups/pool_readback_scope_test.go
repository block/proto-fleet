package mininggroups

import (
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestPoolReadbackIncludesGroupStepBoards(t *testing.T) {
	for _, action := range []string{"start", actionReplacePools} {
		t.Run(action, func(t *testing.T) {
			ctx, f := newIdleRetryFixture(t)
			service, saved, firmware := newConfirmedSharedBoardApplication(t, ctx, f)
			reviewer := poolapplications.NewReviewer(f.service.pools, sharedCapabilities{})
			checker := poolapplications.NewChecker(f.conn, reviewer, firmware, f.service.secrets, f.service.pools)
			service.WithChecker(checker)
			require.NoError(t, f.service.ExecutePoolConfiguration(ctx, f.target.OrganizationID, saved.Operation.ID, f.target.DeviceID))
			var selected int64
			var snapshot string
			require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT i.hashboard_id,t.group_snapshot_id FROM pool_configuration_operation_target t JOIN hashboard_installation i ON i.id=t.target_id WHERE t.organization_id=$1 AND t.operation_id=$2`, f.target.OrganizationID, saved.Operation.ID).Scan(&selected, &snapshot))
			macs := []string{historicalBoardMAC, "02:00:00:00:00:03"}
			var targets []poolconfigurations.AssignmentTarget
			for i, mac := range macs {
				var board, installation int64
				require.NoError(t, f.conn.QueryRowContext(ctx, `INSERT INTO hashboard(org_id,first_seen_at,last_seen_at) VALUES($1,now(),now()) RETURNING id`, f.target.OrganizationID).Scan(&board))
				require.NoError(t, f.conn.QueryRowContext(ctx, `INSERT INTO hashboard_installation(hashboard_id,module_id,position,installed_at,last_seen_at,site_id,metadata)
 SELECT $1,module_id,$4,now(),now(),site_id,jsonb_build_object('macAddress',$3::text) FROM hashboard_installation WHERE hashboard_id=$2 AND removed_at IS NULL RETURNING id`, board, selected, mac, i+2).Scan(&installation))
				_, err := f.conn.ExecContext(ctx, `UPDATE hashboard_slot SET hashboard_id=$1,occupancy='occupied' WHERE module_id=(SELECT module_id FROM hashboard_installation WHERE id=$2) AND position=$3`, board, installation, i+2)
				require.NoError(t, err)
				targets = append(targets, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installation})
				if i == 0 {
					_, err = f.conn.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at)
 SELECT organization_id,target_kind,$1,device_id,configuration_id,revision_id,1,now() FROM pool_configuration_assignment WHERE organization_id=$2 AND target_id=$3 AND target_kind='hashboard_installation'`, installation, f.target.OrganizationID, saved.Operation.Targets[0].ID)
					require.NoError(t, err)
					_, err = f.conn.ExecContext(ctx, `INSERT INTO pool_configuration_board_intent(organization_id,installation_id,device_id,hashboard_id,mac_address,group_snapshot_id,adopted_at) VALUES($1,$2,$3,$4,$5,$6,now())`, f.target.OrganizationID, installation, f.target.DeviceID, board, mac, snapshot)
					require.NoError(t, err)
				}
			}
			publishSharedBoardInventory(t, ctx, f)
			// This fixture creates inventory directly; settle its placement transition
			// so scheduled observations can publish evidence for the current owner.
			_, err := f.conn.ExecContext(ctx, `UPDATE pool_lifecycle_transition SET state='superseded' WHERE device_id=$1`, f.target.DeviceID)
			require.NoError(t, err)
			group := sdk.MiningGroup{ID: "configured", Revision: 1, MACs: []string{"02:00:00:00:00:01", historicalBoardMAC}, Pools: []sdk.MiningGroupPool{{ID: 1, URL: "stratum+tcp://pool.example:3333", Username: "worker", Enabled: true}}}
			if action == actionReplacePools {
				group.Pools = nil
			}
			firmware.snapshot.Groups = []sdk.MiningGroup{{ID: "default", Revision: 1, MACs: []string{macs[1]}}, group}
			bindings, err := encode(map[string]binding{"configured": {ConfigID: snapshot, Configured: true}})
			require.NoError(t, err)
			_, err = f.conn.ExecContext(ctx, `UPDATE container_mining_group_state SET bindings=$1 WHERE device_id=$2`, bindings, f.target.DeviceID)
			require.NoError(t, err)
			f.reconcile(t, ctx)
			journal := f.state(t)
			require.True(t, journal.Step.Valid)
			var step savedStep
			require.NoError(t, decode(journal.Step.RawMessage, &step))
			require.Contains(t, step.AffectedMACs, historicalBoardMAC)

			assertStatuses := func(t *testing.T, affected, unrelated string) {
				t.Helper()
				readings, err := service.ReadDevicePools(ctx, "", targets)
				require.NoError(t, err)
				require.Len(t, readings, 2)
				require.Equal(t, affected, readings[0].ResultCode, "a group-wide step must include its unselected member")
				require.Equal(t, unrelated, readings[1].ResultCode, "an unrelated board must retain its own status when scope is known")
				for i, target := range targets {
					configID := ""
					if i == 0 {
						configID = saved.Configuration.ID
					}
					checked, err := service.CheckConfiguration(ctx, "", configID, target)
					require.NoError(t, err)
					require.Equal(t, []string{affected, unrelated}[i], checked.ResultCode)
				}
				require.NoError(t, checker.CheckControllerPools(ctx, f.target.DeviceID))
				for i, target := range targets {
					var code string
					require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT result_code FROM pool_hashboard_readback WHERE installation_id=$1`, target.ID).Scan(&code))
					require.Equal(t, []string{affected, unrelated}[i], code, "scheduled readback must use the same board write scope")
				}
				observation, err := f.service.queries.GetPoolConfigurationObservation(ctx, sqlc.GetPoolConfigurationObservationParams{OrganizationID: f.target.OrganizationID, TargetKind: targets[0].Kind, TargetID: targets[0].ID, AssignmentVersion: 1})
				require.NoError(t, err)
				require.Equal(t, affected, observation.ResultCode)
			}
			assertStatuses(t, "update_in_progress", "")
			_, err = f.conn.ExecContext(ctx, `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress',$2::text) WHERE id=$1`, targets[1].ID, historicalBoardMAC)
			require.NoError(t, err)
			assertStatuses(t, "update_in_progress", "update_in_progress")
			_, err = f.conn.ExecContext(ctx, `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress',$2::text) WHERE id=$1`, targets[1].ID, macs[1])
			require.NoError(t, err)
			partial, err := encode(savedStep{AffectedMACs: []string{historicalBoardMAC, "missing-board"}})
			require.NoError(t, err)
			// Unreadable, absent, or unmapped step scope must not hide a running write.
			for _, raw := range []string{`{"affected_macs":42}`, `{}`, `{"affected_macs":null}`, `{"affected_macs":["missing-board"]}`, string(partial)} {
				_, err = f.conn.ExecContext(ctx, `UPDATE container_mining_group_state SET step=$2::jsonb WHERE device_id=$1`, f.target.DeviceID, raw)
				require.NoError(t, err)
				assertStatuses(t, "update_in_progress", "update_in_progress")
			}
			for _, request := range []sdk.MiningGroupRequest{
				{Action: "create", ConfigID: snapshot},
				{Action: "remove", GroupID: "empty", Revision: 1},
			} {
				t.Run(request.Action, func(t *testing.T) {
					require.NoError(t, f.service.prepareStep(ctx, f.service.queries, journal, request, snapshot, "Test empty group step"))
					var emptyStep savedStep
					require.NoError(t, decode(f.state(t).Step.RawMessage, &emptyStep))
					require.NotNil(t, emptyStep.AffectedMACs, "empty group scope must be explicit")
					require.Empty(t, emptyStep.AffectedMACs)
					expected := ""
					if action == actionReplacePools {
						expected = "settings_differ"
					}
					assertStatuses(t, expected, "")
					assignments, err := service.GetBoardAssignments(ctx, "", poolconfigurations.BoardSelection{HashboardIDs: []int64{selected}})
					require.NoError(t, err)
					require.Len(t, assignments.Assignments, 1)
					require.Equal(t, "applying", assignments.Assignments[0].State)
				})
			}
		})
	}
}
