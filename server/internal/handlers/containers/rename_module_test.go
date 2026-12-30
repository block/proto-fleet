package containers_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	inventorypb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/activity"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	domain "github.com/block/proto-fleet/server/internal/domain/containers"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	inventorydomain "github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	telemetry "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/handlers/containers"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenameModule(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(db)
	orgID, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: "rename-module", Name: "Rename module"})
	require.NoError(t, err)
	site, err := q.CreateSite(ctx, sqlc.CreateSiteParams{OrgID: orgID, Name: "North", Slug: "north"})
	require.NoError(t, err)
	other, err := q.CreateSite(ctx, sqlc.CreateSiteParams{OrgID: orgID, Name: "South", Slug: "south"})
	require.NoError(t, err)
	device := &discoverymodels.DiscoveredDevice{Device: pairingpb.Device{DeviceIdentifier: "rename-ct1", DeviceClass: commonpb.DeviceClass_DEVICE_CLASS_CONTAINER, SerialNumber: "rename-serial", Model: "CT1", Manufacturer: "Proto", DriverName: "proto", IpAddress: "192.0.2.21", Port: "8080", UrlScheme: "http"}, OrgID: orgID, IsActive: true}
	_, err = sqlstores.NewSQLDiscoveredDeviceStore(db).Save(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: orgID, DeviceIdentifier: device.DeviceIdentifier}, device)
	require.NoError(t, err)
	devices := sqlstores.NewSQLDeviceStore(db)
	require.NoError(t, devices.InsertDevice(ctx, &device.Device, orgID, device.DeviceIdentifier))
	require.NoError(t, devices.UpsertDevicePairing(ctx, &device.Device, orgID, "PAIRED"))
	_, err = db.ExecContext(ctx, `UPDATE device SET site_id=$1 WHERE org_id=$2 AND device_identifier=$3`, site.ID, orgID, device.DeviceIdentifier)
	require.NoError(t, err)

	store, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	base := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	module := func(position int32, reportedID string, at time.Time) sdk.ContainerModule {
		return sdk.ContainerModule{Position: position, ReportedID: reportedID, IdentityConfirmed: true, State: sdk.MinerStatusActive, ObservedAt: at}
	}
	// pollAs reports one module at position 1 of the given tank with the given
	// identity; module "two" stays in tank 1.
	pollAs := func(at time.Time, tank int, identity string) {
		t.Helper()
		first := []sdk.ContainerModule{module(2, "two", at)}
		var second []sdk.ContainerModule
		if tank == 1 {
			first = append([]sdk.ContainerModule{module(1, identity, at)}, first...)
		} else {
			second = []sdk.ContainerModule{module(1, identity, at)}
		}
		snapshot := &sdk.ContainerSnapshot{ObservedAt: at, TopologyComplete: true, Tanks: []sdk.ContainerTank{{Position: 1, Modules: first}, {Position: 2, Modules: second}}}
		require.NoError(t, store.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: device.DeviceIdentifier, Timestamp: at, Container: snapshot}))
	}
	poll := func(at time.Time, tankOfOne int) {
		t.Helper()
		pollAs(at, tankOfOne, "one")
	}
	poll(base, 1)
	var moduleID int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT id FROM container_module WHERE reported_id='one' AND retired_at IS NULL`).Scan(&moduleID))

	type renameEvent struct {
		siteID  sql.NullInt64
		name    string
		cleared bool
	}
	events := func(t *testing.T) []renameEvent {
		t.Helper()
		rows, err := db.QueryContext(t.Context(), `SELECT site_id, metadata->>'name', (metadata->>'custom_name_cleared')::boolean
			FROM activity_log WHERE organization_id=$1 AND event_type='module.renamed' ORDER BY id`, orgID)
		require.NoError(t, err)
		defer rows.Close()
		var result []renameEvent
		for rows.Next() {
			var event renameEvent
			require.NoError(t, rows.Scan(&event.siteID, &event.name, &event.cleared))
			result = append(result, event)
		}
		require.NoError(t, rows.Err())
		return result
	}
	service := domain.NewService(sqlstores.NewSQLContainerStore(db)).WithActivity(activity.NewService(sqlstores.NewSQLActivityStore(db)))
	handler := containers.NewHandler(service)
	reader := inventorydomain.NewService(sqlc.New(db))
	scopes := []inventorydomain.Scope{{OrgWide: true}}
	names := func(search string) []string {
		t.Helper()
		result, err := reader.List(ctx, orgID, &inventorypb.ListInventoryRequest{
			View: inventorypb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, SearchQuery: search,
			Sort: inventorypb.InventorySort_INVENTORY_SORT_NAME,
		}, scopes)
		require.NoError(t, err)
		found := make([]string, 0, len(result.Items))
		for _, item := range result.Items {
			found = append(found, item.Name)
		}
		return found
	}
	rename := func(caller context.Context, id int64, name string) error {
		_, err := handler.RenameModule(caller, connect.NewRequest(&pb.RenameModuleRequest{ModuleId: id, Name: name}))
		return err
	}
	required := []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermMinerRename}
	operator := handlerstest.CtxWithAssignments(t, orgID, handlerstest.SiteAssignment(site.ID, required...))

	require.Equal(t, []string{"Container rename-serial T1 M1", "Container rename-serial T1 M2"}, names(""))

	t.Run("requires rename and read permissions at the module site", func(t *testing.T) {
		for missing := range required {
			permissions := append(append([]string{}, required[:missing]...), required[missing+1:]...)
			caller := handlerstest.CtxWithAssignments(t, orgID, handlerstest.SiteAssignment(site.ID, permissions...))
			err := rename(caller, moduleID, "Denied")
			// A caller without a read permission cannot learn that the module exists.
			if required[missing] == authz.PermMinerRename {
				require.True(t, fleeterror.IsForbiddenError(err), "got %v", err)
			} else {
				require.True(t, fleeterror.IsNotFoundError(err), "missing %s: got %v", required[missing], err)
			}
		}
		elsewhere := handlerstest.CtxWithAssignments(t, orgID, handlerstest.SiteAssignment(other.ID, required...))
		require.True(t, fleeterror.IsNotFoundError(rename(elsewhere, moduleID, "Denied")))
		require.Empty(t, names("Denied"))
		require.Empty(t, events(t))
	})

	t.Run("rejects unknown modules and long names", func(t *testing.T) {
		require.True(t, fleeterror.IsNotFoundError(rename(operator, moduleID+1000, "Missing")))
		foreign := handlerstest.CtxWithAssignments(t, orgID+1000, handlerstest.OrgAssignment(required...))
		require.True(t, fleeterror.IsNotFoundError(rename(foreign, moduleID, "Foreign")))
		require.True(t, fleeterror.IsInvalidArgumentError(rename(operator, moduleID, strings.Repeat("n", 101))))
		require.True(t, fleeterror.IsInvalidArgumentError(rename(operator, moduleID, "line\nbreak")))
		require.Empty(t, events(t))
	})

	t.Run("shows the name in lists and search", func(t *testing.T) {
		require.NoError(t, rename(operator, moduleID, "  Spare PSU bay  "))
		require.Equal(t, []string{"Container rename-serial T1 M2", "Spare PSU bay"}, names(""))
		require.Equal(t, []string{"Spare PSU bay"}, names("spare psu"))
		// The computed position name no longer finds the renamed module.
		require.Empty(t, names("T1 M1"))
		require.Equal(t, []renameEvent{{siteID: sql.NullInt64{Int64: site.ID, Valid: true}, name: "Spare PSU bay"}}, events(t))
	})

	t.Run("rolls back the name when the activity insert fails", func(t *testing.T) {
		before := names("")
		recorded := events(t)
		_, err := db.ExecContext(ctx, `ALTER TABLE activity_log ADD CONSTRAINT test_reject_module_rename
			CHECK (event_type <> 'module.renamed') NOT VALID`)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := db.ExecContext(ctx, `ALTER TABLE activity_log DROP CONSTRAINT test_reject_module_rename`)
			require.NoError(t, err)
		})

		require.ErrorContains(t, rename(operator, moduleID, "Unaudited"), "test_reject_module_rename")
		require.Equal(t, before, names(""))
		require.Equal(t, recorded, events(t))
	})

	t.Run("rolls back the name and activity when commit fails", func(t *testing.T) {
		before := names("")
		recorded := events(t)
		_, err := db.ExecContext(ctx, `
			CREATE FUNCTION reject_module_rename_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'module rename commit rejected';
			END $$;
			CREATE CONSTRAINT TRIGGER reject_module_rename_commit AFTER UPDATE ON container_module
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_module_rename_commit()`)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := db.ExecContext(ctx, `
				DROP TRIGGER reject_module_rename_commit ON container_module;
				DROP FUNCTION reject_module_rename_commit()`)
			require.NoError(t, err)
		})

		err = rename(operator, moduleID, "Commit rejected")
		require.ErrorContains(t, err, "error committing tx")
		require.ErrorContains(t, err, "module rename commit rejected")
		require.Equal(t, before, names(""))
		require.Equal(t, recorded, events(t))
	})

	t.Run("keeps the name across polls", func(t *testing.T) {
		poll(base.Add(10*time.Second), 1)
		require.Equal(t, []string{"Container rename-serial T1 M2", "Spare PSU bay"}, names(""))
	})

	t.Run("keeps the name when the physical module moves", func(t *testing.T) {
		poll(base.Add(20*time.Second), 2)
		var tankPosition int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT t.position FROM container_module m JOIN container_tank t ON t.id=m.tank_id WHERE m.id=$1 AND m.retired_at IS NULL`, moduleID).Scan(&tankPosition))
		require.Equal(t, 2, tankPosition)
		require.Equal(t, []string{"Container rename-serial T1 M2", "Spare PSU bay"}, names(""))
	})

	t.Run("shows the name again when a missing identity returns", func(t *testing.T) {
		pollAs(base.Add(25*time.Second), 2, "")
		require.Equal(t, []string{"Container rename-serial T1 M2", "Container rename-serial T2 M1"}, names(""))
		poll(base.Add(30*time.Second), 2)
		require.Equal(t, []string{"Container rename-serial T1 M2", "Spare PSU bay"}, names(""))
	})

	t.Run("the write applies only to the authorized site and organization", func(t *testing.T) {
		recorded := events(t)
		require.True(t, fleeterror.IsNotFoundError(service.RenameModule(ctx, orgID, moduleID, "Moved", &other.ID)))
		require.True(t, fleeterror.IsNotFoundError(service.RenameModule(ctx, orgID, moduleID, "Moved", nil)))
		require.True(t, fleeterror.IsNotFoundError(service.RenameModule(ctx, orgID+1000, moduleID, "Moved", &site.ID)))
		require.Equal(t, []string{"Container rename-serial T1 M2", "Spare PSU bay"}, names(""))
		require.Equal(t, recorded, events(t))
	})

	t.Run("does not rename a module that the inventory does not list", func(t *testing.T) {
		recorded := events(t)
		for _, state := range []struct{ hide, show string }{
			{`UPDATE container_tank SET present=FALSE WHERE position=2`, `UPDATE container_tank SET present=TRUE WHERE position=2`},
			{`UPDATE discovered_device SET deleted_at=now()`, `UPDATE discovered_device SET deleted_at=NULL`},
		} {
			_, err := db.ExecContext(ctx, state.hide)
			require.NoError(t, err)
			require.True(t, fleeterror.IsNotFoundError(rename(operator, moduleID, "Hidden")))
			require.True(t, fleeterror.IsNotFoundError(service.RenameModule(ctx, orgID, moduleID, "Hidden", &site.ID)))
			_, err = db.ExecContext(ctx, state.show)
			require.NoError(t, err)
		}
		require.Equal(t, []string{"Container rename-serial T1 M2", "Spare PSU bay"}, names(""))
		require.Equal(t, recorded, events(t))
	})

	t.Run("restores the computed name when the name is cleared", func(t *testing.T) {
		recorded := events(t)
		require.NoError(t, rename(operator, moduleID, "   "))
		require.Equal(t, append(recorded, renameEvent{siteID: sql.NullInt64{Int64: site.ID, Valid: true}, cleared: true}), events(t))
		require.Equal(t, []string{"Container rename-serial T1 M2", "Container rename-serial T2 M1"}, names(""))
		require.Empty(t, names("spare psu"))
	})

	t.Run("a different module in the same position does not get the name", func(t *testing.T) {
		pollAs(base.Add(35*time.Second), 2, "")
		var unidentifiedID int64
		require.NoError(t, db.QueryRowContext(ctx, `SELECT id FROM container_module WHERE reported_id='' AND retired_at IS NULL`).Scan(&unidentifiedID))
		require.NoError(t, rename(operator, unidentifiedID, "No identity"))
		pollAs(base.Add(40*time.Second), 2, "")
		require.Equal(t, []string{"Container rename-serial T1 M2", "No identity"}, names(""))
		// Fleet cannot confirm that the identified module is the one that had the name.
		pollAs(base.Add(45*time.Second), 2, "three")
		require.Equal(t, []string{"Container rename-serial T1 M2", "Container rename-serial T2 M1"}, names(""))
	})

	t.Run("does not rename a retired module", func(t *testing.T) {
		// Module "one" is retired, because a different module is in its position.
		var retired bool
		require.NoError(t, db.QueryRowContext(ctx, `SELECT retired_at IS NOT NULL FROM container_module WHERE id=$1`, moduleID).Scan(&retired))
		require.True(t, retired)
		require.True(t, fleeterror.IsNotFoundError(rename(operator, moduleID, "Retired")))
		require.True(t, fleeterror.IsNotFoundError(service.RenameModule(ctx, orgID, moduleID, "Retired", &site.ID)))
	})

	// Ingestion refuses snapshots older than a site change. Finish polling first.
	poll(base.Add(50*time.Second), 2)
	moveDevice := func(t *testing.T) (*sql.Tx, int) {
		t.Helper()
		move, err := db.BeginTx(t.Context(), nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = move.Rollback() })
		var pid int
		require.NoError(t, move.QueryRowContext(t.Context(), `UPDATE device SET site_id=$1
			WHERE org_id=$2 AND device_identifier=$3 RETURNING pg_backend_pid()`, other.ID, orgID, device.DeviceIdentifier).Scan(&pid))
		return move, pid
	}
	waitForRename := func(t *testing.T, blockerPID int) int {
		t.Helper()
		var pid int
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			err := db.QueryRowContext(t.Context(), `SELECT COALESCE((
				SELECT pid FROM pg_stat_activity WHERE datname=current_database()
				AND $1::integer=ANY(pg_blocking_pids(pid)) LIMIT 1), 0)`, blockerPID).Scan(&pid)
			require.NoError(collect, err)
			require.NotZero(collect, pid, "rename must wait for the row lock")
		}, 5*time.Second, 10*time.Millisecond)
		return pid
	}
	const blockedName = "Former site"
	startRename := func(t *testing.T) (context.CancelFunc, <-chan error) {
		t.Helper()
		caller, cancel := context.WithTimeout(operator, 10*time.Second)
		t.Cleanup(cancel)
		result := make(chan error, 1)
		go func() { result <- rename(caller, moduleID, blockedName) }()
		return cancel, result
	}
	receiveRename := func(t *testing.T, result <-chan error) error {
		t.Helper()
		select {
		case err := <-result:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("rename did not return")
			return nil
		}
	}
	restoreDeviceSite := func(t *testing.T) {
		t.Helper()
		t.Cleanup(func() {
			_, err := db.ExecContext(ctx, `UPDATE device SET site_id=$1 WHERE org_id=$2 AND device_identifier=$3`,
				site.ID, orgID, device.DeviceIdentifier)
			require.NoError(t, err)
		})
	}

	for _, trial := range []struct {
		name   string
		commit bool
		delay  time.Duration
	}{
		{name: "immediate rollback"},
		{name: "delayed rollback", delay: 250 * time.Millisecond},
		{name: "immediate commit", commit: true},
		{name: "delayed commit", commit: true, delay: 250 * time.Millisecond},
	} {
		t.Run("cancels a blocked rename before "+trial.name, func(t *testing.T) {
			before := names("")
			recorded := events(t)
			move, blockerPID := moveDevice(t)
			cancel, result := startRename(t)
			renamePID := waitForRename(t, blockerPID)

			cancel()
			renameErr := receiveRename(t, result)
			time.Sleep(trial.delay)
			if trial.commit {
				require.NoError(t, move.Commit())
				restoreDeviceSite(t)
			} else {
				require.NoError(t, move.Rollback())
			}
			require.ErrorIs(t, renameErr, context.Canceled)

			// The request can return before the database backend finishes.
			require.EventuallyWithT(t, func(collect *assert.CollectT) {
				var done bool
				err := db.QueryRowContext(t.Context(), `SELECT NOT EXISTS (
					SELECT 1 FROM pg_stat_activity WHERE pid=$1 AND xact_start IS NOT NULL)`, renamePID).Scan(&done)
				require.NoError(collect, err)
				require.True(collect, done, "rename backend still has an open transaction")
			}, 5*time.Second, 10*time.Millisecond)
			var savedName string
			require.NoError(t, db.QueryRowContext(t.Context(), `SELECT custom_name FROM container_module WHERE id=$1`, moduleID).Scan(&savedName))
			require.Empty(t, savedName)
			require.Equal(t, before, names(""))
			require.Equal(t, recorded, events(t))
		})
	}

	t.Run("records the rename time after the site move rolls back", func(t *testing.T) {
		recorded := events(t)
		move, blockerPID := moveDevice(t)
		_, result := startRename(t)
		waitForRename(t, blockerPID)

		var activityStart time.Time
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT clock_timestamp()`).Scan(&activityStart))
		require.NoError(t, move.Rollback())
		require.NoError(t, receiveRename(t, result))
		t.Cleanup(func() { require.NoError(t, rename(operator, moduleID, "")) })

		require.Equal(t, []string{blockedName}, names(blockedName))
		require.Equal(t, append(recorded, renameEvent{siteID: sql.NullInt64{Int64: site.ID, Valid: true}, name: blockedName}), events(t))
		var createdAt time.Time
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT created_at FROM activity_log
			WHERE organization_id=$1 AND event_type='module.renamed' AND metadata->>'name'=$2`, orgID, blockedName).Scan(&createdAt))
		require.False(t, createdAt.Before(activityStart), "activity timestamp %s precedes %s", createdAt, activityStart)
	})

	t.Run("waits for the site lock before locking the device", func(t *testing.T) {
		before := names("")
		recorded := events(t)
		siteWrite, err := db.BeginTx(t.Context(), nil)
		require.NoError(t, err)
		defer siteWrite.Rollback()
		_, err = sqlc.New(siteWrite).LockSiteForWrite(t.Context(), sqlc.LockSiteForWriteParams{ID: site.ID, OrgID: orgID})
		require.NoError(t, err)
		var blockerPID int
		require.NoError(t, siteWrite.QueryRowContext(t.Context(), `SELECT pg_backend_pid()`).Scan(&blockerPID))
		_, result := startRename(t)
		waitForRename(t, blockerPID)

		// Site deletion takes the device lock after the site lock.
		var deviceID int64
		require.NoError(t, siteWrite.QueryRowContext(t.Context(), `SELECT id FROM device
			WHERE org_id=$1 AND device_identifier=$2 FOR UPDATE NOWAIT`, orgID, device.DeviceIdentifier).Scan(&deviceID))
		_, err = siteWrite.ExecContext(t.Context(), `UPDATE device SET site_id=NULL WHERE id=$1`, deviceID)
		require.NoError(t, err)
		require.NoError(t, siteWrite.Commit())
		restoreDeviceSite(t)

		err = receiveRename(t, result)
		require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)
		require.Equal(t, before, names(""))
		require.Equal(t, recorded, events(t))
	})

	t.Run("rejects a rename that waits for a site move", func(t *testing.T) {
		before := names("")
		recorded := events(t)
		move, blockerPID := moveDevice(t)

		_, result := startRename(t)
		waitForRename(t, blockerPID)
		require.NoError(t, move.Commit())
		err := receiveRename(t, result)
		require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)
		require.Equal(t, before, names(""))
		require.Equal(t, recorded, events(t))
	})

	t.Run("an unassigned module needs organization-wide permission", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `UPDATE device SET site_id=NULL WHERE org_id=$1 AND device_identifier=$2`, orgID, device.DeviceIdentifier)
		require.NoError(t, err)
		recorded := events(t)
		require.True(t, fleeterror.IsNotFoundError(rename(operator, moduleID, "Yard spare")))
		reader := handlerstest.CtxWithAssignments(t, orgID, handlerstest.OrgAssignment(required[:3]...))
		require.True(t, fleeterror.IsForbiddenError(rename(reader, moduleID, "Yard spare")))
		require.Equal(t, recorded, events(t))

		require.NoError(t, rename(handlerstest.CtxWithAssignments(t, orgID, handlerstest.OrgAssignment(required...)), moduleID, "Yard spare"))
		require.Equal(t, []string{"Yard spare"}, names("yard spare"))
		require.Equal(t, append(recorded, renameEvent{name: "Yard spare"}), events(t))
	})
}
