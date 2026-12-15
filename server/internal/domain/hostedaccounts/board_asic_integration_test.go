package hostedaccounts_test

import (
	"context"
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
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
	// Every new connection checks live membership, even if the previous stream was admitted.
	_, err := f.db.ExecContext(t.Context(), `DELETE FROM hosted_account_membership WHERE user_id=$1`, f.user)
	require.NoError(t, err)
	require.Error(t, check(client.AccountID, f.user, board, site))
}

// Account authorization must not be usable without an explicit account scope.
func TestBoardASICReadNeedsSelectedAccount(t *testing.T) {
	require.Error(t, hostedaccounts.AuthorizeBoardASICRead(context.Background(), nil, 1, 1, 1, nil))
}
