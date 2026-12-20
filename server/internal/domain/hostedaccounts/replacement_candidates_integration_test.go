package hostedaccounts_test

import (
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestHashboardReplacementCandidatesApplyFullOwnerPolicyBeforePagination(t *testing.T) {
	for _, restriction := range []string{"root", "client", "subclient", "client ceiling", "subclient ceiling"} {
		t.Run(restriction, func(t *testing.T) {
			f := setup(t)
			client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
			child, err := f.svc.CreateChild(t.Context(), f.user, f.org, client.AccountID, "Subclient", f.host, hostedaccounts.AllCapabilities)
			require.NoError(t, err)
			var allowedSite int64
			require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO site(name,org_id,slug) VALUES('Allowed',$1,'allowed') RETURNING id`, f.org).Scan(&allowedSite))

			// The source board and its replacement candidates share one container at
			// the allowed site: candidates are restricted to the source container, so
			// the source's two same-container siblings are the only valid candidates.
			module, controller := f.miningModule(t)
			_, err = f.db.ExecContext(t.Context(), `UPDATE device SET site_id=$1 WHERE id=$2`, allowedSite, controller)
			require.NoError(t, err)
			f.observeModuleAtCurrentSite(t, module, controller)
			sourceBoards := f.moduleSelection(t, module).Boards
			old := sourceBoards[0]
			require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, 1, selected(7, old.Id, 0)))
			require.NoError(t, f.allocate(t, f.user, client.AccountID, child.AccountID, 1, selected(7, old.Id, 1)))
			old.ExpectedRevision = 2
			allowed := []int64{sourceBoards[1].Id, sourceBoards[2].Id}

			// A decoy container at the same allowed site holds unallocated boards that
			// pass the site policy but sit in a different container; the container
			// restriction must exclude them so they never consume a page.
			decoyModule, decoyController := f.miningModule(t)
			_, err = f.db.ExecContext(t.Context(), `UPDATE device SET site_id=$1 WHERE id=$2`, allowedSite, decoyController)
			require.NoError(t, err)
			f.observeModuleAtCurrentSite(t, decoyModule, decoyController)

			policyContext := t.Context()
			actor, target := f.host, f.root
			switch restriction {
			case "client":
				actor, target = f.user, client.AccountID
			case "subclient":
				target = child.AccountID
			case "client ceiling":
				policyContext, err = hostedaccounts.WithRequestAccountID(t.Context(), f.root)
				target = client.AccountID
			case "subclient ceiling":
				policyContext, err = hostedaccounts.WithRequestAccountID(t.Context(), client.AccountID)
				actor, target = f.user, child.AccountID
			}
			require.NoError(t, err)
			require.NoError(t, f.svc.ConfigureSites(policyContext, actor, f.org, target, true, []int64{allowedSite}))
			request := &pb.ListAccountAssetsRequest{AccountId: f.root, OwnerAccountId: &f.root, HashboardsOnly: true, ReplacementFor: old, PageSize: 1}
			var found []int64
			for range 4 {
				page, err := f.svc.ListAssets(t.Context(), f.host, f.org, request)
				require.NoError(t, err)
				require.Len(t, page.Assets, 1, "excluded candidates must not consume a page")
				board := page.Assets[0]
				require.True(t, board.Available)
				require.False(t, board.OutsidePolicy)
				require.Equal(t, allowedSite, board.SiteId)
				require.Equal(t, f.root, board.OwnerAccountId)
				found = append(found, board.Id)
				if page.NextPageToken == "" {
					break
				}
				request.PageToken = page.NextPageToken
			}
			require.ElementsMatch(t, allowed, found)
			// Policy changes after selection must still be checked at transfer time.
			require.NoError(t, f.svc.ConfigureSites(policyContext, actor, f.org, target, true, nil))
			err = f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{
				AccountId: f.root, OldBoard: old, ReplacementBoard: &pb.HashboardAllocationSelection{Id: found[0]},
			})
			require.ErrorContains(t, err, "outside the allocated account's site policy")
			request.PageToken = ""
			page, err := f.svc.ListAssets(t.Context(), f.host, f.org, request)
			require.NoError(t, err)
			require.Empty(t, page.Assets)
			require.Empty(t, page.NextPageToken)
		})
	}
}

func TestHashboardReplacementCandidatesRequireReviewedHostAllocation(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	boards := f.moduleSelection(t, module).Boards
	for _, board := range boards[:2] {
		require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, 1, selected(7, board.Id, 0)))
	}
	// Two unallocated candidates live in the source boards' container; candidates
	// are restricted to that container, so these are the pool paginated below.
	var spareModule int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at,state,state_observed_at) SELECT tank_id,2,now(),now(),'active',now() FROM container_module WHERE id=$1 RETURNING id`, module).Scan(&spareModule))
	f.miningBoard(t, spareModule, controller, 1)
	f.miningBoard(t, spareModule, controller, 2)
	f.observeModuleAtCurrentSite(t, spareModule, controller)
	request := &pb.ListAccountAssetsRequest{AccountId: f.root, OwnerAccountId: &f.root, HashboardsOnly: true,
		ReplacementFor: &pb.HashboardAllocationSelection{Id: boards[0].Id, ExpectedRevision: 1}, PageSize: 1}
	page, err := f.svc.ListAssets(t.Context(), f.host, f.org, request)
	require.NoError(t, err)
	require.NotEmpty(t, page.NextPageToken)
	for _, source := range []*pb.HashboardAllocationSelection{
		{Id: boards[1].Id, ExpectedRevision: 1},
		nil,
	} {
		changed := proto.CloneOf(request)
		changed.PageToken = page.NextPageToken
		changed.ReplacementFor = source
		_, err = f.svc.ListAssets(t.Context(), f.host, f.org, changed)
		require.ErrorContains(t, err, "page token scope changed")
	}
	_, err = f.svc.ListAssets(t.Context(), f.user, f.org, request)
	require.True(t, fleeterror.IsForbiddenError(err))
	customer := proto.CloneOf(request)
	customer.AccountId, customer.OwnerAccountId = client.AccountID, &client.AccountID
	_, err = f.svc.ListAssets(t.Context(), f.user, f.org, customer)
	require.True(t, fleeterror.IsForbiddenError(err))
	request.ReplacementFor.ExpectedRevision = 0
	_, err = f.svc.ListAssets(t.Context(), f.host, f.org, request)
	require.ErrorContains(t, err, "refresh")
	request.ReplacementFor = &pb.HashboardAllocationSelection{Id: boards[2].Id}
	_, err = f.svc.ListAssets(t.Context(), f.host, f.org, request)
	require.ErrorContains(t, err, "refresh", "an unallocated source has no replacement owner")
}
