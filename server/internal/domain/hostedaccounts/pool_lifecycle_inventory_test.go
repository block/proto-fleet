package hostedaccounts_test

import (
	"testing"
	"time"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestContainerPairingSkipsConfirmedEmptyModules(t *testing.T) {
	for _, occupied := range []int{3, 2, 0} {
		t.Run(map[int]string{3: "empty and populated modules", 2: "mixed slots", 0: "empty container"}[occupied], func(t *testing.T) {
			f, worker, device, _, captured, module, controller, _, parent := newContainerPairingInventoryFixture(t, true)
			if occupied < 3 {
				_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET removed_at=clock_timestamp() WHERE module_id=$1 AND position>$2 AND removed_at IS NULL`, module, occupied)
				require.NoError(t, err)
				_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_slot SET occupancy='empty',hashboard_id=NULL WHERE module_id=$1 AND position>$2`, module, occupied)
				require.NoError(t, err)
			}
			require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
			assertContainerPairingExpansion(t, f, controller, parent, captured, occupied)
			require.Zero(t, device.writes, "container expansion must not write device settings")
		})
	}
	t.Run("complete inventory with null unlocated list", func(t *testing.T) {
		f, worker, device, _, captured, _, controller, _, parent := newContainerPairingInventoryFixture(t, true)
		_, err := f.db.ExecContext(t.Context(), `UPDATE container_inventory SET unlocated_hashboards='null' WHERE device_id=$1`, controller)
		require.NoError(t, err)
		require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
		assertContainerPairingExpansion(t, f, controller, parent, captured, 3)
		require.Zero(t, device.writes)
	})
}

func TestContainerPairingPreservesBoardOwnershipWithEmptyModules(t *testing.T) {
	f, worker, device, repo, captured, module, controller, _, _ := newContainerPairingInventoryFixture(t, true)
	clientDefault, err := db.WithTransaction(t.Context(), f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(t.Context(), q, poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}, poolconfigurations.RevisionOptions{Name: "Client default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://client.example", Username: "client"}}})
	})
	require.NoError(t, err)
	var board int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND removed_at IS NULL ORDER BY position LIMIT 1`, module).Scan(&board))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, board, 0)))
	q := sqlc.New(f.db)
	for _, status := range []sqlc.PairingStatusEnum{sqlc.PairingStatusEnumUNPAIRED, sqlc.PairingStatusEnumPAIRED} {
		_, err := q.UpsertDevicePairing(t.Context(), sqlc.UpsertDevicePairingParams{DeviceID: controller, PairingStatus: status})
		require.NoError(t, err)
	}
	var parent uuid.UUID
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=0 AND state='pending'`, controller).Scan(&parent))
	publishPairingEvidence(t, f, controller, "0 seconds")
	require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
	row, err := q.GetPoolLifecycleTransition(t.Context(), parent)
	require.NoError(t, err)
	require.Equal(t, "completed", row.State)
	var hostBoards, clientBoards, total int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*),count(*) FILTER(WHERE owner_account_id=0 AND allocation_revision=0 AND configuration_id=$2),count(*) FILTER(WHERE owner_account_id=$3 AND allocation_revision=1 AND asset_id=$4 AND configuration_id=$5) FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND reason='pairing' AND pairing_cycle_id=$6`, controller, captured.ID, f.account.ID, board, clientDefault.ID, row.PairingCycleID).Scan(&total, &hostBoards, &clientBoards))
	require.Equal(t, 3, total)
	require.Equal(t, 2, hostBoards)
	require.Equal(t, 1, clientBoards)
	require.Zero(t, device.writes)
}

func TestContainerPairingBlocksUnconfirmedInventory(t *testing.T) {
	for _, scenario := range []string{"incomplete inventory with empty unlocated list", "incomplete inventory with null unlocated list", "complete inventory with unlocated board", "incomplete inventory with unlocated board", "missing slot", "unknown slot", "slot identity conflict", "stale slot", "future slot", "stale snapshot", "future snapshot", "stale module", "empty slot with board identity", "empty slot with installed board", "occupied slot without installation"} {
		t.Run(scenario, func(t *testing.T) {
			f, worker, device, _, _, module, controller, emptyModule, parent := newContainerPairingInventoryFixture(t, true)
			var query string
			switch scenario {
			case "incomplete inventory with empty unlocated list":
				query = `UPDATE container_inventory SET hashboard_inventory_complete=false,unlocated_hashboards='[]' WHERE device_id=(SELECT t.device_id FROM container_module m JOIN container_tank t ON t.id=m.tank_id WHERE m.id=$1)`
			case "incomplete inventory with null unlocated list":
				query = `UPDATE container_inventory SET hashboard_inventory_complete=false,unlocated_hashboards='null' WHERE device_id=(SELECT t.device_id FROM container_module m JOIN container_tank t ON t.id=m.tank_id WHERE m.id=$1)`
			case "complete inventory with unlocated board", "incomplete inventory with unlocated board":
				query = `UPDATE container_inventory SET hashboard_inventory_complete=$2,unlocated_hashboards='[{"serial":"unlocated","occupancy":"occupied"}]' WHERE device_id=(SELECT t.device_id FROM container_module m JOIN container_tank t ON t.id=m.tank_id WHERE m.id=$1)`
			case "missing slot":
				query = `DELETE FROM hashboard_slot WHERE module_id=$1 AND position=3`
			case "unknown slot":
				query = `UPDATE hashboard_slot SET occupancy='unknown' WHERE module_id=$1 AND position=3`
			case "slot identity conflict":
				query = `UPDATE hashboard_slot SET unavailable_reason='identity_conflict' WHERE module_id=$1 AND position=3`
			case "stale slot":
				query = `UPDATE hashboard_slot SET observed_at=observed_at-INTERVAL '1 second' WHERE module_id=$1 AND position=3`
			case "future slot":
				query = `UPDATE hashboard_slot SET observed_at=observed_at+INTERVAL '1 second' WHERE module_id=$1 AND position=3`
			case "stale snapshot", "future snapshot":
				interval := "-INTERVAL '3 minutes'"
				if scenario == "future snapshot" {
					interval = "+INTERVAL '1 minute'"
				}
				for _, statement := range []string{
					`UPDATE container_inventory SET observed_at=now()` + interval + ` WHERE device_id=$1`,
					`UPDATE container_module m SET last_seen_at=i.observed_at FROM container_tank t,container_inventory i WHERE m.tank_id=t.id AND i.device_id=t.device_id AND t.device_id=$1`,
					`UPDATE hashboard_slot s SET observed_at=m.last_seen_at FROM container_module m,container_tank t WHERE s.module_id=m.id AND m.tank_id=t.id AND t.device_id=$1`,
				} {
					_, err := f.db.ExecContext(t.Context(), statement, controller)
					require.NoError(t, err)
				}
			case "stale module":
				query = `UPDATE container_module SET last_seen_at=last_seen_at-INTERVAL '1 second' WHERE id=$1`
			case "empty slot with board identity":
				query = `UPDATE hashboard_slot SET hashboard_id=(SELECT hashboard_id FROM hashboard_installation WHERE module_id=$2 AND removed_at IS NULL ORDER BY position LIMIT 1) WHERE module_id=$1 AND position=3`
			case "empty slot with installed board":
				query = `UPDATE hashboard_slot SET occupancy='empty',hashboard_id=NULL WHERE module_id=$1 AND position=3`
				emptyModule = module
			case "occupied slot without installation":
				query = `UPDATE hashboard_slot SET occupancy='occupied',hashboard_id=(SELECT hashboard_id FROM hashboard_installation WHERE module_id=$2 AND removed_at IS NULL ORDER BY position LIMIT 1) WHERE module_id=$1 AND position=3`
			}
			if query != "" {
				args := []any{emptyModule}
				if scenario == "complete inventory with unlocated board" || scenario == "incomplete inventory with unlocated board" {
					args = append(args, scenario == "complete inventory with unlocated board")
				}
				if scenario == "empty slot with board identity" || scenario == "occupied slot without installation" {
					args = append(args, module)
				}
				_, err := f.db.ExecContext(t.Context(), query, args...)
				require.NoError(t, err)
			}
			err := worker.ProcessLifecycle(t.Context(), parent)
			require.ErrorIs(t, err, fleeterror.NewFailedPreconditionError("container inventory is incomplete or stale; waiting for confirmed slots and board ownership"))
			row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), parent)
			require.NoError(t, err)
			require.Equal(t, "pending", row.State)
			var children int
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND reason='pairing'`, controller).Scan(&children))
			require.Zero(t, children, "blocked expansion must roll back every child")
			require.Zero(t, device.writes)
		})
	}
}

func TestContainerPairingRetriesSameParentAfterInventoryRecovery(t *testing.T) {
	f, worker, device, repo, captured, _, controller, emptyModule, parent := newContainerPairingInventoryFixture(t, true)
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_slot SET occupancy='unknown' WHERE module_id=$1 AND position=3`, emptyModule)
	require.NoError(t, err)
	require.Error(t, worker.ProcessLifecycle(t.Context(), parent))
	before, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), parent)
	require.NoError(t, err)
	scope := poolconfigurations.Scope{OrganizationID: f.org}
	replacement, err := db.WithTransaction(t.Context(), f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(t.Context(), q, scope, poolconfigurations.RevisionOptions{Name: "Later default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://later.example", Username: "later"}}})
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(t.Context(), f.db, func(q sqlc.Querier) error {
		return repo.SetDefault(t.Context(), q, scope, replacement.ID, replacement.Version)
	}))
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_slot SET occupancy='empty' WHERE module_id=$1 AND position=3`, emptyModule)
	require.NoError(t, err)
	require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
	assertContainerPairingExpansion(t, f, controller, parent, captured, 3)
	require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
	assertContainerPairingExpansion(t, f, controller, parent, captured, 3)
	after, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), parent)
	require.NoError(t, err)
	require.JSONEq(t, string(before.PairingDefaults), string(after.PairingDefaults))
	require.Equal(t, before.PairingCycleID, after.PairingCycleID)
	require.Zero(t, device.writes)
}

func TestContainerPairingWaitsForUnlocatedBoardPlacement(t *testing.T) {
	f := newPoolStepUpFixture(t)
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: f.org}
	create := func(name string) poolconfigurations.Configuration {
		config, err := db.WithTransaction(t.Context(), f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
			return repo.Create(t.Context(), q, scope, poolconfigurations.RevisionOptions{Name: name, Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: name}}})
		})
		require.NoError(t, err)
		return config
	}
	captured := create("captured")
	controller := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_CONTAINER)
	var identifier string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT device_identifier FROM device WHERE id=$1`, controller).Scan(&identifier))
	telemetry, err := timescaledb.NewTelemetryStore(f.db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	at := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	board := sdk.ContainerHashboard{Serial: "pairing-unlocated-board", Occupancy: "occupied", ObservedAt: at}
	snapshot := &sdk.ContainerSnapshot{ObservedAt: at, TopologyComplete: true, UnlocatedHashboards: []sdk.ContainerHashboard{board}, Tanks: []sdk.ContainerTank{{Position: 1, TopologyComplete: true, Modules: []sdk.ContainerModule{{Position: 1, ReportedID: "pairing-module", ObservedAt: at, Hashboards: []sdk.ContainerHashboard{{Position: 1, Occupancy: "empty"}, {Position: 2, Occupancy: "empty"}, {Position: 3, Occupancy: "empty"}}}}}}}
	store := func() {
		t.Helper()
		require.NoError(t, telemetry.StoreDeviceMetrics(t.Context(), modelsV2.DeviceMetrics{DeviceIdentifier: identifier, Timestamp: snapshot.ObservedAt, Container: snapshot, Health: modelsV2.HealthHealthyActive}))
	}
	store()
	var complete bool
	var unlocated int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_inventory_complete,COALESCE(jsonb_array_length(NULLIF(unlocated_hashboards,'null'::jsonb)),0) FROM container_inventory WHERE device_id=$1`, controller).Scan(&complete, &unlocated))
	require.False(t, complete)
	require.Equal(t, 1, unlocated)
	var boardID int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_identity WHERE org_id=$1 AND kind='serial' AND value='pairing-unlocated-board'`, f.org).Scan(&boardID))
	var installations int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM hashboard_installation WHERE hashboard_id=$1`, boardID).Scan(&installations))
	require.Zero(t, installations, "the unlocated board must exist without an invented placement")
	var parent uuid.UUID
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=0 AND reason='pairing'`, controller).Scan(&parent))
	device := &poolContainer{result: sdk.MiningGroupResult{Supported: true, Enabled: true}}
	reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
	worker := poolapplications.NewWorker(f.db, repo, reviewer, poolMinerGetter{device}, cipher)
	err = worker.ProcessLifecycle(t.Context(), parent)
	require.ErrorIs(t, err, fleeterror.NewFailedPreconditionError("container inventory is incomplete or stale; waiting for confirmed slots and board ownership"))
	before, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), parent)
	require.NoError(t, err)
	require.Equal(t, "pending", before.State)
	var children int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7`, controller).Scan(&children))
	require.Zero(t, children)
	replacement := create("later")
	require.NoError(t, db.WithTransactionNoResult(t.Context(), f.db, func(q sqlc.Querier) error {
		return repo.SetDefault(t.Context(), q, scope, replacement.ID, replacement.Version)
	}))
	snapshot.ObservedAt = at.Add(time.Second)
	snapshot.TopologyComplete = true
	snapshot.UnlocatedHashboards = nil
	snapshot.Tanks[0].Modules[0].ObservedAt = snapshot.ObservedAt
	board.Position = 1
	board.ObservedAt = snapshot.ObservedAt
	snapshot.Tanks[0].Modules[0].Hashboards[0] = board
	store()
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_inventory_complete,COALESCE(jsonb_array_length(NULLIF(unlocated_hashboards,'null'::jsonb)),0) FROM container_inventory WHERE device_id=$1`, controller).Scan(&complete, &unlocated))
	require.True(t, complete)
	require.Zero(t, unlocated)
	require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
	assertContainerPairingExpansion(t, f, controller, parent, captured, 1)
	var childBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT asset_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND reason='pairing'`, controller).Scan(&childBoard))
	require.Equal(t, boardID, childBoard, "the recovered placement must retain the observed board identity")
	require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
	assertContainerPairingExpansion(t, f, controller, parent, captured, 1)
	after, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), parent)
	require.NoError(t, err)
	require.Equal(t, before.PairingCycleID, after.PairingCycleID)
	require.JSONEq(t, string(before.PairingDefaults), string(after.PairingDefaults))
	require.Zero(t, device.writes)
}

func TestContainerPairingReleasesMiningAdmissionAfterChildrenComplete(t *testing.T) {
	f, worker, device, _, _, _, controller, _, parent := newContainerPairingInventoryFixture(t, false)
	q := sqlc.New(f.db)
	assertPending := func(expected bool) {
		t.Helper()
		boards, err := q.ListDefaultReturnBoards(t.Context(), sqlc.ListDefaultReturnBoardsParams{OrganizationID: f.org})
		require.NoError(t, err)
		require.Len(t, boards, 3)
		for _, board := range boards {
			require.Equal(t, expected, board.PendingPoolWork)
		}
	}
	assertPending(true)
	require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
	assertPending(true)
	rows, err := f.db.QueryContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND reason='pairing'`, controller)
	require.NoError(t, err)
	defer rows.Close()
	var children []uuid.UUID
	for rows.Next() {
		var child uuid.UUID
		require.NoError(t, rows.Scan(&child))
		children = append(children, child)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.Len(t, children, 3)
	for _, child := range children {
		require.NoError(t, worker.ProcessLifecycle(t.Context(), child))
	}
	assertPending(false)
	require.Zero(t, device.writes, "pairing without a default must preserve device settings")
}

func newContainerPairingInventoryFixture(t *testing.T, withDefault bool) (poolStepUpFixture, *poolapplications.Worker, *poolContainer, *poolconfigurations.Repository, poolconfigurations.Configuration, int64, int64, int64, uuid.UUID) {
	t.Helper()
	f := newPoolStepUpFixture(t)
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	repo := poolconfigurations.NewRepository(cipher)
	var captured poolconfigurations.Configuration
	if withDefault {
		var err error
		captured, err = db.WithTransaction(t.Context(), f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
			return repo.Create(t.Context(), q, poolconfigurations.Scope{OrganizationID: f.org}, poolconfigurations.RevisionOptions{Name: "Captured default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://captured.example", Username: "captured"}}})
		})
		require.NoError(t, err)
	}
	module, controller := f.miningModule(t)
	_, err := f.db.ExecContext(t.Context(), `UPDATE container_inventory SET hashboard_inventory_complete=true WHERE device_id=$1`, controller)
	require.NoError(t, err)
	var emptyModule int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at) SELECT tank_id,2,first_seen_at,last_seen_at FROM container_module WHERE id=$1 RETURNING id`, module).Scan(&emptyModule))
	_, err = f.db.ExecContext(t.Context(), `INSERT INTO hashboard_slot(module_id,position,occupancy,observed_at) SELECT m.id,s.position,'empty',m.last_seen_at FROM container_module m CROSS JOIN generate_series(1,3) s(position) WHERE m.id=$1`, emptyModule)
	require.NoError(t, err)
	var parent uuid.UUID
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=0 AND reason='pairing'`, controller).Scan(&parent))
	device := &poolContainer{result: sdk.MiningGroupResult{Supported: true, Enabled: true}}
	reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
	worker := poolapplications.NewWorker(f.db, repo, reviewer, poolMinerGetter{device}, cipher)
	return f, worker, device, repo, captured, module, controller, emptyModule, parent
}

func assertContainerPairingExpansion(t *testing.T, f poolStepUpFixture, controller int64, parent uuid.UUID, captured poolconfigurations.Configuration, expected int) {
	t.Helper()
	row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), parent)
	require.NoError(t, err)
	require.Equal(t, "completed", row.State)
	var children, distinctBoards, correctPolicy, correctOwnership, installedBoards int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*),count(DISTINCT l.asset_id),count(*) FILTER(WHERE l.configuration_id=$2 AND l.revision_id=$3),count(*) FILTER(WHERE l.owner_account_id=COALESCE(a.subclient_id,a.client_id,0) AND l.allocation_revision=COALESCE(a.revision,0)),count(*) FILTER(WHERE EXISTS(SELECT 1 FROM hashboard_installation i WHERE i.hashboard_id=l.asset_id AND i.device_id=l.device_id AND i.removed_at IS NULL)) FROM pool_lifecycle_transition l LEFT JOIN hosted_account_asset a ON a.organization_id=l.organization_id AND a.kind=l.asset_kind AND a.asset_id=l.asset_id WHERE l.device_id=$1 AND l.asset_kind=7 AND l.reason='pairing'`, controller, captured.ID, captured.RevisionID).Scan(&children, &distinctBoards, &correctPolicy, &correctOwnership, &installedBoards))
	require.Equal(t, expected, children)
	require.Equal(t, expected, distinctBoards)
	require.Equal(t, expected, installedBoards, "each child must target a current board in this container")
	require.Equal(t, expected, correctPolicy, "each board must retain the captured default")
	require.Equal(t, expected, correctOwnership, "each board must retain its current ownership and revision")
}
