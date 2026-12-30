package hostedaccounts_test

import (
	"fmt"
	"testing"

	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestPortalQueuedWorkRetainsLiveKeyAuthority(t *testing.T) {
	for _, retry := range []bool{false, true} {
		for _, restriction := range []string{"revoked", "expired", "narrowed"} {
			t.Run(fmt.Sprintf("%s/retry=%t", restriction, retry), func(t *testing.T) {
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
				selectedCtx, err := hostedaccounts.WithRequestAccountID(f.sessionContext(t), f.account.AccountID)
				require.NoError(t, err)
				config, err := service.Create(selectedCtx, f.account.AccountID, poolconfigurations.RevisionOptions{Name: "Customer", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example.com", Username: "payout", WorkerTemplate: "{miner_name}"}}})
				require.NoError(t, err)
				review, err := service.ReviewBoards(keyCtx, f.account.AccountID, config.ID, config.Version, poolconfigurations.BoardSelection{HashboardIDs: []int64{boards[0].HashboardID}})
				require.NoError(t, err)
				saved, err := service.ConfirmReview(keyCtx, f.account.AccountID, review.ID, poolconfigurations.Confirmation{})
				require.NoError(t, err)
				if retry {
					original := saved.Operation.ID
					_, err = f.db.ExecContext(t.Context(), `UPDATE pool_configuration_operation_target SET state='failed',result_code='unavailable',attempts=1 WHERE operation_id=$1`, original)
					require.NoError(t, err)
					review, err = service.ReviewRetry(keyCtx, f.account.AccountID, original, []poolconfigurations.AssignmentTarget{{Kind: poolconfigurations.TargetInstallation, ID: boards[0].InstallationID}})
					require.NoError(t, err)
					saved, err = service.ConfirmReview(keyCtx, f.account.AccountID, review.ID, poolconfigurations.Confirmation{})
					require.NoError(t, err)
					require.NotEqual(t, original, saved.Operation.ID)
				}
				operation := saved.Operation.ID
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
}
