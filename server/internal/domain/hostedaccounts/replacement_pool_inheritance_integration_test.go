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

	// Ingestion closed the vanished board's installation; its allocation and
	// assignment persist because read-only ingestion changes neither.
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET removed_at=now() WHERE id=$1`, installation)
	require.NoError(t, err)

	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, OldBoard: hbSel(board, 1), ReplacementBoard: hbSel(spare, 0)}))

	configID, revisionID, count := f.pendingOwnershipConfig(t, spare)
	require.Equal(t, 1, count)
	require.Equal(t, boardConfig.ID, configID, "a vanished board's configuration is still inherited by the replacement")
	require.Equal(t, boardConfig.RevisionID, revisionID)
	require.NotEqual(t, ownerDefault.ID, configID)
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
