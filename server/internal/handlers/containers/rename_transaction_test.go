package containers_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"connectrpc.com/connect"
	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/activity"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	domain "github.com/block/proto-fleet/server/internal/domain/containers"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/handlers/containers"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestContainerRenameTransaction(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(db)
	org, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: "container-rename-transaction", Name: "Container rename transaction"})
	require.NoError(t, err)
	north, err := q.CreateSite(ctx, sqlc.CreateSiteParams{OrgID: org, Name: "North", Slug: "north"})
	require.NoError(t, err)
	south, err := q.CreateSite(ctx, sqlc.CreateSiteParams{OrgID: org, Name: "South", Slug: "south"})
	require.NoError(t, err)
	const identifier = "atomic-ct1"
	discovered := &discoverymodels.DiscoveredDevice{Device: pairingpb.Device{DeviceIdentifier: identifier, DeviceClass: commonpb.DeviceClass_DEVICE_CLASS_CONTAINER, Model: "CT1", Manufacturer: "Proto", DriverName: "proto", IpAddress: "192.0.2.1", Port: "8080", UrlScheme: "http"}, OrgID: org, IsActive: true}
	_, err = sqlstores.NewSQLDiscoveredDeviceStore(db).Save(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: org, DeviceIdentifier: identifier}, discovered)
	require.NoError(t, err)
	devices := sqlstores.NewSQLDeviceStore(db)
	require.NoError(t, devices.InsertDevice(ctx, &discovered.Device, org, identifier))
	require.NoError(t, devices.UpsertDevicePairing(ctx, &discovered.Device, org, "PAIRED"))
	_, err = db.ExecContext(ctx, "UPDATE device SET site_id=$1,serial_number='ATOMIC' WHERE org_id=$2 AND device_identifier=$3", north.ID, org, identifier)
	require.NoError(t, err)
	service := domain.NewService(sqlstores.NewSQLContainerStore(db)).WithActivity(activity.NewService(sqlstores.NewSQLActivityStore(db)))
	handler := containers.NewHandler(service)
	caller := handlerstest.CtxWithAssignments(t, org, handlerstest.SiteAssignment(north.ID, authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermMinerRename))
	rename := func(c context.Context, name string) (string, error) {
		r, e := handler.RenameContainer(c, connect.NewRequest(&pb.RenameContainerRequest{DeviceIdentifier: identifier, Name: name}))
		if e != nil {
			return "", e
		}
		return r.Msg.Name, nil
	}
	saved := func(t *testing.T) sql.NullString {
		t.Helper()
		var name sql.NullString
		require.NoError(t, db.QueryRowContext(ctx, "SELECT custom_name FROM device WHERE org_id=$1 AND device_identifier=$2", org, identifier).Scan(&name))
		return name
	}
	events := func(t *testing.T) int {
		t.Helper()
		var n int
		require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM activity_log WHERE organization_id=$1 AND event_type='container.renamed'", org).Scan(&n))
		return n
	}
	reset := func(t *testing.T) {
		t.Helper()
		_, e := db.ExecContext(ctx, "UPDATE device SET site_id=$1,custom_name=NULL WHERE org_id=$2 AND device_identifier=$3", north.ID, org, identifier)
		require.NoError(t, e)
	}
	t.Run("activity failure rolls back the name", func(t *testing.T) {
		before := events(t)
		_, e := db.ExecContext(ctx, "ALTER TABLE activity_log ADD CONSTRAINT reject_container_rename CHECK(event_type <> 'container.renamed')")
		require.NoError(t, e)
		t.Cleanup(func() {
			_, e := db.ExecContext(ctx, "ALTER TABLE activity_log DROP CONSTRAINT reject_container_rename")
			require.NoError(t, e)
			reset(t)
		})
		name, e := rename(caller, "No event")
		require.Error(t, e)
		require.Empty(t, name)
		require.False(t, saved(t).Valid)
		require.Equal(t, before, events(t))
	})
	t.Run("commit failure rolls back the name and activity", func(t *testing.T) {
		before := events(t)
		_, e := db.ExecContext(ctx, `CREATE FUNCTION reject_container_rename_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'container rename commit rejected'; RETURN NEW; END; $$;
   CREATE CONSTRAINT TRIGGER reject_container_rename_commit AFTER UPDATE ON device DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_container_rename_commit()`)
		require.NoError(t, e)
		t.Cleanup(func() {
			_, e := db.ExecContext(ctx, "DROP TRIGGER reject_container_rename_commit ON device; DROP FUNCTION reject_container_rename_commit()")
			require.NoError(t, e)
			reset(t)
		})
		name, e := rename(caller, "No commit")
		require.ErrorContains(t, e, "container rename commit rejected")
		require.Empty(t, name)
		require.False(t, saved(t).Valid)
		require.Equal(t, before, events(t))
	})
	wait := func(t *testing.T, blocker int) int {
		t.Helper()
		var pid int
		require.Eventually(t, func() bool {
			e := db.QueryRowContext(ctx, "SELECT COALESCE((SELECT pid FROM pg_stat_activity WHERE datname=current_database() AND $1::integer=ANY(pg_blocking_pids(pid)) LIMIT 1),0)", blocker).Scan(&pid)
			return e == nil && pid != 0
		}, 5*time.Second, 10*time.Millisecond)
		return pid
	}
	type result struct {
		name string
		err  error
	}
	start := func(t *testing.T) (context.CancelFunc, <-chan result) {
		t.Helper()
		c, cancel := context.WithTimeout(caller, 10*time.Second)
		t.Cleanup(cancel)
		done := make(chan result, 1)
		go func() { n, e := rename(c, "Blocked rename"); done <- result{n, e} }()
		return cancel, done
	}
	receive := func(t *testing.T, done <-chan result) result {
		t.Helper()
		select {
		case r := <-done:
			return r
		case <-time.After(5 * time.Second):
			t.Fatal("rename did not finish")
			return result{}
		}
	}
	move := func(t *testing.T) (*sql.Tx, int) {
		t.Helper()
		tx, e := db.BeginTx(ctx, nil)
		require.NoError(t, e)
		t.Cleanup(func() { _ = tx.Rollback() })
		var pid int
		require.NoError(t, tx.QueryRowContext(ctx, "UPDATE device SET site_id=$1 WHERE org_id=$2 AND device_identifier=$3 RETURNING pg_backend_pid()", south.ID, org, identifier).Scan(&pid))
		return tx, pid
	}
	for _, trial := range []struct {
		name   string
		commit bool
		delay  time.Duration
	}{{name: "immediate rollback"}, {name: "delayed rollback", delay: 250 * time.Millisecond}, {name: "immediate commit", commit: true}, {name: "delayed commit", commit: true, delay: 250 * time.Millisecond}} {
		t.Run("cancellation before "+trial.name, func(t *testing.T) {
			t.Cleanup(func() { reset(t) })
			before := events(t)
			tx, blocker := move(t)
			cancel, done := start(t)
			pid := wait(t, blocker)
			cancel()
			r := receive(t, done)
			time.Sleep(trial.delay)
			if trial.commit {
				require.NoError(t, tx.Commit())
			} else {
				require.NoError(t, tx.Rollback())
			}
			require.ErrorIs(t, r.err, context.Canceled)
			require.Empty(t, r.name)
			require.Eventually(t, func() bool {
				var finished bool
				e := db.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT 1 FROM pg_stat_activity WHERE pid=$1 AND xact_start IS NOT NULL)", pid).Scan(&finished)
				return e == nil && finished
			}, 5*time.Second, 10*time.Millisecond)
			require.False(t, saved(t).Valid)
			require.Equal(t, before, events(t))
		})
	}
	t.Run("activity uses the stored name and time after the wait", func(t *testing.T) {
		t.Cleanup(func() { reset(t) })
		before := events(t)
		tx, blocker := move(t)
		_, done := start(t)
		wait(t, blocker)
		var after time.Time
		require.NoError(t, db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&after))
		require.NoError(t, tx.Rollback())
		r := receive(t, done)
		require.NoError(t, r.err)
		require.Equal(t, "Blocked rename", r.name)
		require.Equal(t, before+1, events(t))
		var name string
		var at time.Time
		require.NoError(t, db.QueryRowContext(ctx, "SELECT metadata->>'name',created_at FROM activity_log WHERE organization_id=$1 AND event_type='container.renamed' ORDER BY id DESC LIMIT 1", org).Scan(&name, &at))
		require.Equal(t, r.name, name)
		require.False(t, at.Before(after))
		name, err = rename(caller, "")
		require.NoError(t, err)
		require.Equal(t, "Container ATOMIC", name)
		var cleared bool
		require.NoError(t, db.QueryRowContext(ctx, "SELECT metadata->>'name',(metadata->>'custom_name_cleared')::boolean FROM activity_log WHERE organization_id=$1 AND event_type='container.renamed' ORDER BY id DESC LIMIT 1", org).Scan(&name, &cleared))
		require.Equal(t, "Container ATOMIC", name)
		require.True(t, cleared)
	})
	t.Run("site write can lock the device while rename waits", func(t *testing.T) {
		t.Cleanup(func() { reset(t) })
		before := events(t)
		tx, e := db.BeginTx(ctx, nil)
		require.NoError(t, e)
		defer tx.Rollback()
		_, e = sqlc.New(tx).LockSiteForWrite(ctx, sqlc.LockSiteForWriteParams{ID: north.ID, OrgID: org})
		require.NoError(t, e)
		var pid int
		require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid))
		_, done := start(t)
		wait(t, pid)
		var id int64
		require.NoError(t, tx.QueryRowContext(ctx, "SELECT id FROM device WHERE org_id=$1 AND device_identifier=$2 FOR UPDATE NOWAIT", org, identifier).Scan(&id))
		_, e = tx.ExecContext(ctx, "UPDATE device SET site_id=NULL WHERE id=$1", id)
		require.NoError(t, e)
		require.NoError(t, tx.Commit())
		r := receive(t, done)
		require.True(t, fleeterror.IsNotFoundError(r.err), "got %v", r.err)
		require.Empty(t, r.name)
		require.False(t, saved(t).Valid)
		require.Equal(t, before, events(t))
	})
}
