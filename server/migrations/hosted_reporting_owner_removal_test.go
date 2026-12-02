package migrations_test

import (
	"testing"

	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/migrations"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestHostedReportingOwnerRemovalRequeuesBlockedNotifications(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	down, err := migrations.Current.ReadFile("current/001119_shared_drop_hosted_reporting_owner.down.sql")
	require.NoError(t, err)
	_, err = database.DB.ExecContext(t.Context(), string(down))
	require.NoError(t, err)
	actor := database.CreateSuperAdminUser()
	blocked, sent := uuid.NewString(), uuid.NewString()
	_, err = database.DB.ExecContext(t.Context(), `INSERT INTO hosted_report_queue(queue_id,organization_id,account_id,work_key,owner_id,site_ids,projection,fingerprint,notification_status,attempts)
 SELECT q.id,$2,a.id,q.id,$3,'{}','{}',q.id,q.status,2 FROM hosted_account a CROSS JOIN (VALUES($1,'blocked'),($4,'sent')) q(id,status)
 WHERE a.organization_id=$2 AND a.depth=0`, blocked, actor.OrganizationID, actor.DatabaseID, sent)
	require.NoError(t, err)
	_, err = database.DB.ExecContext(t.Context(), `INSERT INTO hosted_reporting_inputs(organization_id,account_id,revision,updated_by,source_ref,configuration,site_ids)
 SELECT $1,a.id,1,$2,'fixture',jsonb_build_object('timezone','UTC','schedule',jsonb_build_object('ownerUserId','someone','sourceRef','calendar')),'{}'
 FROM hosted_account a WHERE a.organization_id=$1 AND a.depth=0`, actor.OrganizationID, actor.DatabaseID)
	require.NoError(t, err)

	up, err := migrations.Current.ReadFile("current/001119_shared_drop_hosted_reporting_owner.up.sql")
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
	var schedule string
	require.NoError(t, database.DB.QueryRowContext(t.Context(), `SELECT configuration->>'schedule' FROM hosted_reporting_inputs WHERE organization_id=$1`, actor.OrganizationID).Scan(&schedule))
	require.JSONEq(t, `{"sourceRef":"calendar"}`, schedule)
	_, err = database.DB.ExecContext(t.Context(), `UPDATE hosted_report_queue SET notification_status='blocked' WHERE queue_id=$1`, sent)
	require.Error(t, err, "notifications can no longer be blocked")
	for _, table := range []string{"hosted_report", "hosted_report_request", "hosted_report_queue"} {
		var exists bool
		require.NoError(t, database.DB.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name=$1 AND column_name='owner_id')`, table).Scan(&exists))
		require.False(t, exists, table)
	}
}
