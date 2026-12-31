package hostedaccounts_test

import (
	"database/sql"
	"encoding/json"
	"testing"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestAllocatedPoolNamesRequireHostPoolRead(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	client := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(5, miner, 0)))
	_, _, _, cipher, _ := poolFixture(t, f)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: client.ID}
	password := "private-pool-password"
	options := poolOptions(&password)
	config, err := db.WithTransaction(ctx, f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		c, err := repo.Create(ctx, q, scope, options)
		if err != nil {
			return c, err
		}
		return c, repo.Adopt(ctx, q, scope, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: miner, DeviceID: miner}, c.ID, c.RevisionID)
	})
	require.NoError(t, err)

	list := func(actor int64, account string) *pb.AccountAsset {
		t.Helper()
		page, err := f.svc.ListAssets(ctx, actor, f.org, &pb.ListAccountAssetsRequest{AccountId: account})
		require.NoError(t, err)
		require.Len(t, page.Assets, 1)
		return page.Assets[0]
	}
	asset := list(f.host, f.root)
	require.Equal(t, config.Name, asset.GetAssignedPoolName())
	require.False(t, asset.CanChangePools)
	wire := protojson.Format(asset)
	for _, private := range []string{password, options.Slots[0].URL, options.Slots[0].Username, config.ID, config.RevisionID} {
		require.NotContains(t, wire, private)
	}
	require.Nil(t, list(f.user, client.AccountID).AssignedPoolName)

	manager := addUser(t, f.db, f.org)
	role, err := authz.NewService(f.db, nil).CreateCustomRole(ctx, f.host, f.org, "Allocation only", "", []string{
		authz.PermAccountManage, authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead,
	})
	require.NoError(t, err)
	_, err = sqlc.New(f.db).AssignRole(ctx, sqlc.AssignRoleParams{UserID: manager, OrganizationID: f.org, RoleID: role.ID, ScopeType: "org"})
	require.NoError(t, err)
	require.Nil(t, list(manager, f.root).AssignedPoolName)

	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_RECALL, selected(5, miner, 1)))
	require.Nil(t, list(f.host, f.root).AssignedPoolName)
	other := f.client(t, "New owner", f.user, hostedaccounts.AllCapabilities)
	require.NoError(t, f.allocate(t, f.host, f.root, other.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(5, miner, 2)))
	asset = list(f.host, f.root)
	require.NotNil(t, asset.AssignedPoolName)
	require.Empty(t, asset.GetAssignedPoolName())
}

func TestAllocatedPoolNamesForModulesAndBoards(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	controller, boards, installations := f.poolModuleBoards(t)
	var module int64
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT module_id FROM hashboard_installation WHERE id=$1", installations[0]).Scan(&module))
	var targets []poolconfigurations.AssignmentTarget
	for _, id := range installations {
		targets = append(targets, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: id, DeviceID: controller})
	}
	f.hostPools(t, "Production", targets...)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(6, module, 0)))
	listModule := func() *pb.AccountAsset {
		t.Helper()
		page, err := f.svc.ListAssets(ctx, f.host, f.org, &pb.ListAccountAssetsRequest{AccountId: f.root, OwnerAccountId: &f.account.AccountID})
		require.NoError(t, err)
		require.Len(t, page.Assets, 1)
		return page.Assets[0]
	}
	empty := listModule()
	require.NotNil(t, empty.AssignedPoolName)
	require.False(t, empty.MixedPoolConfigurations)
	require.Empty(t, empty.GetAssignedPoolName(), "retired host assignments are not current client assignments")
	syncPools := pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, syncPools, selected(7, boards[0], 1)))
	mixed := listModule()
	require.True(t, mixed.MixedPoolConfigurations)
	require.Empty(t, mixed.GetAssignedPoolName())
	page, err := f.svc.ListAssets(ctx, f.host, f.org, &pb.ListAccountAssetsRequest{AccountId: f.root, SelectedAssets: []*pb.MiningAssetReference{
		{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: boards[0]},
	}})
	require.NoError(t, err)
	require.Len(t, page.Assets, 1)
	require.Equal(t, "Production", page.Assets[0].GetAssignedPoolName())
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, syncPools, selected(7, boards[1], 1), selected(7, boards[2], 1)))
	shared := listModule()
	require.False(t, shared.MixedPoolConfigurations)
	require.Equal(t, "Production", shared.GetAssignedPoolName())

	_, err = f.db.ExecContext(ctx, `UPDATE container_mining_group_state SET observed='{"supported":true,"enabled":false}' WHERE device_id=$1`, controller)
	require.NoError(t, err)
	require.Equal(t, "Production", listModule().GetAssignedPoolName(), "the saved board assignments still exist with groups disabled")
}

func TestAllocatedPoolNamesForSplitModule(t *testing.T) {
	f := newPoolStepUpFixture(t)
	controller, boards, installations := f.poolModuleBoards(t)
	var targets []poolconfigurations.AssignmentTarget
	for _, id := range installations {
		targets = append(targets, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: id, DeviceID: controller})
	}
	f.hostPools(t, "Production", targets...)
	other := f.client(t, "Other", f.user, hostedaccounts.AllCapabilities)
	keep := pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT
	syncPools := pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS
	checkMixed := func() {
		t.Helper()
		page, err := f.svc.ListAssets(t.Context(), f.host, f.org, &pb.ListAccountAssetsRequest{AccountId: f.root})
		require.NoError(t, err)
		require.Len(t, page.Assets, 1)
		module := page.Assets[0]
		require.Equal(t, pb.MiningAssetKind_MINING_ASSET_KIND_MODULE, module.Kind)
		require.Empty(t, module.OwnerAccountId)
		require.NotNil(t, module.AssignedPoolName)
		require.Empty(t, module.GetAssignedPoolName())
		require.True(t, module.MixedPoolConfigurations)
	}
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, keep, selected(7, boards[0], 0), selected(7, boards[1], 0)))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, syncPools, selected(7, boards[0], 1), selected(7, boards[1], 1)))
	checkMixed()
	require.NoError(t, f.allocate(t, f.host, f.root, other.AccountID, keep, selected(7, boards[2], 0)))
	require.NoError(t, f.allocate(t, f.host, f.root, other.AccountID, syncPools, selected(7, boards[2], 1)))
	checkMixed()
	page, err := f.svc.ListAssets(t.Context(), f.host, f.org, &pb.ListAccountAssetsRequest{AccountId: f.root, HashboardsOnly: true})
	require.NoError(t, err)
	require.Len(t, page.Assets, 3)
	for _, board := range page.Assets {
		require.Equal(t, "Production", board.GetAssignedPoolName(), "distinct client configurations have the same name")
	}
}

func TestAllocatedPoolNamesBoundToAuthorizedSite(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	q := sqlc.New(f.db)
	allowed, err := q.CreateSite(ctx, sqlc.CreateSiteParams{OrgID: f.org, Name: "Allowed", Slug: "allowed"})
	require.NoError(t, err)
	hidden, err := q.CreateSite(ctx, sqlc.CreateSiteParams{OrgID: f.org, Name: "Hidden", Slug: "hidden"})
	require.NoError(t, err)
	first := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	second := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	_, err = f.db.ExecContext(ctx, `UPDATE device SET site_id=CASE WHEN id=$1 THEN $3::bigint ELSE $4::bigint END WHERE id IN ($1,$2)`, first, second, allowed.ID, hidden.ID)
	require.NoError(t, err)
	f.hostPools(t, "Production", poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: first, DeviceID: first}, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: second, DeviceID: second})
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(5, first, 0), selected(5, second, 0)))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(5, first, 1), selected(5, second, 1)))

	svc := authz.NewService(f.db, nil)
	manager, err := svc.CreateCustomRole(ctx, f.host, f.org, "Account management", "", []string{authz.PermAccountManage, authz.PermPoolRead})
	require.NoError(t, err)
	reader, err := svc.CreateCustomRole(ctx, f.host, f.org, "Physical reader", "", []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead})
	require.NoError(t, err)
	user := addUser(t, f.db, f.org)
	_, err = q.AssignRole(ctx, sqlc.AssignRoleParams{UserID: user, OrganizationID: f.org, RoleID: manager.ID, ScopeType: "org"})
	require.NoError(t, err)
	_, err = q.AssignRole(ctx, sqlc.AssignRoleParams{UserID: user, OrganizationID: f.org, RoleID: reader.ID, ScopeType: "site", ScopeID: sql.NullInt64{Int64: allowed.ID, Valid: true}})
	require.NoError(t, err)
	requests := []*pb.ListAccountAssetsRequest{
		{AccountId: f.root},
		{AccountId: f.root, SelectedAssets: []*pb.MiningAssetReference{{Kind: 5, Id: first}, {Kind: 5, Id: second}}},
	}
	for _, request := range requests {
		page, err := f.svc.ListAssets(ctx, user, f.org, request)
		require.NoError(t, err)
		require.Len(t, page.Assets, 1)
		require.Equal(t, first, page.Assets[0].Id)
		require.Equal(t, "Production", page.Assets[0].GetAssignedPoolName())
	}
	// Repeat the name read with the original selection after a site move.
	selection, err := json.Marshal([]map[string]int64{{"kind": 5, "asset_id": first, "device_id": first, "site_id": allowed.ID, "revision": 1}})
	require.NoError(t, err)
	params := sqlc.ListAllocatedPoolNamesParams{OrganizationID: f.org, SelectedAssets: selection}
	rows, err := q.ListAllocatedPoolNames(ctx, params)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "Production", rows[0].Name)
	_, err = f.db.ExecContext(ctx, `UPDATE device SET site_id=$2 WHERE id=$1`, first, hidden.ID)
	require.NoError(t, err)
	rows, err = q.ListAllocatedPoolNames(ctx, params)
	require.NoError(t, err)
	require.Empty(t, rows)

	require.NoError(t, f.svc.ConfigureSites(ctx, f.host, f.org, f.root, true, []int64{allowed.ID}))
	for _, request := range requests {
		page, err := f.svc.ListAssets(ctx, f.host, f.org, request)
		require.NoError(t, err)
		require.Len(t, page.Assets, 2)
		for _, asset := range page.Assets {
			require.True(t, asset.OutsidePolicy)
			require.Nil(t, asset.AssignedPoolName)
		}
	}
}
