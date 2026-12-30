package hostedaccounts_test

import (
	"context"
	"database/sql"
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/stretchr/testify/require"
)

func TestAccountBoardASICReadAdmission(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	other := f.client(t, "Other", f.user, hostedaccounts.AllCapabilities)
	module, _ := f.miningModule(t)
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, f.moduleSelection(t, module)))
	f.publishCurrentModule(t, module)
	f.observeModuleBoards(t, module)
	var board, site int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id,COALESCE(site_id,0) FROM hashboard_installation WHERE module_id=$1 AND removed_at IS NULL ORDER BY position LIMIT 1`, module).Scan(&board, &site))
	check := func(account string, actor, boardID, siteID int64) error {
		ctx, err := hostedaccounts.WithRequestAccountID(t.Context(), account)
		require.NoError(t, err)
		_, err = db.WithTransaction(ctx, f.db, func(q sqlc.Querier) (bool, error) {
			var site *int64
			if siteID != 0 {
				site = &siteID
			}
			return true, hostedaccounts.AuthorizeBoardASICRead(ctx, q, actor, f.org, boardID, site)
		})
		return err
	}
	require.NoError(t, check(client.AccountID, f.user, board, site))
	require.Error(t, check(other.AccountID, f.user, board, site), "membership alone does not grant another account's board")
	require.Error(t, check(client.AccountID, f.user, board, site+1), "resolved placement must match account inventory")
	require.Error(t, check(client.AccountID, f.user, board+999999, site))
	stranger := addUser(t, f.db, f.org)
	require.Error(t, check(client.AccountID, stranger, board, site))
	require.NoError(t, f.svc.ConfigureSites(t.Context(), f.user, f.org, client.AccountID, true, nil))
	require.Error(t, check(client.AccountID, f.user, board, site), "the selected account's site policy applies")
	require.NoError(t, f.svc.ConfigureSites(t.Context(), f.user, f.org, client.AccountID, false, nil))
	require.NoError(t, check(client.AccountID, f.user, board, site))
	// Every snapshot checks live membership, even if the previous read was admitted.
	_, err := f.db.ExecContext(t.Context(), `DELETE FROM hosted_account_membership WHERE user_id=$1`, f.user)
	require.NoError(t, err)
	require.Error(t, check(client.AccountID, f.user, board, site))
}

// Account authorization must not be usable without an explicit account scope.
func TestBoardASICReadNeedsSelectedAccount(t *testing.T) {
	require.Error(t, hostedaccounts.AuthorizeBoardASICRead(context.Background(), nil, 1, 1, 1, nil))
}

func TestAccountBoardASICReadClampsHostSitePermissions(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, f.moduleSelection(t, module)))
	q := sqlc.New(f.db)
	allowed, err := q.CreateSite(t.Context(), sqlc.CreateSiteParams{OrgID: f.org, Name: "Allowed", Slug: "allowed"})
	require.NoError(t, err)
	hidden, err := q.CreateSite(t.Context(), sqlc.CreateSiteParams{OrgID: f.org, Name: "Hidden", Slug: "hidden"})
	require.NoError(t, err)
	roles := authz.NewService(f.db, nil)
	manager, err := roles.CreateCustomRole(t.Context(), f.host, f.org, "Account manager", "", []string{authz.PermAccountManage})
	require.NoError(t, err)
	reader, err := roles.CreateCustomRole(t.Context(), f.host, f.org, "Physical reader", "", []string{authz.PermAccountManage, authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead})
	require.NoError(t, err)
	_, err = q.AssignRole(t.Context(), sqlc.AssignRoleParams{UserID: f.user, OrganizationID: f.org, RoleID: manager.ID, ScopeType: "org"})
	require.NoError(t, err)
	_, err = q.AssignRole(t.Context(), sqlc.AssignRoleParams{UserID: f.user, OrganizationID: f.org, RoleID: reader.ID, ScopeType: "site", ScopeID: sql.NullInt64{Int64: allowed.ID, Valid: true}})
	require.NoError(t, err)
	var board int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&board))
	for _, site := range []int64{allowed.ID, hidden.ID} {
		_, err = f.db.ExecContext(t.Context(), `UPDATE device SET site_id=$1 WHERE id=$2`, site, controller)
		require.NoError(t, err)
		f.observeModuleAtCurrentSite(t, module, controller)
		f.publishCurrentModule(t, module)
		f.observeModuleBoards(t, module)
		for _, account := range []string{f.root, client.AccountID} {
			ctx, err := hostedaccounts.WithRequestAccountID(t.Context(), account)
			require.NoError(t, err)
			_, err = db.WithTransaction(ctx, f.db, func(q sqlc.Querier) (bool, error) {
				return true, hostedaccounts.AuthorizeBoardASICRead(ctx, q, f.user, f.org, board, &site)
			})
			if site == allowed.ID {
				require.NoError(t, err, "account access and physical site access permit this board")
			} else {
				require.True(t, fleeterror.IsNotFoundError(err), "account delegation must not bypass host site permissions: %v", err)
			}
		}
	}
}
