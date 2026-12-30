package hostedaccounts_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"

	activitypb "github.com/block/proto-fleet/server/generated/grpc/activity/v1"
	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/stretchr/testify/require"
)

func TestOwnershipChangeDurablySchedulesPoolTransition(t *testing.T) {
	f := newPoolStepUpFixture(t)
	miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(5, miner, 0)))
	var owner, revision int64
	var clearing bool
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT owner_account_id,allocation_revision,configuration_id IS NULL FROM pool_lifecycle_transition WHERE device_id=$1 AND state='pending'`, miner).Scan(&owner, &revision, &clearing))
	require.Equal(t, f.account.ID, owner)
	require.EqualValues(t, 1, revision)
	require.True(t, clearing)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_RECALL, selected(5, miner, 1)))
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT owner_account_id,allocation_revision FROM pool_lifecycle_transition WHERE device_id=$1 AND state='pending'`, miner).Scan(&owner, &revision))
	require.Zero(t, owner)
	require.EqualValues(t, 2, revision)
	var superseded int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_lifecycle_transition WHERE device_id=$1 AND state='superseded' AND reason='ownership'`, miner).Scan(&superseded))
	require.Equal(t, 1, superseded)
}

func TestAutomaticPoolsApplyDestinationDefaultOrClearUnmanagedSettings(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		pairing, hasDefault, keepPools bool
		wantWrites                     int
		wantUsername                   string
	}{
		{name: "allocation default", hasDefault: true, wantWrites: 1, wantUsername: "destination"},
		{name: "allocation empty", wantWrites: 1},
		{name: "allocation keeps existing pools", keepPools: true, wantUsername: "previous-owner"},
		{name: "allocation default takes priority", keepPools: true, hasDefault: true, wantWrites: 1, wantUsername: "destination"},
		{name: "pairing default", pairing: true, hasDefault: true, wantWrites: 1, wantUsername: "destination"},
		{name: "pairing empty", pairing: true, wantUsername: "previous-owner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPoolStepUpFixture(t)
			_, _, _, cipher, _ := poolFixture(t, f.fixture)
			repo := poolconfigurations.NewRepository(cipher)
			reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityPoolClear: true})
			device := &poolDevice{pools: []dto.MiningPool{{URL: "stratum+tcp://previous.example", Username: "previous-owner", Password: "secret"}}}
			getter := poolMinerGetter{device}
			checker := poolapplications.NewChecker(f.db, reviewer, getter, cipher, f.pools)
			worker := poolapplications.NewWorker(f.db, repo, reviewer, getter, cipher).WithRemovals(checker)
			scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
			reason := "ownership"
			if tc.pairing {
				scope.AccountID = 0
				reason = "pairing"
			}
			if tc.hasDefault {
				_, err := db.WithTransaction(t.Context(), f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
					return repo.Create(t.Context(), q, scope, poolconfigurations.RevisionOptions{Name: "Default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://destination.example", Username: "destination"}}})
				})
				require.NoError(t, err)
			}
			miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
			if !tc.pairing {
				intent := hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN
				if tc.keepPools {
					intent = hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT
				}
				require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, intent, selected(5, miner, 0)))
			}
			var id uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND reason=$2`, miner, reason).Scan(&id))
			require.NoError(t, worker.ProcessLifecycle(t.Context(), id))
			row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), id)
			require.NoError(t, err)
			if row.OperationID.Valid {
				require.NoError(t, worker.Execute(t.Context(), f.org, row.OperationID.String, poolconfigurations.AssignmentTarget{Kind: row.TargetKind, ID: row.TargetID, DeviceID: miner}))
			}
			require.Equal(t, tc.wantWrites, device.writes)
			if tc.wantUsername == "" {
				require.Empty(t, device.pools)
			} else {
				require.Len(t, device.pools, 1)
				require.Equal(t, tc.wantUsername, device.pools[0].Username)
			}
			// Reprocessing a committed event never sends another write.
			require.NoError(t, worker.ProcessLifecycle(t.Context(), id))
			require.Equal(t, tc.wantWrites, device.writes)
		})
	}
}

func (f poolStepUpFixture) hostPools(t *testing.T, name string, targets ...poolconfigurations.AssignmentTarget) poolconfigurations.Configuration {
	t.Helper()
	ctx := t.Context()
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: f.org}
	password := "private-pool-password"
	options := poolOptions(&password)
	options.Name = name
	options.Slots[0].Username = name
	config, err := db.WithTransaction(ctx, f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		c, err := repo.Create(ctx, q, scope, options)
		if err != nil {
			return c, err
		}
		changes := make([]poolconfigurations.AssignmentChange, len(targets))
		for i, target := range targets {
			changes[i] = poolconfigurations.AssignmentChange{Target: target, ReviewedBinding: "{}"}
		}
		_, err = repo.Assign(ctx, q, scope, f.host, c.ID, c.RevisionID, changes)
		return c, err
	})
	require.NoError(t, err)
	return config
}

func TestSyncAllocatedPoolsCopiesHostAssignments(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	repo := poolconfigurations.NewRepository(cipher)
	service := poolconfigurations.NewService(f.db, repo, f.pools, nil)
	miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	controller, boards, installations := f.poolModuleBoards(t)
	board := func(i int) poolconfigurations.AssignmentTarget {
		return poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installations[i], DeviceID: controller}
	}
	shared := f.hostPools(t, "Shared", poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: miner, DeviceID: miner}, board(0), board(2))
	first := f.hostPools(t, "Zebra", board(1))
	keep := hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, keep, selected(7, boards[1], 0), selected(5, miner, 0), selected(7, boards[0], 0)))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(7, boards[1], 1), selected(5, miner, 1), selected(7, boards[0], 1)))
	q := sqlc.New(f.db)
	client := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
	clientCtx, err := hostedaccounts.WithRequestAccountID(f.sessionContext(t), f.account.AccountID)
	require.NoError(t, err)
	miners, err := service.GetAssignments(clientCtx, f.account.AccountID, nil, []int64{miner}, nil)
	require.NoError(t, err)
	require.Len(t, miners.Assignments, 1)
	require.Equal(t, shared.Name, miners.Assignments[0].Name)
	require.Equal(t, "adopted", miners.Assignments[0].State)
	assigned, err := service.GetBoardAssignments(clientCtx, f.account.AccountID, poolconfigurations.BoardSelection{HashboardIDs: boards[:2]})
	require.NoError(t, err)
	require.Len(t, assigned.Assignments, 2)
	for _, row := range assigned.Assignments {
		if row.HashboardID == boards[0] {
			require.Equal(t, miners.Assignments[0].ConfigurationID, row.ConfigurationID)
		} else {
			require.Equal(t, first.Name, row.Name)
		}
	}
	page, err := repo.List(ctx, q, client, "", 10, false)
	require.NoError(t, err)
	require.Len(t, page.Configurations, 2)
	for _, config := range page.Configurations {
		source, count := shared, 2
		require.False(t, config.IsDefault)
		if config.Name == first.Name {
			source, count = first, 1
		}
		require.Equal(t, source.Name, config.Name)
		require.NotEqual(t, source.ID, config.ID)
		require.NotEqual(t, source.RevisionID, config.RevisionID)
		require.EqualValues(t, count, config.AssignedCount)
		visible, err := service.Get(clientCtx, f.account.AccountID, config.ID)
		require.NoError(t, err)
		require.Equal(t, config, visible)
		require.Len(t, visible.Slots, len(source.Slots))
		for i, slot := range visible.Slots {
			require.NotEqual(t, source.Slots[i].ID, slot.ID)
			slot.ID = source.Slots[i].ID
			require.Equal(t, source.Slots[i], slot)
		}
		var encrypted string
		require.NoError(t, f.db.QueryRowContext(ctx, "SELECT slots->0->>'password_ciphertext' FROM pool_configuration_revision WHERE revision_id=$1", config.RevisionID).Scan(&encrypted))
		password, err := cipher.Decrypt(encrypted)
		require.NoError(t, err)
		require.Equal(t, "private-pool-password", string(password))
		var adopted int
		require.NoError(t, f.db.QueryRowContext(ctx, "SELECT count(*) FROM pool_configuration_assignment WHERE configuration_id=$1 AND operation_id IS NULL AND adopted_at IS NOT NULL AND retired_at IS NULL", config.ID).Scan(&adopted))
		require.Equal(t, count, adopted)
	}
	// Changing the client copy does not rename the host configuration or
	// schedule a write for the client equipment.
	copied, err := service.Get(clientCtx, f.account.AccountID, miners.Assignments[0].ConfigurationID)
	require.NoError(t, err)
	rename := poolOptions(nil)
	rename.Name, rename.Slots[0].Username = "Client name", shared.Name
	for i, slot := range copied.Slots {
		rename.Slots[i].ID = slot.ID
	}
	review, err := service.ReviewEdit(clientCtx, f.account.AccountID, copied.ID, copied.Version, rename)
	require.NoError(t, err)
	saved, err := service.ConfirmReview(clientCtx, f.account.AccountID, review.ID, poolconfigurations.Confirmation{})
	require.NoError(t, err)
	require.Nil(t, saved.Operation)
	require.Equal(t, rename.Name, saved.Configuration.Name)
	original, err := repo.Get(ctx, q, poolconfigurations.Scope{OrganizationID: f.org}, shared.ID)
	require.NoError(t, err)
	require.Equal(t, shared, original.Configuration)
	require.EqualValues(t, 1, original.AssignedCount)
	var intent string
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT metadata->>'intent' FROM activity_log
 WHERE organization_id=$1 AND event_type='account_assets_assigned' AND metadata->>'child_account_id'=$2`, f.org, f.account.AccountID).Scan(&intent))
	require.Equal(t, keep.String(), intent)

	// A client rename detaches the copy even when its slot revision is unchanged.
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, keep, selected(7, boards[2], 0)))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(7, boards[2], 1)))
	assigned, err = service.GetBoardAssignments(clientCtx, f.account.AccountID, poolconfigurations.BoardSelection{HashboardIDs: boards[2:]})
	require.NoError(t, err)
	require.Len(t, assigned.Assignments, 1)
	require.NotEqual(t, copied.ID, assigned.Assignments[0].ConfigurationID)
	require.Equal(t, shared.Name, assigned.Assignments[0].Name)

	// Only a client-selected default takes priority on a later allocation.
	require.NoError(t, service.SetDefault(clientCtx, f.account.AccountID, copied.ID, saved.Configuration.Version))
	next := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	f.hostPools(t, "Later", poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: next, DeviceID: next})
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, keep, selected(5, next, 0)))
	var queued string
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT c.name FROM pool_lifecycle_transition l JOIN pool_configuration c USING (organization_id, configuration_id)
 WHERE l.device_id=$1 AND l.state='pending' AND c.account_id=$2`, next, f.account.ID).Scan(&queued))
	require.Equal(t, rename.Name, queued)
	page, err = repo.List(ctx, q, client, "", 10, false)
	require.NoError(t, err)
	require.Len(t, page.Configurations, 3)
}

func TestSyncAllocatedPoolsPreservesSeparateBatchesWithoutSettingDefault(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
	q := sqlc.New(f.db)
	keep := hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT
	for i, name := range []string{"A", "B", "C"} {
		miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
		f.hostPools(t, name, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: miner, DeviceID: miner})
		require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, keep, selected(5, miner, 0)))
		before, err := repo.List(ctx, q, scope, "", 10, false)
		require.NoError(t, err)
		require.Len(t, before.Configurations, i, "keeping pools must leave the client library unchanged")
		require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(5, miner, 1)))
		current, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: f.org, TargetKind: poolconfigurations.TargetDevice, TargetID: miner})
		require.NoError(t, err)
		require.True(t, current.AdoptedAt.Valid)
		require.False(t, current.OperationID.Valid)
		clientCopy, err := repo.Get(ctx, q, scope, current.ConfigurationID)
		require.NoError(t, err)
		require.Equal(t, name, clientCopy.Name)
		require.False(t, clientCopy.IsDefault)
	}
	page, err := repo.List(ctx, q, scope, "", 10, false)
	require.NoError(t, err)
	require.Len(t, page.Configurations, 3)
	var pending int
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT count(*) FROM pool_lifecycle_transition WHERE owner_account_id=$1 AND state IN ('pending','deferred')", f.account.ID).Scan(&pending))
	require.Zero(t, pending)
}

func TestSyncAllocatedPoolsReusesOnlyUnchangedClientCopies(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	repo := poolconfigurations.NewRepository(cipher)
	q := sqlc.New(f.db)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
	newMiner := func() poolconfigurations.AssignmentTarget {
		id := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
		return poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: id, DeviceID: id}
	}
	first, second, third, fourth, otherClient, otherSource := newMiner(), newMiner(), newMiner(), newMiner(), newMiner(), newMiner()
	f.hostPools(t, "Shared", first, second, third, fourth, otherClient)
	f.hostPools(t, "Shared", otherSource)
	syncMiner := func(target poolconfigurations.AssignmentTarget, account string) sqlc.GetPoolConfigurationAssignmentRow {
		t.Helper()
		require.NoError(t, f.allocate(t, f.host, f.root, account, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(5, target.ID, 0)))
		require.NoError(t, f.allocate(t, f.host, f.root, account, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(5, target.ID, 1)))
		row, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: f.org, TargetKind: target.Kind, TargetID: target.ID})
		require.NoError(t, err)
		require.True(t, row.AdoptedAt.Valid)
		require.False(t, row.RetiredAt.Valid)
		require.False(t, row.OperationID.Valid)
		return row
	}
	id := f.account.AccountID
	initial := syncMiner(first, id)
	require.Equal(t, initial.ConfigurationID, syncMiner(second, id).ConfigurationID)
	require.Equal(t, initial.ConfigurationID, syncMiner(third, id).ConfigurationID)
	page, err := repo.List(ctx, q, scope, "", 10, false)
	require.NoError(t, err)
	require.Len(t, page.Configurations, 1)
	legacy, err := q.ListImportedPoolConfigurations(ctx, sqlc.ListImportedPoolConfigurationsParams{
		OrganizationID: f.org, AccountID: sql.NullInt64{Int64: scope.AccountID, Valid: true},
	})
	require.NoError(t, err)
	require.Empty(t, legacy, "legacy imports must not reuse a synced copy")
	original := page.Configurations[0]
	require.False(t, original.IsDefault)
	require.EqualValues(t, 3, original.AssignedCount)
	var events int
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT count(*) FROM activity_log WHERE organization_id=$1 AND event_type='create_pool_configuration' AND metadata->>'account_id'=$2", f.org, id).Scan(&events))
	require.Equal(t, 1, events)
	other := f.client(t, "Other", f.user, hostedaccounts.AllCapabilities)
	require.NotEqual(t, initial.ConfigurationID, syncMiner(otherClient, other.AccountID).ConfigurationID)
	require.NotEqual(t, initial.ConfigurationID, syncMiner(otherSource, id).ConfigurationID)

	// Editing a password creates independent settings, even with the same name.
	password := "client-only"
	options := poolOptions(&password)
	options.Name, options.Slots[0].Username = original.Name, original.Name
	for i, slot := range original.Slots {
		options.Slots[i].ID = slot.ID
	}
	require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
		_, err := repo.Revise(ctx, q, scope, original.ID, original.Version, options)
		return err
	}))
	require.NotEqual(t, original.ID, syncMiner(fourth, id).ConfigurationID)
}

func TestSyncAllocatedPoolsSkipsArchivedClientCopy(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
	q := sqlc.New(f.db)
	first := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	second := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: first, DeviceID: first}
	f.hostPools(t, "Shared", target, poolconfigurations.AssignmentTarget{Kind: target.Kind, ID: second, DeviceID: second})
	keep := hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, keep, selected(5, first, 0)))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(5, first, 1)))
	row, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: f.org, TargetKind: target.Kind, TargetID: first})
	require.NoError(t, err)
	copied, err := repo.Get(ctx, q, scope, row.ConfigurationID)
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
		if _, err := repo.Duplicate(ctx, q, scope, copied.ID, "Separate"); err != nil {
			return err
		}
		if err := repo.RetireAssignment(ctx, q, scope, target, row.Version); err != nil {
			return err
		}
		return repo.Archive(ctx, q, scope, copied.ID, copied.Version)
	}))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, keep, selected(5, second, 0)))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(5, second, 1)))
	page, err := repo.List(ctx, q, scope, "", 10, false)
	require.NoError(t, err)
	require.Len(t, page.Configurations, 2)
	for _, config := range page.Configurations {
		require.False(t, config.IsDefault)
		require.NotEqual(t, copied.ID, config.ID)
		require.Equal(t, config.Name == "Shared", config.AssignedCount == 1)
	}
}

func TestSyncAllocatedPoolsRequiresHostPoolManagement(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	manager := addUser(t, f.db, f.org)
	role, err := authz.NewService(f.db, nil).CreateCustomRole(ctx, f.host, f.org, "Asset manager", "", []string{
		authz.PermAccountManage, authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermPoolRead,
	})
	require.NoError(t, err)
	q := sqlc.New(f.db)
	_, err = q.AssignRole(ctx, sqlc.AssignRoleParams{UserID: manager, OrganizationID: f.org, RoleID: role.ID, ScopeType: "org"})
	require.NoError(t, err)
	miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	f.hostPools(t, "Private", poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: miner, DeviceID: miner})
	keep := hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT
	retained := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	f.hostPools(t, "Retained", poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: retained, DeviceID: retained})
	require.NoError(t, f.allocate(t, manager, f.root, f.account.AccountID, keep, selected(5, retained, 0)))
	err = f.allocate(t, manager, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(5, retained, 1))
	require.ErrorContains(t, err, "manage pool configurations")
	require.NoError(t, f.allocate(t, manager, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(5, miner, 0)))
	// A later keep request must not revive the assignment retired by the unchecked allocation.
	require.NoError(t, f.allocate(t, manager, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_RECALL, selected(5, miner, 1)))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, keep, selected(5, miner, 2)))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(5, miner, 3)))
	var copies int
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT count(*) FROM pool_configuration WHERE organization_id=$1 AND account_id=$2", f.org, f.account.ID).Scan(&copies))
	require.Zero(t, copies)
}

func TestSyncAllocatedPoolsRespectsMaintenanceFreeze(t *testing.T) {
	for _, tc := range []struct {
		name          string
		clientDefault bool
	}{
		{name: "with source"},
		{name: "without source", clientDefault: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPoolStepUpFixture(t)
			ctx := t.Context()
			miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
			f.hostPools(t, "Private", poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: miner, DeviceID: miner})
			var existing int64
			if tc.clientDefault {
				// The default takes precedence, so there is no retained source to copy.
				_, _, _, cipher, _ := poolFixture(t, f.fixture)
				repo := poolconfigurations.NewRepository(cipher)
				scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
				config, err := db.WithTransaction(ctx, f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
					return repo.Create(ctx, q, scope, poolOptions(nil))
				})
				require.NoError(t, err)
				require.True(t, config.IsDefault)
				existing = 1
			}
			require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(5, miner, 0)))
			require.NoError(t, sqlc.New(f.db).FreezePoolConfigurationWriters(ctx, f.org))
			err := f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, selected(5, miner, 1))
			require.ErrorContains(t, err, "maintenance")
			require.True(t, fleeterror.IsUnavailableError(err), "maintenance must preserve the current asset selection")
			var copies, allocations, transitions int64
			require.NoError(t, f.db.QueryRowContext(ctx, "SELECT count(*) FROM pool_configuration WHERE organization_id=$1 AND account_id=$2", f.org, f.account.ID).Scan(&copies))
			require.Equal(t, existing, copies)
			require.NoError(t, f.db.QueryRowContext(ctx, "SELECT count(*) FROM hosted_account_asset WHERE organization_id=$1 AND client_id=$2", f.org, f.account.ID).Scan(&allocations))
			require.EqualValues(t, 1, allocations)
			require.NoError(t, f.db.QueryRowContext(ctx, "SELECT count(*) FROM pool_lifecycle_transition WHERE device_id=$1 AND reason='ownership'", miner).Scan(&transitions))
			require.EqualValues(t, 1, transitions)
		})
	}
}

func TestSyncAllocatedPoolsWithoutRecall(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	unmanaged := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	source := f.hostPools(t, "Onboarding", poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: miner, DeviceID: miner})

	// Reproduce the original keep workflow, which only suppressed the clear.
	assets := []*hostedpb.MiningAssetSelection{selected(5, miner, 1), selected(5, unmanaged, 1)}
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(5, miner, 0), selected(5, unmanaged, 0)))

	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	service := poolconfigurations.NewService(f.db, poolconfigurations.NewRepository(cipher), f.pools, nil)
	clientCtx, err := hostedaccounts.WithRequestAccountID(f.sessionContext(t), f.account.AccountID)
	require.NoError(t, err)
	existing, err := service.Create(clientCtx, f.account.AccountID, poolOptions(nil))
	require.NoError(t, err)
	require.True(t, existing.IsDefault)
	request := &hostedpb.AssignAccountAssetsRequest{AccountId: f.root, ChildAccountId: f.account.AccountID,
		Intent: hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS, Assets: assets}
	require.NoError(t, f.svc.ConfigureSites(ctx, f.user, f.org, f.account.AccountID, true, nil))
	_, err = f.svc.AssignAssets(ctx, f.host, f.org, request)
	require.ErrorContains(t, err, "site policy")
	require.NoError(t, f.svc.ConfigureSites(ctx, f.user, f.org, f.account.AccountID, false, nil))
	result, err := f.svc.AssignAssets(ctx, f.host, f.org, request)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.SyncedPoolTargets)
	require.EqualValues(t, 1, result.SkippedPoolTargets)
	activity, err := f.svc.Activities(ctx, f.user, f.org, &hostedpb.ListAccountActivitiesRequest{
		AccountId: f.account.AccountID, PageSize: 10, Filter: &activitypb.ActivityFilter{EventTypes: []string{"account_pools_synced"}},
	})
	require.NoError(t, err)
	require.Len(t, activity.Activities, 1)
	require.Equal(t, "Synced pool configurations", activity.Activities[0].Description)
	var audited bool
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM activity_log batch JOIN activity_log created ON created.organization_id=batch.organization_id
 JOIN "user" u ON u.id=$2
 WHERE batch.organization_id=$1 AND batch.event_type='account_pools_synced'
 AND created.event_type='create_pool_configuration' AND created.actor_type='user'
 AND created.user_id=u.user_id AND created.username=u.username AND created.metadata->>'account_id'=$3
 AND NOT (created.metadata ? 'source_configuration_id')
 AND batch.metadata->'pool_copies'=jsonb_build_array(jsonb_build_object(
 'source_configuration_id',$4::text,'source_revision_id',$5::text,'copy_configuration_id',created.metadata->>'configuration_id'))
 )`, f.org, f.host, f.account.AccountID, source.ID, source.RevisionID).Scan(&audited))
	require.True(t, audited, "the host audit must link the copy to its source and attribute creation to the host")
	// A retry with the same ownership revisions skips the existing association.
	result, err = f.svc.AssignAssets(ctx, f.host, f.org, request)
	require.NoError(t, err)
	require.Zero(t, result.SyncedPoolTargets)
	require.EqualValues(t, 2, result.SkippedPoolTargets)

	// A host can delete the temporary configuration after sync. The client
	// still sees its independent copy in the miner list and library.
	require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
		return poolconfigurations.NewRepository(cipher).Archive(ctx, q, poolconfigurations.Scope{OrganizationID: f.org}, source.ID, source.Version)
	}))
	got, err := service.GetAssignments(clientCtx, f.account.AccountID, nil, []int64{miner}, nil)
	require.NoError(t, err)
	require.Len(t, got.Assignments, 1)
	require.Equal(t, "Onboarding", got.Assignments[0].Name)
	require.Empty(t, got.Assignments[0].OperationID)
	require.Equal(t, "adopted", got.Assignments[0].State)
	clientCopy, err := service.Get(clientCtx, f.account.AccountID, got.Assignments[0].ConfigurationID)
	require.NoError(t, err)
	require.NotEqual(t, source.ID, clientCopy.ID)
	require.Equal(t, source.Name, clientCopy.Name)
	require.False(t, clientCopy.Archived)
	current, err := service.Get(clientCtx, f.account.AccountID, existing.ID)
	require.NoError(t, err)
	require.True(t, current.IsDefault)
	var transitions, kept, writes int
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE state='superseded' AND result_code='kept_device_pools')
 FROM pool_lifecycle_transition WHERE device_id IN ($1,$2) AND reason='ownership'`, miner, unmanaged).Scan(&transitions, &kept))
	require.Equal(t, 2, transitions)
	require.Equal(t, 2, kept)
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT count(*) FROM pool_configuration_operation o JOIN pool_configuration c USING (organization_id,configuration_id) WHERE c.account_id=$1`, f.account.ID).Scan(&writes))
	require.Zero(t, writes)
}

func TestSyncAllocatedPoolsExcludesIneligibleSources(t *testing.T) {
	for _, scenario := range []string{"suspended", "archived", "delegated"} {
		t.Run(scenario, func(t *testing.T) {
			f := newPoolStepUpFixture(t)
			ctx := t.Context()
			controller, boards, installations := f.poolModuleBoards(t)
			source := f.hostPools(t, "Private", poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installations[0], DeviceID: controller})
			require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(7, boards[0], 0)))
			revision := int64(1)
			switch scenario {
			case "suspended":
				require.NoError(t, f.svc.ConfigureChild(ctx, f.host, f.org, f.account.AccountID, hostedaccounts.AllCapabilities, true))
			case "archived":
				_, err := f.db.ExecContext(ctx, `UPDATE pool_configuration SET archived=true,is_default=false WHERE configuration_id=$1`, source.ID)
				require.NoError(t, err)
			case "delegated":
				child, err := f.svc.CreateChild(ctx, f.user, f.org, f.account.AccountID, "Subclient", f.user, hostedaccounts.AllCapabilities)
				require.NoError(t, err)
				require.NoError(t, f.allocate(t, f.user, f.account.AccountID, child.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, boards[0], 1)))
				revision++
			}
			result, err := f.svc.AssignAssets(ctx, f.host, f.org, &hostedpb.AssignAccountAssetsRequest{
				AccountId: f.root, ChildAccountId: f.account.AccountID, Intent: hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS,
				Assets: []*hostedpb.MiningAssetSelection{selected(7, boards[0], revision)},
			})
			switch scenario {
			case "archived":
				require.NoError(t, err)
				require.Zero(t, result.SyncedPoolTargets)
				require.EqualValues(t, 1, result.SkippedPoolTargets)
			case "suspended":
				require.True(t, fleeterror.IsForbiddenError(err), "%v", err)
			case "delegated":
				require.True(t, fleeterror.IsFailedPreconditionError(err), "%v", err)
			}
			var copies int
			require.NoError(t, f.db.QueryRowContext(ctx, "SELECT count(*) FROM pool_configuration WHERE organization_id=$1 AND account_id IS NOT NULL", f.org).Scan(&copies))
			require.Zero(t, copies)
		})
	}
}

func TestSyncAllocatedModuleSkipsNewerBoardAssignment(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	controller, _, installations := f.poolModuleBoards(t)
	var module int64
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT module_id FROM hashboard_installation WHERE id=$1", installations[0]).Scan(&module))
	board := func(i int) poolconfigurations.AssignmentTarget {
		return poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installations[i], DeviceID: controller}
	}
	// A whole-container assignment retired before the boards were configured
	// must not prevent the client from syncing the newer board settings.
	whole := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: controller, DeviceID: controller}
	f.hostPools(t, "Retired", whole)
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	repo := poolconfigurations.NewRepository(cipher)
	require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
		return repo.RetireAssignment(ctx, q, poolconfigurations.Scope{OrganizationID: f.org}, whole, 1)
	}))
	f.hostPools(t, "Initial", board(0), board(1))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(6, module, 0)))
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
	newer, err := db.WithTransaction(ctx, f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		config, err := repo.Create(ctx, q, scope, poolOptions(nil))
		if err != nil {
			return config, err
		}
		retired, err := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{
			OrganizationID: f.org, TargetKind: board(1).Kind, TargetID: board(1).ID,
		})
		if err != nil {
			return config, err
		}
		_, err = repo.Assign(ctx, q, scope, f.user, config.ID, config.RevisionID, []poolconfigurations.AssignmentChange{{Target: board(1), ExpectedVersion: retired.Version, ReviewedBinding: "{}"}})
		return config, err
	})
	require.NoError(t, err)
	result, err := f.svc.AssignAssets(ctx, f.host, f.org, &hostedpb.AssignAccountAssetsRequest{
		AccountId: f.root, ChildAccountId: f.account.AccountID, Intent: hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS,
		Assets: []*hostedpb.MiningAssetSelection{f.moduleSelection(t, module)},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.SyncedPoolTargets)
	require.EqualValues(t, 2, result.SkippedPoolTargets)
	current, err := sqlc.New(f.db).GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{
		OrganizationID: f.org, TargetKind: board(1).Kind, TargetID: board(1).ID,
	})
	require.NoError(t, err)
	require.Equal(t, newer.ID, current.ConfigurationID)
	require.False(t, current.AdoptedAt.Valid)
}

func TestSyncAllocatedPoolsSkipsBoardsWithWholeContainerAssignment(t *testing.T) {
	for _, scenario := range []string{"active", "removed with keep"} {
		t.Run(scenario, func(t *testing.T) {
			testSyncReplacedBoards(t, scenario == "removed with keep")
		})
	}
}

func testSyncReplacedBoards(t *testing.T, remove bool) {
	t.Helper()
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	controller, _, installations := f.poolModuleBoards(t)
	var module int64
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT module_id FROM hashboard_installation WHERE id=$1", installations[0]).Scan(&module))
	miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	f.hostPools(t, "Miner", poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: miner, DeviceID: miner})
	var boards []poolconfigurations.AssignmentTarget
	for _, id := range installations {
		boards = append(boards, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: id, DeviceID: controller})
	}
	f.hostPools(t, "Boards", boards...)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID,
		hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(5, miner, 0), selected(6, module, 0)))

	// With mining groups disabled, the client assigns one configuration to the entire container.
	clientCtx, err := hostedaccounts.WithRequestAccountID(f.sessionContext(t), f.account.AccountID)
	require.NoError(t, err)
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	device := &poolContainer{result: sdk.MiningGroupResult{Supported: true}}
	reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
	repo := poolconfigurations.NewRepository(cipher)
	checker := poolapplications.NewChecker(f.db, reviewer, poolMinerGetter{device}, cipher, f.pools)
	service := poolconfigurations.NewService(f.db, repo, f.pools, reviewer).WithChecker(checker).
		WithReadiness(poolapplications.NewReadiness(f.db, reviewer, poolMinerGetter{device}))
	config, err := service.Create(clientCtx, f.account.AccountID, poolconfigurations.RevisionOptions{
		Name: "Client pools", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://client.example", Username: "client"}},
	})
	require.NoError(t, err)
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: controller, DeviceID: controller}
	review, err := service.ReviewAssignment(clientCtx, f.account.AccountID, config.ID, config.Version, []poolconfigurations.AssignmentTarget{target})
	require.NoError(t, err)
	saved, err := service.ConfirmReview(clientCtx, f.account.AccountID, review.ID, poolconfigurations.Confirmation{Password: "actor-password"})
	require.NoError(t, err)
	if remove {
		worker := poolapplications.NewWorker(f.db, repo, reviewer, poolMinerGetter{device}, cipher).WithRemovals(checker)
		require.NoError(t, worker.Execute(ctx, f.org, saved.Operation.ID, target))
		removal, err := service.ReviewRemoval(clientCtx, f.account.AccountID, target)
		require.NoError(t, err)
		_, err = confirmAndRunRemoval(t, service, worker, clientCtx, f.account.AccountID, removal.ID, true, "actor-password")
		require.NoError(t, err)
		require.Equal(t, 1, device.writes)
	}
	before := device.writes
	result, err := f.svc.AssignAssets(ctx, f.host, f.org, &hostedpb.AssignAccountAssetsRequest{
		AccountId: f.root, ChildAccountId: f.account.AccountID, Intent: hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS,
		Assets: []*hostedpb.MiningAssetSelection{selected(5, miner, 1), f.moduleSelection(t, module)},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.SyncedPoolTargets)
	require.EqualValues(t, len(installations), result.SkippedPoolTargets)
	current, err := sqlc.New(f.db).GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{
		OrganizationID: f.org, TargetKind: target.Kind, TargetID: controller,
	})
	require.NoError(t, err)
	require.Equal(t, before, device.writes)
	require.Equal(t, remove, current.RetiredAt.Valid)
	require.Equal(t, config.ID, current.ConfigurationID)
	if !remove {
		require.Equal(t, saved.Operation.ID, current.OperationID.String)
	}
	got, err := service.GetAssignments(clientCtx, f.account.AccountID, nil, []int64{miner}, nil)
	require.NoError(t, err)
	require.Len(t, got.Assignments, 1)
	require.Equal(t, "Miner", got.Assignments[0].Name)
	require.Empty(t, got.Assignments[0].OperationID)
}

func TestKeepDevicePoolsOnlyAffectsReviewedAllocation(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	other := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(5, other, 0)))
	module, controller := f.miningModule(t)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(6, module, 0)))
	var kept, pending int
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT
 count(*) FILTER (WHERE device_id=$1 AND state='superseded' AND result_code='kept_device_pools'),
 count(*) FILTER (WHERE device_id=$2 AND state='pending' AND configuration_id IS NULL)
 FROM pool_lifecycle_transition WHERE owner_account_id=$3 AND reason='ownership'`, controller, other, f.account.ID).Scan(&kept, &pending))
	require.Equal(t, 3, kept)
	require.Equal(t, 1, pending)
}

type recordedBoardClear struct {
	poolapplications.BoardRemovalCoordinator
	targets []int64
}

func (r *recordedBoardClear) BeginBoardRemoval(_ context.Context, _ poolconfigurations.Principal, removal sqlc.GetPoolRemovalRow, _ poolconfigurations.CredentialProof) error {
	r.targets = append(r.targets, removal.TargetID)
	return nil
}

func (f poolStepUpFixture) poolModuleBoards(t *testing.T) (controller int64, boards, installations [3]int64) {
	t.Helper()
	module, controller := f.miningModule(t)
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','02:00:00:00:00:0'||position) WHERE device_id=$1`, controller)
	require.NoError(t, err)
	for i := range boards {
		require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id,id FROM hashboard_installation WHERE module_id=$1 AND position=$2`, module, i+1).Scan(&boards[i], &installations[i]))
	}
	return controller, boards, installations
}

func TestKeepDevicePoolsBlocksWholeContainerDefaultUntilGroupsReturn(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	controller, boards, installations := f.poolModuleBoards(t)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
	// The first allocation keeps its pools. Only the next two boards capture the new default.
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(7, boards[0], 0)))
	config, err := db.WithTransaction(ctx, f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{Name: "Client default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://client.example", Username: "client"}}})
	})
	require.NoError(t, err)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, boards[1], 0), selected(7, boards[2], 0)))
	var id uuid.UUID
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_id=$2 AND reason='ownership' AND state='pending'`, controller, boards[1]).Scan(&id))

	device := &poolContainer{result: sdk.MiningGroupResult{Supported: true}}
	reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
	worker := poolapplications.NewWorker(f.db, repo, reviewer, poolMinerGetter{device}, cipher)
	require.ErrorContains(t, worker.ProcessLifecycle(ctx, id), "preserved hashboards")
	var pending int
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT count(*) FROM pool_lifecycle_transition WHERE device_id=$1 AND configuration_id=$2 AND state='pending' AND operation_id IS NULL`, controller, config.ID).Scan(&pending))
	require.Equal(t, 2, pending, "both boards must retain their work while groups are disabled")

	// The dispatch check must also reject a previously prepared whole-container write.
	automatic := poolconfigurations.WithLifecycleTransition(ctx, id)
	err = db.WithTransactionNoResult(automatic, f.db, func(q sqlc.Querier) error {
		target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: controller, DeviceID: controller}
		_, err := reviewer.ReviewBindings(automatic, q, scope, 0, []poolconfigurations.AssignmentTarget{target}, []poolconfigurations.Endpoint{{URL: "stratum+tcp://client.example", Username: "client"}})
		return err
	})
	require.ErrorContains(t, err, "preserved hashboards")

	device.result.Enabled = true
	device.result.Revision = 2
	require.NoError(t, worker.ProcessLifecycle(ctx, id))
	row, err := sqlc.New(f.db).GetPoolLifecycleTransition(ctx, id)
	require.NoError(t, err)
	require.Equal(t, poolconfigurations.TargetInstallation, row.TargetKind)
	require.Equal(t, installations[1], row.TargetID)
	require.Equal(t, config.ID, row.ConfigurationID.String)
	require.True(t, row.OperationID.Valid)
	require.Zero(t, device.writes)
}

func TestKeepDevicePoolsBlocksWholeContainerClearUntilGroupsReturn(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	controller, boards, installations := f.poolModuleBoards(t)

	// Allocate while groups are enabled. Only the first board needs a clear.
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, boards[0], 0)))
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(7, boards[1], 0), selected(7, boards[2], 0)))
	var id uuid.UUID
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_id=$2 AND reason='ownership' AND state='pending'`, controller, boards[0]).Scan(&id))

	// Simulate a mode change on the controller before the worker runs.
	device := &poolContainer{result: sdk.MiningGroupResult{Supported: true}}
	getter := poolMinerGetter{device}
	reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityPoolClear: true, sdk.CapabilityMiningGroupPoolClear: true})
	clears := &recordedBoardClear{}
	checker := poolapplications.NewChecker(f.db, reviewer, getter, cipher, f.pools).WithBoardRemovals(clears)
	worker := poolapplications.NewWorker(f.db, poolconfigurations.NewRepository(cipher), reviewer, getter, cipher).WithRemovals(checker)
	require.ErrorContains(t, worker.ProcessLifecycle(ctx, id), "preserved hashboards")
	row, err := sqlc.New(f.db).GetPoolLifecycleTransition(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "pending", row.State)
	require.Zero(t, device.writes)
	require.Empty(t, clears.targets)

	device.result.Enabled = true
	device.result.Revision = 2
	require.NoError(t, worker.ProcessLifecycle(ctx, id))
	require.Equal(t, []int64{installations[0]}, clears.targets)
	require.Zero(t, device.writes)
}

func TestKeepDevicePoolsRequiresHostAllocation(t *testing.T) {
	f := newPoolStepUpFixture(t)
	ctx := t.Context()
	child, err := f.svc.CreateChild(ctx, f.user, f.org, f.account.AccountID, "Subclient", f.host, hostedaccounts.DefaultCapabilities)
	require.NoError(t, err)
	miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(5, miner, 0)))
	err = f.allocate(t, f.user, f.account.AccountID, child.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT, selected(5, miner, 1))
	require.ErrorContains(t, err, "only host-to-client allocation")
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_RECALL, selected(5, miner, 1)))
}

func TestAutomaticClearRetriesOnlyBeforeDispatch(t *testing.T) {
	f := newPoolStepUpFixture(t)
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	repo := poolconfigurations.NewRepository(cipher)
	reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityPoolClear: true})
	device := &poolDevice{readError: errors.New("offline")}
	getter := poolMinerGetter{device}
	checker := poolapplications.NewChecker(f.db, reviewer, getter, cipher, f.pools)
	worker := poolapplications.NewWorker(f.db, repo, reviewer, getter, cipher).WithRemovals(checker)
	miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(5, miner, 0)))
	var id uuid.UUID
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND state='pending'`, miner).Scan(&id))
	require.NoError(t, worker.ProcessLifecycle(t.Context(), id))
	require.Zero(t, device.writes)
	var running int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM device_write_attempt WHERE device_id=$1 AND status='running'`, miner).Scan(&running))
	require.Zero(t, running, "a failed preflight must release its physical fence")
	row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, "ready", row.State)
	device.readError = nil
	device.onWrite = func() { device.readError = errors.New("lost verification") }
	require.NoError(t, worker.ProcessLifecycle(t.Context(), id))
	row, err = sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, "uncertain", row.State)
	require.Error(t, worker.ProcessLifecycle(t.Context(), id), "recovery reports unavailable readback")
	require.Equal(t, 1, device.writes, "uncertain writes must never retry automatically")
	device.readError = nil
	require.NoError(t, worker.ProcessLifecycle(t.Context(), id))
	row, err = sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, "completed", row.State)
	require.Equal(t, 1, device.writes, "readback recovery must not resend the clear")
}

func TestAutomaticContainerPoolsRequireHomogeneousOwnershipWhenGroupsDisabled(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "whole container", true: "mixed owners"}[mixed], func(t *testing.T) {
			f := newPoolStepUpFixture(t)
			_, _, _, cipher, _ := poolFixture(t, f.fixture)
			repo := poolconfigurations.NewRepository(cipher)
			reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
			device := &poolContainer{result: sdk.MiningGroupResult{Supported: true}}
			worker := poolapplications.NewWorker(f.db, repo, reviewer, poolMinerGetter{device}, cipher)
			_, err := db.WithTransaction(t.Context(), f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
				return repo.Create(t.Context(), q, poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}, poolconfigurations.RevisionOptions{Name: "Client default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://client.example", Username: "client"}}})
			})
			require.NoError(t, err)
			module, controller := f.miningModule(t)
			_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','02:00:00:00:00:0'||position) WHERE device_id=$1`, controller)
			require.NoError(t, err)
			asset := selected(6, module, 0)
			if mixed {
				var board int64
				require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 ORDER BY position LIMIT 1`, module).Scan(&board))
				asset = selected(7, board, 0)
			}
			require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, asset))
			var pairingID uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND reason='pairing' AND asset_kind=0`, controller).Scan(&pairingID))
			_, err = f.db.ExecContext(t.Context(), `UPDATE container_inventory SET hashboard_inventory_complete=true WHERE device_id=$1`, controller)
			require.NoError(t, err)
			require.NoError(t, worker.ProcessLifecycle(t.Context(), pairingID))
			var id uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND reason='ownership' ORDER BY created_at DESC,transition_id DESC LIMIT 1`, controller).Scan(&id))
			err = worker.ProcessLifecycle(t.Context(), id)
			if mixed {
				require.Error(t, err)
				require.Zero(t, device.writes)
				row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), id)
				require.NoError(t, err)
				require.Equal(t, "pending", row.State)
				return
			}
			require.NoError(t, err)
			row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), id)
			require.NoError(t, err)
			require.Equal(t, poolconfigurations.TargetDevice, row.TargetKind)
			require.NoError(t, worker.Execute(t.Context(), f.org, row.OperationID.String, poolconfigurations.AssignmentTarget{Kind: row.TargetKind, ID: row.TargetID, DeviceID: controller}))
			require.Equal(t, 1, device.writes)
			require.Equal(t, "client", device.pools[0].Username)
			var pending int
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_lifecycle_transition WHERE device_id=$1 AND state IN ('pending','ready')`, controller).Scan(&pending))
			require.Zero(t, pending, "one whole-container operation covers all allocated boards")
		})
	}
}

func TestQueuedAutomaticPolicyPinsDefaultAndRejectsStaleOwner(t *testing.T) {
	for _, recalled := range []bool{false, true} {
		t.Run(map[bool]string{false: "default changed", true: "ownership changed"}[recalled], func(t *testing.T) {
			f := newPoolStepUpFixture(t)
			_, _, _, cipher, _ := poolFixture(t, f.fixture)
			repo := poolconfigurations.NewRepository(cipher)
			scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
			create := func(name string) poolconfigurations.Configuration {
				c, err := db.WithTransaction(t.Context(), f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
					return repo.Create(t.Context(), q, scope, poolconfigurations.RevisionOptions{Name: name, Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: name}}})
				})
				require.NoError(t, err)
				return c
			}
			first, second := create("first"), create("second")
			miner := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_RIG)
			require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(5, miner, 0)))
			var id uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND reason='ownership'`, miner).Scan(&id))
			require.NoError(t, db.WithTransactionNoResult(t.Context(), f.db, func(q sqlc.Querier) error { return repo.SetDefault(t.Context(), q, scope, second.ID, second.Version) }))
			current, err := repo.Get(t.Context(), sqlc.New(f.db), scope, first.ID)
			require.NoError(t, err)
			require.Error(t, db.WithTransactionNoResult(t.Context(), f.db, func(q sqlc.Querier) error { return repo.Archive(t.Context(), q, scope, first.ID, current.Version) }), "a queued policy must retain its pinned configuration")
			device := &poolDevice{}
			reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
			worker := poolapplications.NewWorker(f.db, repo, reviewer, poolMinerGetter{device}, cipher)
			require.NoError(t, worker.ProcessLifecycle(t.Context(), id))
			row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), id)
			require.NoError(t, err)
			require.Equal(t, first.ID, row.ConfigurationID.String)
			if recalled {
				require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_RECALL, selected(5, miner, 1)))
			}
			require.NoError(t, worker.Execute(t.Context(), f.org, row.OperationID.String, poolconfigurations.AssignmentTarget{Kind: row.TargetKind, ID: row.TargetID, DeviceID: miner}))
			if recalled {
				require.Zero(t, device.writes)
			} else {
				require.Equal(t, 1, device.writes)
				require.Equal(t, "first", device.pools[0].Username)
			}
		})
	}
}

func TestBoardOwnershipCanSettleCompletedWholeContainerClear(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(map[bool]string{false: "completed", true: "unknown"}[unknown], func(t *testing.T) {
			f := newPoolStepUpFixture(t)
			_, _, _, cipher, _ := poolFixture(t, f.fixture)
			repo := poolconfigurations.NewRepository(cipher)
			reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityPoolClear: true})
			device := &poolContainer{result: sdk.MiningGroupResult{Supported: true}}
			device.onWrite = func() { device.poolDevice.readError = errors.New("verification unavailable") }
			getter := poolMinerGetter{device}
			checker := poolapplications.NewChecker(f.db, reviewer, getter, cipher, f.pools)
			worker := poolapplications.NewWorker(f.db, repo, reviewer, getter, cipher).WithRemovals(checker)
			module, controller := f.miningModule(t)
			_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','02:00:00:00:00:0'||position) WHERE device_id=$1`, controller)
			require.NoError(t, err)
			require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(6, module, 0)))
			var id uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND reason='ownership' ORDER BY created_at DESC,transition_id DESC LIMIT 1`, controller).Scan(&id))
			require.NoError(t, worker.ProcessLifecycle(t.Context(), id))
			q := sqlc.New(f.db)
			old, err := q.GetPoolLifecycleTransition(t.Context(), id)
			require.NoError(t, err)
			require.Equal(t, "uncertain", old.State)
			require.Equal(t, poolconfigurations.TargetDevice, old.TargetKind)
			require.Equal(t, 1, device.writes)
			if unknown {
				_, err = f.db.ExecContext(t.Context(), `UPDATE device_write_attempt SET status='unknown' WHERE attempt_id=$1`, old.PhysicalAttemptID)
				require.NoError(t, err)
			}
			var sibling int64
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND hashboard_id<>$2 ORDER BY position LIMIT 1`, module, old.AssetID).Scan(&sibling))
			require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_RECALL, selected(7, sibling, 1)))
			var replacement uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_id=$2 AND owner_account_id=0 AND reason='ownership'`, controller, sibling).Scan(&replacement))
			device.poolDevice.readError = nil
			require.Error(t, worker.ProcessLifecycle(t.Context(), replacement), "mixed ownership still waits for mining-group activation")
			old, err = q.GetPoolLifecycleTransition(t.Context(), id)
			require.NoError(t, err)
			if unknown {
				require.Equal(t, "uncertain", old.State, "unknown delivery retains its reservation")
			} else {
				require.Equal(t, "superseded", old.State, "current board authority can observe the completed obsolete clear")
			}
			require.Equal(t, 1, device.writes, "settling obsolete work must never write")
		})
	}
}

func TestContainerPairingKeepsCapturedPolicyAndYieldsToLaterManualAssignment(t *testing.T) {
	for _, manual := range []bool{false, true} {
		t.Run(map[bool]string{false: "captured default", true: "manual assignment"}[manual], func(t *testing.T) {
			f := newPoolStepUpFixture(t)
			_, _, _, cipher, _ := poolFixture(t, f.fixture)
			repo := poolconfigurations.NewRepository(cipher)
			scope := poolconfigurations.Scope{OrganizationID: f.org}
			create := func(name string) poolconfigurations.Configuration {
				c, err := db.WithTransaction(t.Context(), f.db, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
					return repo.Create(t.Context(), q, scope, poolconfigurations.RevisionOptions{Name: name, Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: name}}})
				})
				require.NoError(t, err)
				return c
			}
			first := create("first")
			_, controller := f.miningModule(t)
			second := create("second")
			require.NoError(t, db.WithTransactionNoResult(t.Context(), f.db, func(q sqlc.Querier) error { return repo.SetDefault(t.Context(), q, scope, second.ID, second.Version) }))
			if manual {
				_, err := db.WithTransaction(t.Context(), f.db, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
					return repo.Assign(t.Context(), q, scope, f.host, second.ID, second.RevisionID, []poolconfigurations.AssignmentChange{{Target: poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: controller, DeviceID: controller}}})
				})
				require.NoError(t, err)
			}
			device := &poolContainer{result: sdk.MiningGroupResult{Supported: true}}
			reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
			worker := poolapplications.NewWorker(f.db, repo, reviewer, poolMinerGetter{device}, cipher)
			var parent uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=0`, controller).Scan(&parent))
			_, err := f.db.ExecContext(t.Context(), `UPDATE container_inventory SET hashboard_inventory_complete=true WHERE device_id=$1`, controller)
			require.NoError(t, err)
			require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
			var child uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 ORDER BY asset_id LIMIT 1`, controller).Scan(&child))
			q := sqlc.New(f.db)
			row, err := q.GetPoolLifecycleTransition(t.Context(), child)
			require.NoError(t, err)
			require.Equal(t, first.ID, row.ConfigurationID.String)
			if manual {
				require.NoError(t, worker.ProcessLifecycle(t.Context(), child))
				row, err = q.GetPoolLifecycleTransition(t.Context(), child)
				require.NoError(t, err)
				require.Equal(t, "superseded", row.State)
				require.Zero(t, device.writes)
			}
		})
	}
}
