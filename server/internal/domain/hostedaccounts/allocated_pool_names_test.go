package hostedaccounts_test

import (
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
	require.Empty(t, listModule().GetAssignedPoolName(), "retired host assignments are not current client assignments")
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
}
