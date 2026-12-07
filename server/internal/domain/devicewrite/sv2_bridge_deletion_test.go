package devicewrite_test

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPrepareDeletionRejectsSV2BridgedDeviceUntilReplacedOrCleared(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)

	sv2Cfg, err := db.WithTransaction(ctx, database.DB, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name: "SV2 Pool",
			Slots: []poolconfigurations.SlotOptions{{
				URL:      "stratum2+tcp://pool.example:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72",
				Username: "worker",
			}},
		})
	})
	require.NoError(t, err)

	sv1Cfg, err := db.WithTransaction(ctx, database.DB, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name: "SV1 Pool",
			Slots: []poolconfigurations.SlotOptions{{
				URL:      "stratum+tcp://pool.example:3333",
				Username: "worker",
			}},
		})
	})
	require.NoError(t, err)

	setupBridgedDevice := func(t *testing.T, verify bool) (poolconfigurations.AssignmentTarget, string) {
		t.Helper()
		dev := database.CreateDevice(orgID, "antminer")
		target := poolconfigurations.AssignmentTarget{
			Kind:     poolconfigurations.TargetDevice,
			ID:       dev.DatabaseID,
			DeviceID: dev.DatabaseID,
		}
		op, assignErr := db.WithTransaction(ctx, database.DB, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
			return repo.Assign(ctx, q, scope, user.DatabaseID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
				Target:          target,
				ReviewedBinding: `{"sv2_bridge":true}`,
			}})
		})
		require.NoError(t, assignErr)
		if verify {
			attempt, claimErr := db.WithTransaction(ctx, database.DB, func(q sqlc.Querier) (int32, error) {
				return repo.ClaimTarget(ctx, q, scope, op.ID, target)
			})
			require.NoError(t, claimErr)
			require.NoError(t, db.WithTransactionNoResult(ctx, database.DB, func(q sqlc.Querier) error {
				return repo.FinishTarget(ctx, q, scope, op.ID, target, attempt, "verified", "")
			}))
		}
		return target, dev.ID
	}

	tryPrepare := func(identifier string) error {
		return db.WithTransactionNoResult(ctx, database.DB, func(q sqlc.Querier) error {
			return devicewrite.PrepareDeletion(ctx, q, orgID, []string{identifier})
		})
	}

	t.Run("pending bridged apply blocks unpair", func(t *testing.T) {
		_, identifier := setupBridgedDevice(t, false)
		err := tryPrepare(identifier)
		require.True(t, fleeterror.IsFailedPreconditionError(err))
		require.ErrorContains(t, err, "Stratum V2 translation bridge")
	})

	t.Run("verified bridged apply blocks unpair until replaced by confirmed non-bridged apply", func(t *testing.T) {
		target, identifier := setupBridgedDevice(t, true)
		err := tryPrepare(identifier)
		require.True(t, fleeterror.IsFailedPreconditionError(err))
		require.ErrorContains(t, err, "Stratum V2 translation bridge")

		// A strictly newer confirmed non-bridged apply releases the bridge dependency.
		op2, err := db.WithTransaction(ctx, database.DB, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
			return repo.Assign(ctx, q, scope, user.DatabaseID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
				Target:          target,
				ExpectedVersion: 1,
				ReviewedBinding: `{"sv2_bridge":false}`,
			}})
		})
		require.NoError(t, err)
		attempt2, err := db.WithTransaction(ctx, database.DB, func(q sqlc.Querier) (int32, error) {
			return repo.ClaimTarget(ctx, q, scope, op2.ID, target)
		})
		require.NoError(t, err)
		require.NoError(t, db.WithTransactionNoResult(ctx, database.DB, func(q sqlc.Querier) error {
			return repo.FinishTarget(ctx, q, scope, op2.ID, target, attempt2, "verified", "")
		}))

		require.NoError(t, tryPrepare(identifier))
	})

	t.Run("verified bridged apply allows unpair after completed clear", func(t *testing.T) {
		target, identifier := setupBridgedDevice(t, true)
		err := tryPrepare(identifier)
		require.True(t, fleeterror.IsFailedPreconditionError(err))

		reviewID := uuid.New()
		targetsJSON, err := json.Marshal([]poolconfigurations.RemovalReviewTarget{{
			Change:            poolconfigurations.AssignmentChange{Target: target, ExpectedVersion: 1},
			Binding:           `{"sv2_bridge":true}`,
			RevisionID:        sv2Cfg.RevisionID,
			VerificationState: "verified",
			ClearSupported:    true,
		}})
		require.NoError(t, err)

		require.NoError(t, db.WithTransactionNoResult(ctx, database.DB, func(q sqlc.Querier) error {
			rev, revErr := q.GetPoolConfigurationRevision(ctx, sqlc.GetPoolConfigurationRevisionParams{
				OrganizationID:  scope.OrganizationID,
				ConfigurationID: sv2Cfg.ID,
				RevisionID:      sv2Cfg.RevisionID,
			})
			if revErr != nil {
				return revErr
			}
			if _, err := q.CreatePoolConfigurationReview(ctx, sqlc.CreatePoolConfigurationReviewParams{
				ReviewID:             reviewID.String(),
				OrganizationID:       scope.OrganizationID,
				ConfigurationID:      sv2Cfg.ID,
				ActorID:              user.DatabaseID,
				ConfigurationVersion: sv2Cfg.Version,
				AssignmentVersion:    1,
				Name:                 sv2Cfg.Name,
				Slots:                rev.Slots,
				Targets:              targetsJSON,
				Kind:                 "remove",
			}); err != nil {
				return err
			}
			if _, err := q.EnqueuePoolRemoval(ctx, sqlc.EnqueuePoolRemovalParams{
				ReviewID:           reviewID.String(),
				KeepDeviceSettings: false,
			}); err != nil {
				return err
			}
			if _, err := q.AcceptPoolRemoval(ctx, sqlc.AcceptPoolRemovalParams{RemovalID: reviewID}); err != nil {
				return err
			}
			if _, err := q.FinishPoolRemoval(ctx, sqlc.FinishPoolRemovalParams{
				RemovalID: reviewID,
				State:     "completed",
			}); err != nil {
				return err
			}
			return repo.RetireAssignment(ctx, q, scope, target, 1)
		}))

		require.NoError(t, tryPrepare(identifier))
	})
}
