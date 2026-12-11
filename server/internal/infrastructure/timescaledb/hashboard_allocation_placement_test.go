package timescaledb

import (
	"testing"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/stretchr/testify/require"
)

func TestControllerPlacementAfterOperatorConfirmedReplacement(t *testing.T) {
	for _, action := range []string{"move site", "change identifier", "delete"} {
		t.Run(action, func(t *testing.T) {
			r := newModulePSUIdentityRig(t)
			svc := hostedaccounts.NewService(r.db, nil)
			site, err := sqlc.New(r.db).CreateSite(t.Context(), sqlc.CreateSiteParams{OrgID: r.orgID, Name: "Moved", Slug: "moved"})
			require.NoError(t, err)
			require.NoError(t, r.store(t, replacementSnapshot(r.base, "old-a", "old-b", "unchanged")))
			var root string
			require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT account_id FROM hosted_account WHERE organization_id=$1 AND depth=0`, r.orgID).Scan(&root))
			client := replacementAccount(t, r, 0)
			child := replacementAccount(t, r, client)
			for _, serial := range []string{"old-a", "old-b", "unchanged"} {
				assignReplacementBoard(t, r, r.boardID(t, serial), client, child, r.base.Add(time.Millisecond))
			}
			at := time.Now().UTC().Add(3 * time.Second).Truncate(time.Microsecond)
			require.NoError(t, r.store(t, replacementSnapshot(at, "new-a", "old-b", "unchanged")))
			require.NoError(t, r.store(t, replacementSnapshot(at.Add(time.Millisecond), "new-a", "new-b", "unchanged")))
			// Ingestion left ownership on the removed boards; the operator confirms
			// each swap, moving the full client/subclient chain onto the new boards.
			revision := func(board int64) int64 {
				var rev int64
				require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT COALESCE((SELECT revision FROM hosted_account_asset WHERE organization_id=$1 AND kind=7 AND asset_id=$2),0)`, r.orgID, board).Scan(&rev))
				return rev
			}
			for _, swap := range [][2]string{{"old-a", "new-a"}, {"old-b", "new-b"}} {
				oldBoard, newBoard := r.boardID(t, swap[0]), r.boardID(t, swap[1])
				require.NoError(t, svc.ReplaceHashboard(t.Context(), r.user, r.orgID, &pb.ReplaceAccountHashboardRequest{
					AccountId:        root,
					OldBoard:         &pb.HashboardAllocationSelection{Id: oldBoard, ExpectedRevision: revision(oldBoard)},
					ReplacementBoard: &pb.HashboardAllocationSelection{Id: newBoard, ExpectedRevision: revision(newBoard)},
				}))
			}
			require.Equal(t, 2, replacementEventCount(t, r))
			switch action {
			case "move site":
				_, err = r.db.ExecContext(t.Context(), `UPDATE device SET site_id=$2 WHERE id=$1`, r.deviceID, site.ID)
			case "change identifier":
				_, err = r.db.ExecContext(t.Context(), `UPDATE device SET device_identifier='moved-controller' WHERE id=$1`, r.deviceID)
			case "delete":
				_, err = r.db.ExecContext(t.Context(), `UPDATE device SET deleted_at=clock_timestamp() WHERE id=$1`, r.deviceID)
			}
			require.NoError(t, err)
			// The placement trigger closes every open interval on the device at one
			// boundary and (unless deleted) reopens it with the new placement.
			var closeBoundary time.Time
			for i, serial := range []string{"new-a", "new-b", "unchanged"} {
				board := r.boardID(t, serial)
				require.Equal(t, [2]int64{client, child}, replacementOwner(t, r, board))
				var end time.Time
				require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT max(ended_at) FROM hosted_account_asset_interval WHERE organization_id=$1 AND kind=7 AND asset_id=$2`, r.orgID, board).Scan(&end))
				if i == 0 {
					closeBoundary = end.UTC()
				}
				require.Equal(t, closeBoundary, end.UTC(), "all placements close at one boundary")
				var open int
				require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT count(*) FROM hosted_account_asset_interval WHERE organization_id=$1 AND kind=7 AND asset_id=$2 AND ended_at IS NULL`, r.orgID, board).Scan(&open))
				if action == "delete" {
					require.Zero(t, open)
					continue
				}
				require.Equal(t, 1, open)
				var start time.Time
				var matchesPlacement bool
				var owner, subowner int64
				require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT i.started_at,i.client_id,i.subclient_id,
				 i.site_id IS NOT DISTINCT FROM d.site_id AND i.device_identifier=d.device_identifier
				 FROM hosted_account_asset_interval i JOIN device d ON d.id=i.device_id
				 WHERE i.organization_id=$1 AND i.kind=7 AND i.asset_id=$2 AND i.ended_at IS NULL`, r.orgID, board).Scan(&start, &owner, &subowner, &matchesPlacement))
				require.Equal(t, closeBoundary, start.UTC(), "new placement must start at the shared close boundary")
				require.Equal(t, [2]int64{client, child}, [2]int64{owner, subowner})
				require.True(t, matchesPlacement)
			}
		})
	}
}
