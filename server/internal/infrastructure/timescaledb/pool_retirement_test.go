package timescaledb

import (
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

// Board pool assignments follow the physical board. Module identity, module
// position and slot changes on the same controller keep the assignment, and so
// does a board that is absent from inventory. Only installation on another
// controller retires it.
func TestInventoryRetiresPoolAssignmentsOnlyWhenBoardMovesToAnotherController(t *testing.T) {
	retiredScenarios := map[string]bool{"cross-controller move": true, "cross-controller board move": true, "board removed then moved": true, "rollback": true}
	for _, scenario := range []string{"unchanged", "board removed", "board removed and returned", "board removed then moved", "MAC changed", "module removed", "module moved", "module moved and returned", "module ID changed", "module ID changed and restored", "module ID blank and restored", "slot changed", "cross-controller move", "cross-controller board move", "conflicting controller", "stale snapshot", "incomplete snapshot", "rollback"} {
		t.Run(scenario, func(t *testing.T) {
			r, other := replacementControllers(t)
			r.base = r.base.Add(-5 * time.Minute)
			placed := func(at time.Time, position int32, reportedID string, slot int32, mac string) *sdk.ContainerSnapshot {
				board := identifiedBoard(at, "board-a")
				board.MACAddress = mac
				board.Position = slot
				return modulePSUSnapshot(at, sdk.ContainerTank{Position: 1, Modules: []sdk.ContainerModule{confirmedModule(at, position, reportedID, board)}})
			}
			snapshot := func(at time.Time, position int32, mac string) *sdk.ContainerSnapshot {
				return placed(at, position, "psu-a", 1, mac)
			}
			require.NoError(t, r.store(t, snapshot(r.base, 1, "02:00:00:00:00:01")))
			board := r.boardID(t, "board-a")
			cfg, err := testutil.GetTestConfig()
			require.NoError(t, err)
			secrets, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: cfg.ServiceMasterKey})
			require.NoError(t, err)
			repo := poolconfigurations.NewRepository(secrets)
			scope := poolconfigurations.Scope{OrganizationID: r.orgID}
			var config poolconfigurations.Configuration
			op, err := db.WithTransaction(t.Context(), r.db, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
				c, err := repo.Create(t.Context(), q, scope, poolconfigurations.RevisionOptions{Name: "Assigned", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: "worker"}}})
				if err != nil {
					return poolconfigurations.Operation{}, err
				}
				config = c
				return repo.Assign(t.Context(), q, scope, 1, c.ID, c.RevisionID, []poolconfigurations.AssignmentChange{{Target: poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetHashboard, ID: board, DeviceID: r.deviceID}}})
			})
			require.NoError(t, err)
			at := r.base.Add(time.Second)
			next := snapshot(at, 1, "02:00:00:00:00:01")
			switch scenario {
			case "board removed", "board removed and returned", "board removed then moved":
				next.Tanks[0].Modules[0].Hashboards = []sdk.ContainerHashboard{{Position: 1, Occupancy: "empty"}}
			case "MAC changed":
				next = snapshot(at, 1, "02:00:00:00:00:99")
			case "module removed":
				next.Tanks[0].Modules = nil
			case "stale snapshot":
				next = snapshot(r.base.Add(-time.Second), 2, "02:00:00:00:00:01")
			case "incomplete snapshot":
				next.TopologyComplete = false
				next.Tanks[0].Modules = nil
			case "cross-controller move", "cross-controller board move", "rollback":
				next = snapshot(r.base.Add(sdk.ContainerReadingMaxAge+time.Second), 1, "02:00:00:00:00:01")
				if scenario == "cross-controller board move" {
					next.Tanks[0].Modules[0].ReportedID = "destination-psu"
				}
			case "module moved", "module moved and returned":
				next = snapshot(at, 2, "02:00:00:00:00:01")
			case "module ID changed", "module ID changed and restored":
				next = placed(at, 1, "psu-b", 1, "02:00:00:00:00:01")
			case "module ID blank and restored":
				next = placed(at, 1, "", 1, "02:00:00:00:00:01")
			case "slot changed":
				next = placed(at, 1, "psu-a", 2, "02:00:00:00:00:01")
			}
			if scenario == "rollback" {
				tx, err := r.db.BeginTx(t.Context(), nil)
				require.NoError(t, err)
				defer tx.Rollback()
				require.NoError(t, storeContainerInventory(t.Context(), sqlc.New(tx), other.device, next))
				var retired bool
				require.NoError(t, tx.QueryRowContext(t.Context(), `SELECT retired_at IS NOT NULL FROM pool_configuration_assignment WHERE target_kind='hashboard' AND target_id=$1`, board).Scan(&retired))
				require.True(t, retired)
				require.NoError(t, tx.Rollback())
			} else if scenario == "cross-controller move" || scenario == "cross-controller board move" || scenario == "conflicting controller" {
				require.NoError(t, other.store(t, next))
			} else {
				require.NoError(t, r.store(t, next))
			}
			switch scenario {
			case "board removed", "module removed":
				var open int
				require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT count(*) FROM hashboard_installation WHERE hashboard_id=$1 AND removed_at IS NULL`, board).Scan(&open))
				require.Zero(t, open, "the fixture must close the board's installation")
			case "module moved and returned", "module ID changed and restored", "module ID blank and restored", "board removed and returned":
				require.NoError(t, r.store(t, snapshot(at.Add(time.Second), 1, "02:00:00:00:00:01")))
			case "board removed then moved":
				require.NoError(t, other.store(t, snapshot(r.base.Add(sdk.ContainerReadingMaxAge+time.Second), 1, "02:00:00:00:00:01")))
			}
			var retired bool
			var version int64
			require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT retired_at IS NOT NULL,version FROM pool_configuration_assignment WHERE target_kind='hashboard' AND target_id=$1`, board).Scan(&retired, &version))
			switch scenario {
			case "module ID changed", "module ID changed and restored", "module ID blank and restored", "slot changed", "board removed and returned":
				var installations int
				require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT count(*) FROM hashboard_installation WHERE hashboard_id=$1`, board).Scan(&installations))
				require.Greater(t, installations, 1, "the fixture must replace the board's installation")
			}
			wantRetired := retiredScenarios[scenario] && scenario != "rollback"
			require.Equal(t, wantRetired, retired)
			wantVersion := int64(1)
			wantState := "pending"
			if wantRetired {
				wantVersion = 2
				wantState = "superseded"
			}
			require.Equal(t, wantVersion, version, "retirement advances the generation exactly once")
			result, err := repo.GetOperation(t.Context(), sqlc.New(r.db), scope, op.ID)
			require.NoError(t, err)
			require.Equal(t, wantState, result.Targets[0].State)
			if wantRetired {
				// The retired board row takes the board's new controller when the
				// board is assigned again there.
				_, err = db.WithTransaction(t.Context(), r.db, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
					return repo.Assign(t.Context(), q, scope, 1, config.ID, config.RevisionID, []poolconfigurations.AssignmentChange{{Target: poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetHashboard, ID: board, DeviceID: other.deviceID}, ExpectedVersion: version}})
				})
				require.NoError(t, err)
				var device int64
				require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT device_id,version FROM pool_configuration_assignment WHERE target_kind='hashboard' AND target_id=$1 AND retired_at IS NULL`, board).Scan(&device, &version))
				require.Equal(t, other.deviceID, device)
				require.Equal(t, wantVersion+1, version)
			}
		})
	}
}
