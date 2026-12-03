package migrations_test

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/migrations"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestHostedReportingOwnerRemovalRequeuesBlockedNotifications(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	down, err := migrations.Current.ReadFile("current/001120_shared_drop_hosted_reporting_owner.down.sql")
	require.NoError(t, err)
	_, err = database.DB.ExecContext(t.Context(), string(down))
	require.NoError(t, err)
	actor := database.CreateSuperAdminUser()
	blocked, sent := uuid.NewString(), uuid.NewString()
	// Stored work in the previous format names its owner in the projection and
	// in the fingerprint.
	legacy := `{"kind":"ad_hoc","ownerUserId":"someone","reasons":["request_open"],"request":{"ownerUserId":"someone","scope":"export"}}`
	_, err = database.DB.ExecContext(t.Context(), `INSERT INTO hosted_report_queue(queue_id,organization_id,account_id,work_key,owner_id,site_ids,projection,fingerprint,notification_status,attempts,delivered_channel_ids)
 SELECT q.id,$2,a.id,q.id,$3,'{7}',$5::jsonb,'legacy-'||q.id,q.status,2,'{9}' FROM hosted_account a CROSS JOIN (VALUES($1,'blocked'),($4,'sent')) q(id,status)
 WHERE a.organization_id=$2 AND a.depth=0`, blocked, actor.OrganizationID, actor.DatabaseID, sent, legacy)
	require.NoError(t, err)
	_, err = database.DB.ExecContext(t.Context(), `INSERT INTO hosted_reporting_inputs(organization_id,account_id,revision,updated_by,source_ref,configuration,site_ids)
 SELECT $1,a.id,1,$2,'fixture',jsonb_build_object('timezone','UTC','schedule',jsonb_build_object('ownerUserId','someone','sourceRef','calendar')),'{}'
 FROM hosted_account a WHERE a.organization_id=$1 AND a.depth=0`, actor.OrganizationID, actor.DatabaseID)
	require.NoError(t, err)

	up, err := migrations.Current.ReadFile("current/001120_shared_drop_hosted_reporting_owner.up.sql")
	require.NoError(t, err)
	_, err = database.DB.ExecContext(t.Context(), string(up))
	require.NoError(t, err)

	var status string
	var attempts int
	var retried int
	require.NoError(t, database.DB.QueryRowContext(t.Context(), `SELECT q.notification_status,q.attempts,(SELECT count(*) FROM hosted_report_queue_event e WHERE e.queue_internal_id=q.id AND e.kind='retry')
 FROM hosted_report_queue q WHERE q.queue_id=$1`, blocked).Scan(&status, &attempts, &retried))
	require.Equal(t, "pending", status, "a notification blocked by its owner is sent like any other live item")
	require.Zero(t, attempts)
	require.Equal(t, 1, retried, "the requeue is recorded in the item's history")
	require.NoError(t, database.DB.QueryRowContext(t.Context(), `SELECT notification_status FROM hosted_report_queue WHERE queue_id=$1`, sent).Scan(&status))
	require.Equal(t, "sent", status, "other notifications keep their status")
	var stored sqlc.HostedReportQueue
	require.NoError(t, database.DB.QueryRowContext(t.Context(), `SELECT account_id,generation,attempts,delivered_channel_ids,projection FROM hosted_report_queue WHERE queue_id=$1`, sent).Scan(&stored.AccountID, &stored.Generation, &stored.Attempts, pq.Array(&stored.DeliveredChannelIds), &stored.Projection))
	require.JSONEq(t, `{"kind":"ad_hoc","reasons":["request_open"],"request":{"scope":"export"}}`, string(stored.Projection))
	require.EqualValues(t, 2, stored.Attempts)
	require.Equal(t, []int64{9}, stored.DeliveredChannelIds)
	// The queue upsert of the same work after the upgrade changes nothing, so
	// the item keeps its notification state.
	_, err = sqlc.New(database.DB).UpsertHostedReportQueue(t.Context(), sqlc.UpsertHostedReportQueueParams{QueueID: uuid.NewString(), OrganizationID: actor.OrganizationID, AccountID: stored.AccountID, WorkKey: sent, SiteIds: []int64{7}, Projection: json.RawMessage(`{"request":{"scope":"export"},"reasons":["request_open"],"kind":"ad_hoc"}`), NotificationStatus: "pending", NowAt: time.Now()})
	require.ErrorIs(t, err, sql.ErrNoRows, "unchanged work is not notified again")
	var generation int64
	require.NoError(t, database.DB.QueryRowContext(t.Context(), `SELECT generation FROM hosted_report_queue WHERE queue_id=$1`, sent).Scan(&generation))
	require.Equal(t, stored.Generation, generation)
	var schedule string
	require.NoError(t, database.DB.QueryRowContext(t.Context(), `SELECT configuration->>'schedule' FROM hosted_reporting_inputs WHERE organization_id=$1`, actor.OrganizationID).Scan(&schedule))
	require.JSONEq(t, `{"sourceRef":"calendar"}`, schedule)
	_, err = database.DB.ExecContext(t.Context(), `UPDATE hosted_report_queue SET notification_status='blocked' WHERE queue_id=$1`, sent)
	require.Error(t, err, "notifications can no longer be blocked")
	_, err = database.DB.ExecContext(t.Context(), string(down))
	require.ErrorContains(t, err, "without owners prevents rollback", "the previous schema cannot read rows without owners")
	for _, table := range []string{"hosted_report", "hosted_report_request", "hosted_report_queue"} {
		var exists bool
		require.NoError(t, database.DB.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name=$1 AND column_name='owner_id')`, table).Scan(&exists))
		require.False(t, exists, table)
	}
}
