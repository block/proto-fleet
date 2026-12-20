package fleetinventory_test

import (
	"testing"
	"time"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	telemetry "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestContainerItemsCarryControllerEmbeddedViewEligibility(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(db)
	org, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: "container-embedded-view", Name: "Embedded"})
	require.NoError(t, err)
	metrics, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	addContainer := func(identifier, pairing string) {
		t.Helper()
		d := &discoverymodels.DiscoveredDevice{Device: pairingpb.Device{DeviceIdentifier: identifier, DeviceClass: commonpb.DeviceClass_DEVICE_CLASS_CONTAINER, Model: "CT1", Manufacturer: "Proto", DriverName: "proto", IpAddress: "192.0.2.1", Port: "8080", UrlScheme: "http"}, OrgID: org, IsActive: true}
		_, err := sqlstores.NewSQLDiscoveredDeviceStore(db).Save(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: org, DeviceIdentifier: identifier}, d)
		require.NoError(t, err)
		devices := sqlstores.NewSQLDeviceStore(db)
		require.NoError(t, devices.InsertDevice(ctx, &d.Device, org, identifier))
		require.NoError(t, devices.UpsertDevicePairing(ctx, &d.Device, org, pairing))
		now := time.Now().UTC().Truncate(time.Microsecond)
		tanks := []sdk.ContainerTank{{Position: 3, Modules: []sdk.ContainerModule{{Position: 5, State: sdk.MinerStatusActive, ObservedAt: now}}}}
		require.NoError(t, metrics.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: identifier, Timestamp: now, Container: &sdk.ContainerSnapshot{ObservedAt: now, TopologyComplete: true, Tanks: tanks}}))
	}
	addContainer("reachable", "PAIRED")
	addContainer("needs-auth", "AUTHENTICATION_NEEDED")

	service := fleetinventory.NewService(q)
	scopes := []fleetinventory.Scope{{OrgWide: true}}
	for _, view := range []pb.InventoryView{pb.InventoryView_INVENTORY_VIEW_FACILITIES, pb.InventoryView_INVENTORY_VIEW_EQUIPMENT_GROUPS, pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS} {
		t.Run(view.String(), func(t *testing.T) {
			result, err := service.List(ctx, org, &pb.ListInventoryRequest{View: view}, scopes)
			require.NoError(t, err)
			byController := map[string]bool{}
			for _, item := range result.Items {
				byController[item.DeviceIdentifier] = item.EmbeddedWebViewAvailable
				if item.Ref.Kind == pb.EntityKind_ENTITY_KIND_MODULE {
					require.EqualValues(t, 5, item.Position)
					require.EqualValues(t, 3, item.TankPosition, "a module row carries its controller tank number")
				} else {
					require.Zero(t, item.TankPosition)
				}
			}
			require.Equal(t, map[string]bool{"reachable": true, "needs-auth": false}, byController)
		})
	}
}
