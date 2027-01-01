package command

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/curtailment/models"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// A closed-loop event locks its site before it has a target. A mining change that
// Fleet accepted just before must not start boards while the event owns the site.
func TestQueuedMiningChangeYieldsToAnEventThatStartedAfterAdmission(t *testing.T) {
	for name, request := range map[string]sdk.ContainerMiningRequest{
		"wake":   {Action: "set_mining", Mining: new(true)},
		"resume": {Action: sdk.ContainerMiningResume},
	} {
		t.Run(name, func(t *testing.T) {
			f := setupContainerMiningSiteTest(t)
			f.move(t, f.siteA)
			message := f.enqueue(t, request, f.siteA)
			startClosedLoopCurtailment(t, f.conn, f.orgID, f.siteA, f.session.UserID)
			_, _, err := f.execution.executeQueuedCommand(t.Context(), message)
			require.True(t, fleeterror.IsFailedPreconditionError(err), "%v", err)
			require.ErrorContains(t, err, "active curtailment event")
			require.Zero(t, f.miner.calls)
		})
	}
	t.Run("another site", func(t *testing.T) {
		f := setupContainerMiningSiteTest(t)
		f.move(t, f.siteA)
		message := f.enqueue(t, sdk.ContainerMiningRequest{Action: "set_mining", Mining: new(true)}, f.siteA)
		startClosedLoopCurtailment(t, f.conn, f.orgID, f.siteB, f.session.UserID)
		_, _, err := f.execution.executeQueuedCommand(t.Context(), message)
		require.NoError(t, err)
		require.Equal(t, 1, f.miner.calls)
	})
	// The controller ignores a repeated stop, so the event could not stop this tank again.
	t.Run("tank start", func(t *testing.T) {
		svc, conn, deviceID, _, payload := setupTankMiningExecution(t)
		payload.Mining = new(true)
		var siteID int64
		require.NoError(t, conn.QueryRowContext(t.Context(), `INSERT INTO site(org_id,name,slug) VALUES($1,'Site','site') RETURNING id`, payload.OrgID).Scan(&siteID))
		_, err := conn.ExecContext(t.Context(), `UPDATE device SET site_id=$1 WHERE id=$2`, siteID, deviceID)
		require.NoError(t, err)
		payload.SiteID = siteID
		userID, err := sqlc.New(conn).CreateUser(t.Context(), sqlc.CreateUserParams{UserID: "tank", Username: "tank", PasswordHash: "unused", CreatedAt: time.Now()})
		require.NoError(t, err)
		startClosedLoopCurtailment(t, conn, payload.OrgID, siteID, userID)
		controller := &executionTankController{}
		require.ErrorContains(t, svc.executeTankMining(t.Context(), deviceID, payload.OrgID, payload, controller), "active curtailment event")
		require.Zero(t, controller.writes)
	})
}

func startClosedLoopCurtailment(t *testing.T, conn *sql.DB, orgID, siteID, userID int64) {
	t.Helper()
	actor := "queued-mining-test"
	_, err := sqlstores.NewSQLCurtailmentStore(conn).InsertEventWithTargets(t.Context(), models.InsertEventParams{
		EventUUID: uuid.New(), OrgID: orgID, State: models.EventStatePending, Mode: models.ModeFullFleet, Strategy: models.StrategyLeastEfficientFirst,
		Level: models.LevelFull, Priority: models.PriorityNormal, LoopType: models.LoopTypeClosed, ScopeType: models.ScopeTypeSite, ScopeJSON: fmt.Appendf(nil, `{"site_id":%d}`, siteID),
		ModeParamsJSON: []byte(`{}`), DecisionSnapshotJSON: []byte(`{}`), RestoreBatchSize: 10, EffectiveBatchSize: 10,
		SourceActorType: models.SourceActorUser, SourceActorID: &actor, Reason: actor, CreatedByUserID: userID,
	}, nil)
	require.NoError(t, err)
}
