package containers_test

import (
	"context"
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
	activitymodels "github.com/block/proto-fleet/server/internal/domain/activity/models"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	domain "github.com/block/proto-fleet/server/internal/domain/containers"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	inventorydomain "github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces/mocks"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	telemetry "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/handlers/containers"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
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
	// poll reports module "one" in the given tank; module "two" stays in tank 1.
	poll := func(at time.Time, tankOfOne int) {
		t.Helper()
		first := []sdk.ContainerModule{module(2, "two", at)}
		var second []sdk.ContainerModule
		if tankOfOne == 1 {
			first = append([]sdk.ContainerModule{module(1, "one", at)}, first...)
		} else {
			second = []sdk.ContainerModule{module(1, "one", at)}
		}
		snapshot := &sdk.ContainerSnapshot{ObservedAt: at, TopologyComplete: true, Tanks: []sdk.ContainerTank{{Position: 1, Modules: first}, {Position: 2, Modules: second}}}
		require.NoError(t, store.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: device.DeviceIdentifier, Timestamp: at, Container: snapshot}))
	}
	poll(base, 1)
	var moduleID int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT id FROM container_module WHERE reported_id='one' AND retired_at IS NULL`).Scan(&moduleID))

	var events []*activitymodels.Event
	activityStore := mocks.NewMockActivityStore(gomock.NewController(t))
	activityStore.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, event *activitymodels.Event) error {
		events = append(events, event)
		return nil
	}).AnyTimes()
	handler := containers.NewHandler(domain.NewService(sqlstores.NewSQLContainerStore(db)).WithActivity(activity.NewService(activityStore)))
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
		require.Empty(t, events)
	})

	t.Run("rejects unknown modules and long names", func(t *testing.T) {
		require.True(t, fleeterror.IsNotFoundError(rename(operator, moduleID+1000, "Missing")))
		foreign := handlerstest.CtxWithAssignments(t, orgID+1000, handlerstest.OrgAssignment(required...))
		require.True(t, fleeterror.IsNotFoundError(rename(foreign, moduleID, "Foreign")))
		require.True(t, fleeterror.IsInvalidArgumentError(rename(operator, moduleID, strings.Repeat("n", 101))))
		require.True(t, fleeterror.IsInvalidArgumentError(rename(operator, moduleID, "line\nbreak")))
		require.Empty(t, events)
	})

	t.Run("shows the name in lists and search", func(t *testing.T) {
		require.NoError(t, rename(operator, moduleID, "  Spare PSU bay  "))
		require.Equal(t, []string{"Container rename-serial T1 M2", "Spare PSU bay"}, names(""))
		require.Equal(t, []string{"Spare PSU bay"}, names("spare psu"))
		// The computed position name no longer finds the renamed module.
		require.Empty(t, names("T1 M1"))
		require.Len(t, events, 1)
		require.Equal(t, "module.renamed", events[0].Type)
		require.Equal(t, site.ID, *events[0].SiteID)
		require.Equal(t, "Spare PSU bay", events[0].Metadata["name"])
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

	t.Run("restores the computed name when the name is cleared", func(t *testing.T) {
		require.NoError(t, rename(operator, moduleID, "   "))
		require.Equal(t, []string{"Container rename-serial T1 M2", "Container rename-serial T2 M1"}, names(""))
		require.Empty(t, names("spare psu"))
	})

	t.Run("does not rename a retired module", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `UPDATE container_module SET retired_at=now() WHERE id=$1`, moduleID)
		require.NoError(t, err)
		require.True(t, fleeterror.IsNotFoundError(rename(operator, moduleID, "Retired")))
	})
}
