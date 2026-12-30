package fleetinventory_test

import (
	"fmt"
	"testing"
	"time"

	telemetry "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	sdk "github.com/block/proto-fleet/server/sdk/v1"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestPoolConfigurationFilterAndSort(t *testing.T) {
	infra := testutil.InitializeDBServiceInfrastructure(t)
	user := infra.DatabaseService.CreateSuperAdminUser()
	org := user.OrganizationID
	db := infra.ServiceProvider.DB
	ctx := t.Context()
	miners := infra.DatabaseService.CreateTestMiners(org, 4, "https://192.0.2.1:80")
	_, err := db.ExecContext(ctx, `UPDATE discovered_device SET device_class=1 WHERE org_id=$1`, org)
	require.NoError(t, err)
	for _, config := range []struct{ id, name string }{{"z", "Zebra"}, {"a", "alpha"}, {"b", "Beta"}} {
		_, err := db.ExecContext(ctx, `INSERT INTO pool_configuration(configuration_id,organization_id,name) VALUES($1,$2,$3)`, config.id, org, config.name)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_revision(revision_id,organization_id,configuration_id,number,slots)
   VALUES($1,$2,$1,1,'[{"id":"primary","url":"stratum+tcp://pool:3333","username":"worker","worker_template":"","password_ciphertext":"encrypted","has_password":false}]')`, config.id, org)
		require.NoError(t, err)
	}
	for index, config := range []string{"z", "a", "b"} {
		_, err := db.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at)
   SELECT org_id,'device',id,id,$1,$1,1,now() FROM device WHERE org_id=$2 AND device_identifier=$3`, config, org, miners[index])
		require.NoError(t, err)
	}
	service := fleetinventory.NewService(sqlc.New(db))
	scopes := []fleetinventory.Scope{{OrgWide: true}}
	for _, tc := range []struct {
		name       string
		descending bool
		configs    []string
		want       []string
	}{
		{"ascending across pages", false, nil, []string{miners[1], miners[2], miners[0], miners[3]}},
		{"descending keeps missing last", true, nil, []string{miners[0], miners[2], miners[1], miners[3]}},
		{"multiple configurations", false, []string{"z", "a"}, []string{miners[1], miners[0]}},
		{"unknown configuration", false, []string{"missing"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PageSize: 1, Sort: pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION, Descending: tc.descending, PoolConfigurationIds: tc.configs}
			var got []string
			for {
				result, err := service.List(ctx, org, request, scopes)
				require.NoError(t, err)
				require.EqualValues(t, len(tc.want), result.TotalCount)
				for _, item := range result.Items {
					got = append(got, item.DeviceIdentifier)
				}
				if result.NextPageToken == "" {
					break
				}
				request.PageToken = result.NextPageToken
			}
			require.Equal(t, tc.want, got)
		})
	}

	_, err = db.ExecContext(ctx, `UPDATE pool_configuration SET archived=true WHERE organization_id=$1 AND configuration_id='z'`, org)
	require.NoError(t, err)
	archived, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"z"}}, scopes)
	require.NoError(t, err)
	require.Zero(t, archived.TotalCount)
	_, err = db.ExecContext(ctx, `UPDATE pool_configuration SET archived=false WHERE organization_id=$1 AND configuration_id='z'`, org)
	require.NoError(t, err)

	var accountID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO hosted_account(account_id,organization_id,parent_id,depth,name,capabilities) SELECT 'private-owner',$1,id,1,'Private owner',1 FROM hosted_account WHERE organization_id=$1 AND depth=0 RETURNING id`, org).Scan(&accountID))
	_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration(configuration_id,organization_id,account_id,name) VALUES('private',$1,$2,'Private')`, org, accountID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_revision(revision_id,organization_id,configuration_id,number,slots)
    SELECT 'private',organization_id,'private',1,slots FROM pool_configuration_revision WHERE organization_id=$1 AND revision_id='z'`, org)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_operation(operation_id,organization_id,configuration_id,revision_id,actor_id) VALUES('private',$1,'private','private',1)`, org)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,operation_id,version)
    SELECT org_id,'device',id,id,'private','private','private',1 FROM device WHERE org_id=$1 AND device_identifier=$2`, org, miners[3])
	require.NoError(t, err)
	private, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"private"}}, scopes)
	require.NoError(t, err)
	require.Zero(t, private.TotalCount)

	container := infra.DatabaseService.CreateTestMiners(org, 1, "https://192.0.3.1:80")[0]
	_, err = db.ExecContext(ctx, `UPDATE discovered_device SET device_class=2 WHERE device_identifier=$1`, container)
	require.NoError(t, err)
	metrics, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, metrics.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: container, Timestamp: now, Container: &sdk.ContainerSnapshot{
		ObservedAt: now, TopologyComplete: true, Tanks: []sdk.ContainerTank{{Position: 1, Modules: []sdk.ContainerModule{{Position: 1, ObservedAt: now, Hashboards: []sdk.ContainerHashboard{
			{Position: 1, Occupancy: "occupied", MACAddress: "aa:bb:cc:dd:ee:01", ObservedAt: now},
			{Position: 2, Occupancy: "occupied", MACAddress: "aa:bb:cc:dd:ee:02", ObservedAt: now},
		}}}}},
	}}))
	for position, config := range []string{"a", "b"} {
		_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at)
    SELECT d.org_id,'hashboard_installation',i.id,d.id,$1,$1,1,now() FROM hashboard_installation i JOIN device d ON d.id=i.device_id
    WHERE d.device_identifier=$2 AND i.removed_at IS NULL AND i.position=$3`, config, container, position+1)
		require.NoError(t, err)
	}
	for _, config := range []string{"a", "b"} {
		result, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{config}}, scopes)
		require.NoError(t, err)
		require.EqualValues(t, 2, result.TotalCount, "a module matches any assigned board configuration")
		require.Len(t, result.Items, 2)
	}
	result, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, Sort: pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION}, scopes)
	require.NoError(t, err)
	require.Equal(t, pb.EntityKind_ENTITY_KIND_MODULE, result.Items[2].Ref.Kind, "mixed configurations sort between Beta and Zebra")

	for _, pendingOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending activation intent only=%t", pendingOnly), func(t *testing.T) {
			tx, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = tx.Rollback() })
			if pendingOnly {
				_, err = tx.ExecContext(ctx, `UPDATE pool_configuration SET name='Aardvark' WHERE organization_id=$1 AND configuration_id='z'`, org)
				require.NoError(t, err)
				_, err = tx.ExecContext(ctx, `UPDATE pool_configuration_assignment SET retired_at=now(),version=version+1 WHERE organization_id=$1 AND target_kind='hashboard_installation'`, org)
				require.NoError(t, err)
				_, err = tx.ExecContext(ctx, `DELETE FROM hashboard_slot WHERE module_id=$1`, result.Items[2].Ref.Id)
				require.NoError(t, err)
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO mining_group_request(organization_id,request_id,device_id,fingerprint)
        SELECT org_id,'00000000-0000-0000-0000-000000000001',id,'pending-test' FROM device WHERE device_identifier=$1`, container)
			require.NoError(t, err)
			_, err = tx.ExecContext(ctx, `INSERT INTO mining_group_pool_handoff(organization_id,operation_id,device_id,captured,completed_at,placement_pending)
        SELECT org_id,'00000000-0000-0000-0000-000000000001',id,'{"PartialTransfer":true}',now(),true FROM device WHERE device_identifier=$1`, container)
			require.NoError(t, err)
			_, err = tx.ExecContext(ctx, `INSERT INTO pool_configuration_group_snapshot(snapshot_id,organization_id,device_id,configuration_id,revision_id,slots)
        SELECT 'pending-z',d.org_id,d.id,'z','z',rev.slots FROM device d JOIN pool_configuration_revision rev ON rev.organization_id=d.org_id AND rev.revision_id='z' WHERE d.device_identifier=$1`, container)
			require.NoError(t, err)
			_, err = tx.ExecContext(ctx, `INSERT INTO activation_pool_board_intent(organization_id,device_id,hashboard_id,operation_id,snapshot_id,mac_address,serial,account_id,ownership_revision)
        SELECT d.org_id,d.id,i.hashboard_id,'00000000-0000-0000-0000-000000000001','pending-z','aa:bb:cc:dd:ee:01','pending-board',0,0
        FROM hashboard_installation i JOIN device d ON d.id=i.device_id WHERE d.device_identifier=$1 AND i.position=1 AND i.removed_at IS NULL`, container)
			require.NoError(t, err)
			q := sqlc.New(tx)
			shown, err := q.ListPendingActivationBoardAssignments(ctx, sqlc.ListPendingActivationBoardAssignmentsParams{OrganizationID: org, ModuleIds: []int64{result.Items[2].Ref.Id}})
			require.NoError(t, err)
			require.Len(t, shown, 1)
			require.Equal(t, "z", shown[0].ConfigurationID)
			scoped := fleetinventory.NewService(q)
			assertCount := func(config string, want int64) {
				t.Helper()
				filtered, err := scoped.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{config}}, scopes)
				require.NoError(t, err)
				require.EqualValues(t, want, filtered.TotalCount)
			}
			assertCount("z", 2)
			assertCount("a", 1) // Pending z overrides any stale mapped a assignment.
			if !pendingOnly {
				assertCount("b", 2)
			}
			if pendingOnly {
				for _, descending := range []bool{false, true} {
					request := &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, Sort: pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION, Descending: descending, PageSize: 1}
					var ordered []*pb.InventoryItem
					for {
						page, err := scoped.List(ctx, org, request, scopes)
						require.NoError(t, err)
						ordered = append(ordered, page.Items...)
						if page.NextPageToken == "" {
							break
						}
						request.PageToken = page.NextPageToken
					}
					moduleIndex, betaIndex := -1, -1
					for i, item := range ordered {
						if item.Ref.Kind == pb.EntityKind_ENTITY_KIND_MODULE {
							moduleIndex = i
						}
						if item.DeviceIdentifier == miners[2] {
							betaIndex = i
						}
					}
					require.NotEqual(t, -1, moduleIndex)
					require.NotEqual(t, -1, betaIndex)
					require.Equal(t, miners[3], ordered[len(ordered)-1].DeviceIdentifier, "pending intent is configured, not missing")
					if descending {
						require.Greater(t, moduleIndex, betaIndex)
					} else {
						require.Less(t, moduleIndex, betaIndex)
					}
				}
			}
			if pendingOnly {
				_, err = tx.ExecContext(ctx, `INSERT INTO hosted_account_asset(organization_id,kind,asset_id,device_id,hashboard_id,client_id)
        SELECT d.org_id,7,i.hashboard_id,d.id,i.hashboard_id,$1 FROM hashboard_installation i JOIN device d ON d.id=i.device_id
        WHERE d.device_identifier=$2 AND i.position=1 AND i.removed_at IS NULL`, accountID, container)
				require.NoError(t, err)
				assertCount("z", 1) // A customer's retained intent is not operator-visible.
			}
			if !pendingOnly {
				_, err = tx.ExecContext(ctx, `UPDATE pool_configuration SET archived=true WHERE organization_id=$1 AND configuration_id='z'`, org)
				require.NoError(t, err)
				assertCount("z", 0)
				assertCount("a", 1) // Archiving pending intent must not revive the stale assignment.
			}
			require.NoError(t, tx.Rollback())
		})
	}

	t.Run("customer boards do not change the displayed operator sort label", func(t *testing.T) {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = tx.Rollback() })
		_, err = tx.ExecContext(ctx, `INSERT INTO hosted_account_asset(organization_id,kind,asset_id,device_id,hashboard_id,client_id)
      SELECT d.org_id,7,i.hashboard_id,d.id,i.hashboard_id,$1 FROM hashboard_installation i JOIN device d ON d.id=i.device_id
      WHERE d.device_identifier=$2 AND i.position=2 AND i.removed_at IS NULL`, accountID, container)
		require.NoError(t, err)
		// Stale operator intent on a customer board must not enter the match set.
		_, err = tx.ExecContext(ctx, `UPDATE pool_configuration_assignment SET retired_at=NULL,version=version+1
      WHERE organization_id=$1 AND target_kind='hashboard_installation' AND configuration_id='b'`, org)
		require.NoError(t, err)
		q := sqlc.New(tx)
		boards, err := q.ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: org, ModuleIds: []int64{result.Items[2].Ref.Id}})
		require.NoError(t, err)
		var visibleIDs []int64
		for _, board := range boards {
			if board.AccountID == 0 {
				visibleIDs = append(visibleIDs, board.InstallationID)
			}
		}
		assignments, err := q.ListPoolBoardAssignments(ctx, sqlc.ListPoolBoardAssignmentsParams{OrganizationID: org, InstallationIds: visibleIDs})
		require.NoError(t, err)
		require.Len(t, assignments, 1)
		require.Equal(t, "alpha", assignments[0].Name, "the operator cell displays only alpha")
		scoped := fleetinventory.NewService(q)
		for _, descending := range []bool{false, true} {
			sorted, err := scoped.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, Sort: pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION, Descending: descending}, scopes)
			require.NoError(t, err)
			moduleIndex, betaIndex := -1, -1
			for i, item := range sorted.Items {
				if item.Ref.Kind == pb.EntityKind_ENTITY_KIND_MODULE {
					moduleIndex = i
				}
				if item.DeviceIdentifier == miners[2] {
					betaIndex = i
				}
			}
			require.NotEqual(t, -1, moduleIndex)
			require.NotEqual(t, -1, betaIndex)
			if descending {
				require.Greater(t, moduleIndex, betaIndex)
			} else {
				require.Less(t, moduleIndex, betaIndex)
			}
		}
		filtered, err := scoped.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"b"}}, scopes)
		require.NoError(t, err)
		require.EqualValues(t, 1, filtered.TotalCount, "customer board intent must not match")
		require.NoError(t, tx.Rollback())
	})
	// A cleared board still participates in the displayed mixed-configuration label.
	_, err = db.ExecContext(ctx, `UPDATE pool_configuration_assignment SET retired_at=now(),version=version+1 WHERE organization_id=$1 AND target_kind='hashboard_installation' AND configuration_id='b'`, org)
	require.NoError(t, err)
	result, err = service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, Sort: pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION}, scopes)
	require.NoError(t, err)
	require.Equal(t, pb.EntityKind_ENTITY_KIND_MODULE, result.Items[2].Ref.Kind, "assigned and cleared boards sort as Mixed configurations")
	result, err = service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"b"}}, scopes)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.TotalCount, "cleared module assignment does not match")

	// Historic installations must not affect module matching after a site change.
	newSite, err := sqlc.New(db).CreateSite(ctx, sqlc.CreateSiteParams{OrgID: org, Name: "New site", Slug: "new-site"})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE device SET site_id=$1 WHERE device_identifier=$2`, newSite.ID, container)
	require.NoError(t, err)
	result, err = service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"a"}}, scopes)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.TotalCount, "previous-site installations do not match")
	_, err = db.ExecContext(ctx, `UPDATE device SET site_id=NULL WHERE device_identifier=$1`, container)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE hashboard_installation SET removed_at=now() WHERE device_id=(SELECT id FROM device WHERE device_identifier=$1) AND removed_at IS NULL`, container)
	require.NoError(t, err)
	result, err = service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"a"}}, scopes)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.TotalCount, "removed installations do not match")
	_, err = db.ExecContext(ctx, `UPDATE pool_configuration_assignment SET retired_at=now(),version=version+1 WHERE organization_id=$1 AND configuration_id='a'`, org)
	require.NoError(t, err)
	result, err = service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"a"}}, scopes)
	require.NoError(t, err)
	require.Zero(t, result.TotalCount)
}

func TestPoolConfigurationInheritedContainer(t *testing.T) {
	infra := testutil.InitializeDBServiceInfrastructure(t)
	org := infra.DatabaseService.CreateSuperAdminUser().OrganizationID
	db, ctx := infra.ServiceProvider.DB, t.Context()
	devices := infra.DatabaseService.CreateTestMiners(org, 2, "https://192.0.4.1:80")
	container, miner := devices[0], devices[1]
	_, err := db.ExecContext(ctx, `UPDATE discovered_device SET device_class=CASE WHEN device_identifier=$1 THEN 2 ELSE 1 END WHERE org_id=$2`, container, org)
	require.NoError(t, err)
	metrics, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, metrics.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: container, Timestamp: now, Container: &sdk.ContainerSnapshot{
		ObservedAt: now, TopologyComplete: true, Tanks: []sdk.ContainerTank{{Position: 1, Modules: []sdk.ContainerModule{{Position: 1, ObservedAt: now, Hashboards: []sdk.ContainerHashboard{
			{Position: 1, Occupancy: "occupied", MACAddress: "aa:bb:cc:dd:ff:01", ObservedAt: now},
			{Position: 2, Occupancy: "occupied", MACAddress: "aa:bb:cc:dd:ff:02", ObservedAt: now},
			{Position: 3, Occupancy: "occupied", MACAddress: "aa:bb:cc:dd:ff:03", ObservedAt: now},
		}}}}},
	}}))
	for index, config := range []string{"Alpha", "Beta"} {
		_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration(configuration_id,organization_id,name) VALUES($1,$2,$1)`, config, org)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_revision(revision_id,organization_id,configuration_id,number,slots)
      VALUES($1,$2,$1,1,'[{"id":"primary","url":"stratum+tcp://pool:3333","username":"worker","worker_template":"","password_ciphertext":"encrypted","has_password":false}]')`, config, org)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_operation(operation_id,organization_id,configuration_id,revision_id,actor_id) VALUES($1,$2,$1,$1,1)`, config, org)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,operation_id,version)
      SELECT org_id,'device',id,id,$1,$1,$1,1 FROM device WHERE device_identifier=$2`, config, devices[index])
		require.NoError(t, err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO container_mining_group_state(device_id,organization_id,observed,observed_at)
    SELECT id,org_id,'{"supported":true,"enabled":false,"pending":false,"suspended":false}',now() FROM device WHERE device_identifier=$1
    ON CONFLICT(device_id) DO UPDATE SET observed=EXCLUDED.observed,observed_at=EXCLUDED.observed_at`, container)
	require.NoError(t, err)
	service := fleetinventory.NewService(sqlc.New(db))
	scopes := []fleetinventory.Scope{{OrgWide: true}}
	assertFilter := func(want int64) {
		t.Helper()
		result, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"Alpha"}}, scopes)
		require.NoError(t, err)
		require.EqualValues(t, want, result.TotalCount)
		if want > 0 {
			require.Equal(t, pb.EntityKind_ENTITY_KIND_MODULE, result.Items[0].Ref.Kind)
		}
	}
	assertFilter(1)
	for _, descending := range []bool{false, true} {
		result, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, Sort: pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION, Descending: descending, PageSize: 1}, scopes)
		require.NoError(t, err)
		require.EqualValues(t, 2, result.TotalCount)
		if descending {
			require.Equal(t, miner, result.Items[0].DeviceIdentifier)
		} else {
			require.Equal(t, pb.EntityKind_ENTITY_KIND_MODULE, result.Items[0].Ref.Kind)
		}
		require.NotEmpty(t, result.NextPageToken)
	}
	// A retained container assignment must not match when groups are active or transitioning.
	for _, state := range []string{
		`{"supported":true,"enabled":true}`,
		`{"supported":true,"enabled":false,"pending":true}`,
		`{"supported":true,"enabled":false,"suspended":true}`,
		`{"supported":false,"enabled":false}`,
	} {
		_, err = db.ExecContext(ctx, `UPDATE container_mining_group_state SET observed=$1 WHERE device_id=(SELECT id FROM device WHERE device_identifier=$2)`, state, container)
		require.NoError(t, err)
		assertFilter(0)
	}
	_, err = db.ExecContext(ctx, `UPDATE container_mining_group_state SET observed='{"supported":true,"enabled":false}' WHERE device_id=(SELECT id FROM device WHERE device_identifier=$1)`, container)
	require.NoError(t, err)
	assertFilter(1)

	for _, status := range []string{"pending", "applying", "blocked"} {
		_, err = db.ExecContext(ctx, `UPDATE container_mining_group_state SET status=$1 WHERE device_id=(SELECT id FROM device WHERE device_identifier=$2)`, status, container)
		require.NoError(t, err)
		assertFilter(0)
	}
	_, err = db.ExecContext(ctx, `UPDATE container_mining_group_state SET status='idle' WHERE device_id=(SELECT id FROM device WHERE device_identifier=$1)`, container)
	require.NoError(t, err)
	assertFilter(1)
	site, err := sqlc.New(db).CreateSite(ctx, sqlc.CreateSiteParams{OrgID: org, Name: "New site", Slug: "new-site"})
	require.NoError(t, err)
	// Site changes advance the inventory watermark. Roll back the entire move
	// instead of moving back, which still requires a fresh controller snapshot.
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	_, err = tx.ExecContext(ctx, `UPDATE device SET site_id=$1 WHERE device_identifier=$2`, site.ID, container)
	require.NoError(t, err)
	moved, err := fleetinventory.NewService(sqlc.New(tx)).List(ctx, org, &pb.ListInventoryRequest{
		View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"Alpha"},
	}, scopes)
	require.NoError(t, err)
	require.Zero(t, moved.TotalCount)
	require.NoError(t, tx.Rollback())
	assertFilter(1)
	_, err = db.ExecContext(ctx, `UPDATE hashboard_slot SET unavailable_reason='missing' WHERE module_id IN (SELECT m.id FROM container_module m JOIN container_tank tank ON tank.id=m.tank_id JOIN device d ON d.id=tank.device_id WHERE d.device_identifier=$1) AND position=3`, container)
	require.NoError(t, err)
	assertFilter(0)
	_, err = db.ExecContext(ctx, `UPDATE hashboard_slot SET unavailable_reason='' WHERE module_id IN (SELECT m.id FROM container_module m JOIN container_tank tank ON tank.id=m.tank_id JOIN device d ON d.id=tank.device_id WHERE d.device_identifier=$1)`, container)
	require.NoError(t, err)
	assertFilter(1)
	var accountID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO hosted_account(account_id,organization_id,parent_id,depth,name,capabilities) SELECT 'board-owner',$1,id,1,'Board owner',1 FROM hosted_account WHERE organization_id=$1 AND depth=0 RETURNING id`, org).Scan(&accountID))
	_, err = db.ExecContext(ctx, `INSERT INTO hosted_account_asset(organization_id,kind,asset_id,device_id,hashboard_id,client_id)
    SELECT d.org_id,7,i.hashboard_id,d.id,i.hashboard_id,$1 FROM hashboard_installation i JOIN device d ON d.id=i.device_id
    WHERE d.device_identifier=$2 AND i.position=3 AND i.removed_at IS NULL`, accountID, container)
	require.NoError(t, err)
	// Keep stale intent active to prove the read-side ownership check.
	_, err = db.ExecContext(ctx, `UPDATE pool_configuration_assignment SET retired_at=NULL,version=version+1 WHERE organization_id=$1 AND configuration_id='Alpha'`, org)
	require.NoError(t, err)
	assertFilter(0)

}
