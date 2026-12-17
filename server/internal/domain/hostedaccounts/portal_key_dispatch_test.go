package hostedaccounts_test

import (
	"testing"

	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPortalQueuedWorkRetainsLiveKeyAuthority(t *testing.T) {
	for _, restriction := range []string{"revoked", "expired", "narrowed"} {
		t.Run(restriction, func(t *testing.T) {
			f := newPoolStepUpFixture(t)
			_, _, _, cipher, _ := poolFixture(t, f.fixture)
			module, controller := f.miningModule(t)
			_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','board-' || id::text) WHERE module_id=$1`, module)
			require.NoError(t, err)
			require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(6, module, 0)))
			boards, err := sqlc.New(f.db).ListPoolSelectionBoards(t.Context(), sqlc.ListPoolSelectionBoardsParams{OrgID: f.org, ModuleIds: []int64{module}})
			require.NoError(t, err)
			keyCtx, issued, keyID := f.keyContext(t, hostedaccounts.MachineCapabilities)
			keyCtx, err = hostedaccounts.WithRequestAccountID(keyCtx, f.account.AccountID)
			require.NoError(t, err)
			reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
			service := poolconfigurations.NewService(f.db, poolconfigurations.NewRepository(cipher), f.pools, reviewer)
			operation, err := service.SetHashboardPools(keyCtx, &pb.SetHashboardPoolsRequest{AccountId: f.account.AccountID, RequestId: uuid.NewString(), WorkerName: &pb.HashboardWorkerName{Mode: "custom", Name: "portal-worker"}, HashboardIds: []int64{boards[0].HashboardID}, Pools: []*pb.HashboardPoolInput{{Url: "stratum+tcp://pool.example.com", Username: "payout"}}})
			require.NoError(t, err)
			restored, err := hostedaccounts.WithPoolOperationIdentity(t.Context(), sqlc.New(f.db), f.org, f.user, f.account.AccountID, operation)
			require.NoError(t, err)
			info, err := session.GetInfo(restored)
			require.NoError(t, err)
			require.True(t, info.AccountKey)
			require.Equal(t, keyID, info.APIKeyDatabaseID)
			target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: boards[0].InstallationID, DeviceID: controller}
			admit := func() error {
				return db.WithTransactionNoResult(restored, f.db, func(q sqlc.Querier) error {
					_, err := f.pools.AuthorizePoolEquipment(restored, q, poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}, f.user, target)
					return err
				})
			}
			require.NoError(t, admit())
			switch restriction {
			case "revoked":
				require.NoError(t, f.keys.Revoke(f.sessionContext(t), f.user, f.org, f.account.AccountID, issued.Key.KeyID))
			case "expired":
				_, err = f.db.ExecContext(t.Context(), `UPDATE api_key SET expires_at=now()-interval '1 second' WHERE id=$1`, keyID)
				require.NoError(t, err)
			case "narrowed":
				_, err = f.db.ExecContext(t.Context(), `UPDATE hosted_account_key SET capabilities=1 WHERE api_key_id=$1`, keyID)
				require.NoError(t, err)
			}
			require.Error(t, admit(), "every dispatch admission must recheck the saved key")
			require.Zero(t, f.verifier.calls, "machine requests never verify a human password")
		})
	}
}
