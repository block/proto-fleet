package fleetinventory_test

import (
	"database/sql"
	"testing"

	collectionpb "github.com/block/proto-fleet/server/generated/grpc/collection/v1"
	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	fleetpb "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	buildingsmodels "github.com/block/proto-fleet/server/internal/domain/buildings/models"
	"github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	"github.com/block/proto-fleet/server/internal/domain/fleetmanagement"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	stores "github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
)

// include_no_building means "the miner's rack has no building". Unracked
// miners belong to include_no_rack, and a direct device.building_id does not
// take a miner out of the bucket. The mining-assets inventory query and the
// native miner list must return the same miners for every shape.
func TestNoBuildingFilterMatchesNativeMinerReads(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(db)
	org, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: "no-building-filter", Name: "No building"})
	require.NoError(t, err)
	buildings := sqlstores.NewSQLBuildingStore(db)
	collections := sqlstores.NewSQLCollectionStore(db)
	created, err := buildings.CreateBuilding(ctx, buildingsmodels.CreateParams{OrgID: org, Name: "Building"})
	require.NoError(t, err)
	building := created.ID
	addRack := func(label string, buildingID *int64) int64 {
		t.Helper()
		rack, err := collections.CreateCollection(ctx, org, collectionpb.CollectionType_COLLECTION_TYPE_RACK, label, "")
		require.NoError(t, err)
		require.NoError(t, collections.CreateRackExtension(ctx, stores.CreateRackExtensionParams{OrgID: org, CollectionID: rack.Id, Rows: 4, Columns: 8, BuildingID: buildingID}))
		return rack.Id
	}
	bareRack := addRack("No building", nil)
	placedRack := addRack("In building", &building)

	devices := sqlstores.NewSQLDeviceStore(db)
	identifiers := map[int64]string{}
	for _, fixture := range []struct {
		identifier     string
		directBuilding bool
		rack           *int64
	}{
		{"unracked", false, nil},
		{"unracked-direct-building", true, nil},
		{"bare-rack", false, &bareRack},
		{"bare-rack-direct-building", true, &bareRack},
		{"placed-rack", true, &placedRack},
	} {
		d := &discoverymodels.DiscoveredDevice{Device: pairingpb.Device{DeviceIdentifier: fixture.identifier, DeviceClass: commonpb.DeviceClass_DEVICE_CLASS_RIG, Model: "Proto", Manufacturer: "Proto", DriverName: "proto", IpAddress: "192.0.2.1", Port: "8080", UrlScheme: "http"}, OrgID: org, IsActive: true}
		_, err := sqlstores.NewSQLDiscoveredDeviceStore(db).Save(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: org, DeviceIdentifier: fixture.identifier}, d)
		require.NoError(t, err)
		require.NoError(t, devices.InsertDevice(ctx, &d.Device, org, fixture.identifier))
		require.NoError(t, devices.UpsertDevicePairing(ctx, &d.Device, org, "PAIRED"))
		id, err := q.GetDeviceIDByIdentifier(ctx, sqlc.GetDeviceIDByIdentifierParams{DeviceIdentifier: fixture.identifier, OrgID: org})
		require.NoError(t, err)
		identifiers[id] = fixture.identifier
		if fixture.rack != nil {
			_, err := collections.AddDevicesToCollection(ctx, org, *fixture.rack, []string{fixture.identifier})
			require.NoError(t, err)
		}
		// Set the direct building after the rack membership, so that the
		// fixture holds a direct building in a rack that has none.
		if fixture.directBuilding {
			_, err := q.AssignDevicesToBuilding(ctx, sqlc.AssignDevicesToBuildingParams{TargetBuildingID: sql.NullInt64{Int64: building, Valid: true}, OrgID: org, DeviceIdentifiers: []string{fixture.identifier}})
			require.NoError(t, err)
		}
	}

	service := fleetinventory.NewService(q).WithBuildings(buildings)
	for _, tc := range []struct {
		name   string
		filter *fleetpb.MinerListFilter
		want   []string
	}{
		{"no building alone excludes unracked miners", &fleetpb.MinerListFilter{IncludeNoBuilding: true}, []string{"bare-rack", "bare-rack-direct-building"}},
		{"no rack alone", &fleetpb.MinerListFilter{IncludeNoRack: true}, []string{"unracked", "unracked-direct-building"}},
		{"no building and no rack", &fleetpb.MinerListFilter{IncludeNoBuilding: true, IncludeNoRack: true}, []string{"unracked"}},
		{"building or no building", &fleetpb.MinerListFilter{BuildingIds: []int64{building}, IncludeNoBuilding: true}, []string{"unracked-direct-building", "bare-rack", "bare-rack-direct-building", "placed-rack"}},
		{"existing rack picker", &fleetpb.MinerListFilter{RackIds: []int64{bareRack}, IncludeNoRack: true, IncludeNoBuilding: true}, []string{"unracked", "bare-rack", "bare-rack-direct-building"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nativeFilter, err := fleetmanagement.ParseListFilter(ctx, org, tc.filter, buildings)
			require.NoError(t, err)
			rows, _, total, err := devices.ListMinerStateSnapshots(ctx, org, "", 100, nativeFilter, nil)
			require.NoError(t, err)
			var nativeIDs []string
			for _, row := range rows {
				nativeIDs = append(nativeIDs, row.DeviceIdentifier)
			}
			require.ElementsMatch(t, tc.want, nativeIDs)
			result, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, MinerFilter: tc.filter}, []fleetinventory.Scope{{OrgWide: true}})
			require.NoError(t, err)
			var inventoryIDs []string
			for _, item := range result.Items {
				inventoryIDs = append(inventoryIDs, identifiers[item.Ref.Id])
			}
			require.ElementsMatch(t, tc.want, inventoryIDs)
			require.Equal(t, total, result.TotalCount)
		})
	}

	// The client sends the bucket as include_no_facility when the Building
	// filter also names a container. The bucket must keep the same miners.
	t.Run("no building combined with a container", func(t *testing.T) {
		result, err := service.List(ctx, org, &pb.ListInventoryRequest{
			View:              pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS,
			Ancestors:         []*pb.EntityRef{{Kind: pb.EntityKind_ENTITY_KIND_CONTAINER, Id: 1 << 40}},
			IncludeNoFacility: true,
		}, []fleetinventory.Scope{{OrgWide: true}})
		require.NoError(t, err)
		var inventoryIDs []string
		for _, item := range result.Items {
			inventoryIDs = append(inventoryIDs, identifiers[item.Ref.Id])
		}
		require.ElementsMatch(t, []string{"bare-rack", "bare-rack-direct-building"}, inventoryIDs)
	})
}
