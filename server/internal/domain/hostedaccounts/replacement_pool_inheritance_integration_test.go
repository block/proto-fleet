package hostedaccounts_test

import (
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/stretchr/testify/require"
)

// sameContainerSpare adds a second module to the controller's container and
// returns an unallocated board in it, a valid replacement candidate for boards
// in the first module.
func (f fixture) sameContainerSpare(t *testing.T, module, controller int64) int64 {
	t.Helper()
	var spareModule int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at,state,state_observed_at) SELECT tank_id,2,now(),now(),'active',now() FROM container_module WHERE id=$1 RETURNING id`, module).Scan(&spareModule))
	f.observeModuleAtCurrentSite(t, spareModule, controller)
	return f.miningBoard(t, spareModule, controller, 1)
}

// pendingOwnershipConfig reports the configuration enqueued for a board by the
// pool lifecycle, i.e. the policy the board will actually apply next.
func (f fixture) pendingOwnershipConfig(t *testing.T, board int64) (configurationID, revisionID string, count int) {
	t.Helper()
	require.NoError(t, f.db.QueryRowContext(t.Context(),
		`SELECT COALESCE(configuration_id,''), COALESCE(revision_id,''), count(*) OVER ()
		 FROM pool_lifecycle_transition
		 WHERE asset_kind=7 AND asset_id=$1 AND reason='ownership' AND state='pending'`, board,
	).Scan(&configurationID, &revisionID, &count))
	return configurationID, revisionID, count
}

func (f fixture) outgoingInstallation(t *testing.T, board int64) int64 {
	t.Helper()
	var installation int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT id FROM hashboard_installation WHERE hashboard_id=$1 AND removed_at IS NULL`, board).Scan(&installation))
	return installation
}

// Replacement keeps the outgoing board's own configuration running on the
// incoming board, overriding the owner default the allocation trigger enqueues.
func TestReplacementInheritsOutgoingBoardPoolConfiguration(t *testing.T) {
	f := setup(t)
	account := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','02:00:00:00:00:0' || position) WHERE module_id=$1`, module)
	require.NoError(t, err)
	board := f.moduleSelection(t, module).Boards[0].Id
	spare := f.sameContainerSpare(t, module, controller)
	require.NoError(t, f.allocate(t, f.host, f.root, account.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, board, 0)))

	pools, _, _, cipher, ctx := poolFixture(t, f)
	ctx, err = hostedaccounts.WithRequestAccountID(ctx, account.AccountID)
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	service := poolconfigurations.NewService(f.db, repo, pools, nil)

	// The owner's default is deliberately a different configuration, so the
	// assertion proves the incoming board follows the outgoing board rather than
	// the owner default.
	ownerDefault, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Owner default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://default.example:3333", Username: "default"}}})
	require.NoError(t, err)
	require.NoError(t, service.SetDefault(ctx, account.AccountID, ownerDefault.ID, ownerDefault.Version))
	boardConfig, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Board override", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://override.example:3333", Username: "override"}}})
	require.NoError(t, err)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: account.ID}
	installation := f.outgoingInstallation(t, board)
	require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
		return repo.Adopt(ctx, q, scope, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installation, DeviceID: controller}, boardConfig.ID, boardConfig.RevisionID)
	}))

	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, OldBoard: hbSel(board, 1), ReplacementBoard: hbSel(spare, 0)}))

	configID, revisionID, count := f.pendingOwnershipConfig(t, spare)
	require.Equal(t, 1, count, "exactly one pending ownership transition; the owner-default one is superseded")
	require.Equal(t, boardConfig.ID, configID, "the incoming board inherits the outgoing board's configuration, not the owner default")
	require.Equal(t, boardConfig.RevisionID, revisionID)
	require.NotEqual(t, ownerDefault.ID, configID)
}

// A suggested replacement acts on a vanished board whose installation ingestion
// has already closed. Its configuration is still inherited from the retained
// (non-retired) assignment even though no live installation remains -- the
// primary flow, which the still-installed case above did not cover.
func TestReplacementInheritsConfigAfterOutgoingInstallationRemoved(t *testing.T) {
	f := setup(t)
	account := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','02:00:00:00:00:0' || position) WHERE module_id=$1`, module)
	require.NoError(t, err)
	board := f.moduleSelection(t, module).Boards[0].Id
	spare := f.sameContainerSpare(t, module, controller)
	require.NoError(t, f.allocate(t, f.host, f.root, account.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, board, 0)))

	pools, _, _, cipher, ctx := poolFixture(t, f)
	ctx, err = hostedaccounts.WithRequestAccountID(ctx, account.AccountID)
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	service := poolconfigurations.NewService(f.db, repo, pools, nil)
	ownerDefault, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Owner default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://default.example:3333", Username: "default"}}})
	require.NoError(t, err)
	require.NoError(t, service.SetDefault(ctx, account.AccountID, ownerDefault.ID, ownerDefault.Version))
	boardConfig, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Board override", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://override.example:3333", Username: "override"}}})
	require.NoError(t, err)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: account.ID}
	installation := f.outgoingInstallation(t, board)
	require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
		return repo.Adopt(ctx, q, scope, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installation, DeviceID: controller}, boardConfig.ID, boardConfig.RevisionID)
	}))

	// Ingestion closed the vanished board's installation and then retired its pool
	// assignment: it stamps removed_at with the (earlier) observation time and
	// retired_at with a later clock_timestamp(), so retired_at >= removed_at. The
	// allocation persists because read-only ingestion does not change it.
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET installed_at=now()-interval '1 hour',removed_at=now()-interval '1 second' WHERE id=$1`, installation)
	require.NoError(t, err)
	require.NoError(t, sqlc.New(f.db).RetirePoolConfigurationEquipmentAssignments(t.Context(), sqlc.RetirePoolConfigurationEquipmentAssignmentsParams{
		OrganizationID: f.org, InstallationIds: []int64{installation}, DeviceIdentifiers: []string{},
	}))

	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, OldBoard: hbSel(board, 1), ReplacementBoard: hbSel(spare, 0)}))

	configID, revisionID, count := f.pendingOwnershipConfig(t, spare)
	require.Equal(t, 1, count)
	require.Equal(t, boardConfig.ID, configID, "a vanished board's configuration is still inherited by the replacement")
	require.Equal(t, boardConfig.RevisionID, revisionID)
	require.NotEqual(t, ownerDefault.ID, configID)
}

// An assignment retired before the board's installation closed belongs to a
// previous allocation generation (e.g. a reallocation to a different owner that
// adopted no configuration), not to what the outgoing board is running now. The
// replacement must not inherit it, falling back to the owner default instead.
func TestReplacementIgnoresConfigRetiredBeforeInstallationClosed(t *testing.T) {
	f := setup(t)
	account := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','02:00:00:00:00:0' || position) WHERE module_id=$1`, module)
	require.NoError(t, err)
	board := f.moduleSelection(t, module).Boards[0].Id
	spare := f.sameContainerSpare(t, module, controller)
	require.NoError(t, f.allocate(t, f.host, f.root, account.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, board, 0)))

	pools, _, _, cipher, ctx := poolFixture(t, f)
	ctx, err = hostedaccounts.WithRequestAccountID(ctx, account.AccountID)
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	service := poolconfigurations.NewService(f.db, repo, pools, nil)
	ownerDefault, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Owner default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://default.example:3333", Username: "default"}}})
	require.NoError(t, err)
	require.NoError(t, service.SetDefault(ctx, account.AccountID, ownerDefault.ID, ownerDefault.Version))
	boardConfig, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Stale override", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://stale.example:3333", Username: "stale"}}})
	require.NoError(t, err)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: account.ID}
	installation := f.outgoingInstallation(t, board)
	require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
		return repo.Adopt(ctx, q, scope, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installation, DeviceID: controller}, boardConfig.ID, boardConfig.RevisionID)
	}))

	// The assignment was retired a second before the installation closed: a prior
	// generation's intent, not the outgoing board's current configuration.
	_, err = f.db.ExecContext(t.Context(), `UPDATE pool_configuration_assignment SET retired_at=now()-interval '2 seconds',version=version+1 WHERE target_id=$1`, installation)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET installed_at=now()-interval '1 hour',removed_at=now()-interval '1 second' WHERE id=$1`, installation)
	require.NoError(t, err)

	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, OldBoard: hbSel(board, 1), ReplacementBoard: hbSel(spare, 0)}))

	configID, _, count := f.pendingOwnershipConfig(t, spare)
	require.Equal(t, 1, count)
	require.Equal(t, ownerDefault.ID, configID, "a stale pre-close assignment is not inherited; the owner default applies")
	require.NotEqual(t, boardConfig.ID, configID)
}

// A board can vanish, return as a newer installation, and then be explicitly
// unassigned. The older installation's assignment is still retired with valid
// close timing, so scanning every installation would resurrect its obsolete
// configuration. Replacement must read only the board's latest installation,
// which here has no eligible assignment, and fall back to the owner default.
func TestReplacementReadsOnlyLatestInstallationIgnoringSupersededConfig(t *testing.T) {
	f := setup(t)
	account := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','02:00:00:00:00:0' || position) WHERE module_id=$1`, module)
	require.NoError(t, err)
	board := f.moduleSelection(t, module).Boards[0].Id
	spare := f.sameContainerSpare(t, module, controller)
	require.NoError(t, f.allocate(t, f.host, f.root, account.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, board, 0)))

	pools, _, _, cipher, ctx := poolFixture(t, f)
	ctx, err = hostedaccounts.WithRequestAccountID(ctx, account.AccountID)
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	service := poolconfigurations.NewService(f.db, repo, pools, nil)
	ownerDefault, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Owner default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://default.example:3333", Username: "default"}}})
	require.NoError(t, err)
	require.NoError(t, service.SetDefault(ctx, account.AccountID, ownerDefault.ID, ownerDefault.Version))
	oldConfig, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Old installation config", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://old.example:3333", Username: "old"}}})
	require.NoError(t, err)
	newConfig, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Reinstall config", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://new.example:3333", Username: "new"}}})
	require.NoError(t, err)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: account.ID}

	// The original installation runs oldConfig, then vanishes: ingestion closes it
	// and retires its assignment with valid timing (retired_at >= removed_at), so on
	// its own it would be an eligible configuration to inherit.
	installationA := f.outgoingInstallation(t, board)
	require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
		return repo.Adopt(ctx, q, scope, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installationA, DeviceID: controller}, oldConfig.ID, oldConfig.RevisionID)
	}))
	require.NoError(t, sqlc.New(f.db).RetirePoolConfigurationEquipmentAssignments(t.Context(), sqlc.RetirePoolConfigurationEquipmentAssignmentsParams{
		OrganizationID: f.org, InstallationIds: []int64{installationA}, DeviceIdentifiers: []string{},
	}))
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET installed_at=now()-interval '2 hours',removed_at=now()-interval '90 minutes' WHERE id=$1`, installationA)
	require.NoError(t, err)

	// The board returns as a newer installation running newConfig, which is then
	// explicitly unassigned (its assignment retired while it stays installed).
	var installationB int64
	require.NoError(t, f.db.QueryRowContext(t.Context(),
		`INSERT INTO hashboard_installation(hashboard_id,module_id,position,site_id,installed_at,last_seen_at,removed_at,metadata)
		 SELECT hashboard_id,module_id,position,site_id,now()-interval '1 hour',now(),NULL,metadata FROM hashboard_installation WHERE id=$1 RETURNING id`, installationA,
	).Scan(&installationB))
	require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
		return repo.Adopt(ctx, q, scope, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installationB, DeviceID: controller}, newConfig.ID, newConfig.RevisionID)
	}))
	_, err = f.db.ExecContext(t.Context(), `UPDATE pool_configuration_assignment SET retired_at=now(),version=version+1 WHERE target_id=$1`, installationB)
	require.NoError(t, err)

	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, OldBoard: hbSel(board, 1), ReplacementBoard: hbSel(spare, 0)}))

	configID, _, count := f.pendingOwnershipConfig(t, spare)
	require.Equal(t, 1, count)
	require.Equal(t, ownerDefault.ID, configID, "an obsolete configuration from a superseded installation is not inherited; the owner default applies")
	require.NotEqual(t, oldConfig.ID, configID, "the vanished installation's configuration must not be resurrected")
	require.NotEqual(t, newConfig.ID, configID, "the explicitly unassigned latest installation contributes no configuration")
}

// A retained assignment can outlive an ownership change that never stamped
// itself onto the retired row: a subclient's board vanishes, then the parent
// recalls the allocation before the host confirms a replacement. The leftover
// configuration belongs to the recalled subclient, not the board's current
// owner (the client). Inheriting it would enqueue a transition the pool worker
// cannot apply, so the replacement falls back to the client's owner default.
func TestReplacementIgnoresConfigOwnedByRecalledSubclient(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	sub, err := f.svc.CreateChild(t.Context(), f.user, f.org, client.AccountID, "Subclient", f.user, hostedaccounts.AllCapabilities)
	require.NoError(t, err)
	module, controller := f.miningModule(t)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','02:00:00:00:00:0' || position) WHERE module_id=$1`, module)
	require.NoError(t, err)
	board := f.moduleSelection(t, module).Boards[0].Id
	spare := f.sameContainerSpare(t, module, controller)
	assign := pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN
	// Allocate the board down to the subclient: root -> client -> subclient.
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, assign, selected(7, board, 0)))
	require.NoError(t, f.allocate(t, f.user, client.AccountID, sub.AccountID, assign, selected(7, board, 1)))

	pools, _, _, cipher, ctx := poolFixture(t, f)
	repo := poolconfigurations.NewRepository(cipher)
	service := poolconfigurations.NewService(f.db, repo, pools, nil)

	// The client (post-recall owner) has its own default; the subclient runs a
	// different configuration on the board.
	clientCtx, err := hostedaccounts.WithRequestAccountID(ctx, client.AccountID)
	require.NoError(t, err)
	ownerDefault, err := service.Create(clientCtx, client.AccountID, poolconfigurations.RevisionOptions{Name: "Client default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://default.example:3333", Username: "default"}}})
	require.NoError(t, err)
	require.NoError(t, service.SetDefault(clientCtx, client.AccountID, ownerDefault.ID, ownerDefault.Version))

	subCtx, err := hostedaccounts.WithRequestAccountID(ctx, sub.AccountID)
	require.NoError(t, err)
	subConfig, err := service.Create(subCtx, sub.AccountID, poolconfigurations.RevisionOptions{Name: "Subclient override", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://sub.example:3333", Username: "sub"}}})
	require.NoError(t, err)
	scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: sub.ID}
	installation := f.outgoingInstallation(t, board)
	require.NoError(t, db.WithTransactionNoResult(subCtx, f.db, func(q sqlc.Querier) error {
		return repo.Adopt(subCtx, q, scope, poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: installation, DeviceID: controller}, subConfig.ID, subConfig.RevisionID)
	}))

	// The board vanishes: ingestion closes the installation and retires the pool
	// assignment (retired_at >= removed_at). The allocation persists.
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET installed_at=now()-interval '1 hour',removed_at=now()-interval '1 second' WHERE id=$1`, installation)
	require.NoError(t, err)
	require.NoError(t, sqlc.New(f.db).RetirePoolConfigurationEquipmentAssignments(t.Context(), sqlc.RetirePoolConfigurationEquipmentAssignmentsParams{
		OrganizationID: f.org, InstallationIds: []int64{installation}, DeviceIdentifiers: []string{},
	}))

	// The parent recalls the allocation from the subclient before the host confirms
	// a replacement: the live allocation's owner reverts to the client while the
	// retired subclient assignment -- retired by ingestion, not the recall -- is
	// left untouched. Applying the recall's net effect to the (view-backed)
	// allocation leaf avoids the vanished-board recall authorization path.
	var ownerRevision int64
	require.NoError(t, f.db.QueryRowContext(t.Context(),
		`UPDATE hosted_account_asset SET subclient_id=NULL,revision=revision+1,updated_at=CURRENT_TIMESTAMP
		 WHERE organization_id=$1 AND kind=7 AND asset_id=$2 RETURNING revision`, f.org, board,
	).Scan(&ownerRevision))

	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, OldBoard: hbSel(board, ownerRevision), ReplacementBoard: hbSel(spare, 0)}))

	configID, revisionID, count := f.pendingOwnershipConfig(t, spare)
	require.Equal(t, 1, count)
	require.Equal(t, ownerDefault.ID, configID, "a configuration owned by the recalled subclient is not inherited; the client owner default applies")
	require.Equal(t, ownerDefault.RevisionID, revisionID)
	require.NotEqual(t, subConfig.ID, configID)
}

// With no configuration on the outgoing board, replacement and ordinary
// allocation both fall back to the new owner's default configuration.
func TestReplacementWithoutOutgoingConfigAppliesOwnerDefault(t *testing.T) {
	f := setup(t)
	account := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	boards := f.moduleSelection(t, module).Boards
	spare := f.sameContainerSpare(t, module, controller)
	require.NoError(t, f.allocate(t, f.host, f.root, account.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, boards[0].Id, 0)))

	pools, _, _, cipher, ctx := poolFixture(t, f)
	ctx, err := hostedaccounts.WithRequestAccountID(ctx, account.AccountID)
	require.NoError(t, err)
	service := poolconfigurations.NewService(f.db, poolconfigurations.NewRepository(cipher), pools, nil)
	ownerDefault, err := service.Create(ctx, account.AccountID, poolconfigurations.RevisionOptions{Name: "Owner default", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://default.example:3333", Username: "default"}}})
	require.NoError(t, err)
	require.NoError(t, service.SetDefault(ctx, account.AccountID, ownerDefault.ID, ownerDefault.Version))

	// The outgoing board carries no configuration, so the incoming board keeps the
	// owner default the allocation trigger enqueued.
	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, OldBoard: hbSel(boards[0].Id, 1), ReplacementBoard: hbSel(spare, 0)}))
	configID, revisionID, count := f.pendingOwnershipConfig(t, spare)
	require.Equal(t, 1, count)
	require.Equal(t, ownerDefault.ID, configID, "replacement with no outgoing configuration falls back to the owner default")
	require.Equal(t, ownerDefault.RevisionID, revisionID)

	// A fresh allocation to the same owner follows the same rule, confirming the
	// override is scoped to replacement and leaves ordinary allocation untouched.
	require.NoError(t, f.allocate(t, f.host, f.root, account.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, boards[1].Id, 0)))
	allocConfig, _, allocCount := f.pendingOwnershipConfig(t, boards[1].Id)
	require.Equal(t, 1, allocCount)
	require.Equal(t, ownerDefault.ID, allocConfig)
}
