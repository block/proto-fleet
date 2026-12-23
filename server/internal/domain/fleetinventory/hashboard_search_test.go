package fleetinventory_test

import (
	"testing"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	fleetpb "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	telemetry "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestMiningAssetHashboardSearch(t *testing.T) {
	infra := testutil.InitializeDBServiceInfrastructure(t)
	org := infra.DatabaseService.CreateSuperAdminUser().OrganizationID
	db := infra.ServiceProvider.DB
	ctx := t.Context()
	q := sqlc.New(db)
	site, err := q.CreateSite(ctx, sqlc.CreateSiteParams{OrgID: org, Name: "North", Slug: "north"})
	require.NoError(t, err)
	devices := infra.DatabaseService.CreateTestMiners(org, 2, "https://192.0.2.1:80")
	controller := devices[0]
	_, err = db.ExecContext(ctx, `UPDATE discovered_device SET device_class=CASE WHEN device_identifier=$1 THEN 2 ELSE 1 END WHERE org_id=$2`, controller, org)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE device SET site_id=$1 WHERE org_id=$2`, site.ID, org)
	require.NoError(t, err)
	store, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	now := time.Now().UTC()
	board := func(pos int32, serial, mac string) sdk.ContainerHashboard {
		return sdk.ContainerHashboard{Position: pos, Occupancy: "occupied", Serial: serial, MACAddress: mac, ObservedAt: now}
	}
	modules := []sdk.ContainerModule{
		{Position: 1, ReportedID: "psu-one", State: sdk.MinerStatusActive, ObservedAt: now, Hashboards: []sdk.ContainerHashboard{
			board(1, "SN-001", "aa:bb:cc:dd:ee:01"), board(2, "SN-002", ""), board(3, "", "aa:bb:cc:dd:ee:03"),
		}},
		{Position: 2, ReportedID: "psu-two", State: sdk.MinerStatusError, ObservedAt: now, Hashboards: []sdk.ContainerHashboard{
			board(1, "SN-004", "aa:bb:cc:dd:ee:04"),
		}},
	}
	require.NoError(t, store.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: controller, Timestamp: now,
		Container: &sdk.ContainerSnapshot{ObservedAt: now, TopologyComplete: true, Tanks: []sdk.ContainerTank{{Position: 1, Modules: modules}}},
	}))
	service := fleetinventory.NewService(q)
	scopes := []fleetinventory.Scope{{Sites: []int64{site.ID}}}
	list := func(req *pb.ListInventoryRequest) *pb.ListInventoryResponse {
		t.Helper()
		req.View = pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS
		result, err := service.List(ctx, org, req, scopes)
		require.NoError(t, err)
		return result
	}
	search := func(query string) *pb.ListInventoryResponse {
		t.Helper()
		return list(&pb.ListInventoryRequest{SearchQuery: query})
	}
	require.EqualValues(t, 3, search("").TotalCount)
	require.EqualValues(t, 1, search(devices[1]).MinerCount)
	parent := search("psu-one")
	require.Len(t, parent.Items, 1)
	require.Empty(t, parent.Items[0].MatchingHashboardInstallationIds)
	moduleID := parent.Items[0].Ref.Id
	boards, err := service.Hashboards(ctx, org, &pb.GetModuleHashboardsRequest{ModuleIds: []int64{moduleID}}, scopes)
	require.NoError(t, err)
	require.Len(t, boards.Modules, 1)
	slots := boards.Modules[0].Slots
	for query, pos := range map[string]int{"Sn-002": 2, "AA:BB:CC:DD:EE:03": 3, "AABBCCDDEE01": 1, "aa-bb-cc-dd-ee-01": 1} {
		result := search(query)
		require.Len(t, result.Items, 1, query)
		require.Equal(t, moduleID, result.Items[0].Ref.Id)
		require.Equal(t, []int64{slots[pos-1].Board.InstallationId}, result.Items[0].MatchingHashboardInstallationIds)
	}

	// Simulate duplicate labels in installed metadata without changing identity reconciliation.
	_, err = db.ExecContext(ctx, `UPDATE hashboard_installation SET metadata=metadata || '{"serial":"SN-001"}'::jsonb WHERE metadata->>'serial' IN ('SN-002','SN-004')`)
	require.NoError(t, err)
	req := &pb.ListInventoryRequest{SearchQuery: "sn-001", PageSize: 1}
	first := list(req)
	require.EqualValues(t, 2, first.TotalCount)
	require.Zero(t, first.MinerCount)
	require.NotEmpty(t, first.NextPageToken)
	req.PageToken = first.NextPageToken
	second := list(req)
	require.Empty(t, second.NextPageToken)
	require.NotEqual(t, first.Items[0].Ref.Id, second.Items[0].Ref.Id)
	for _, page := range []*pb.ListInventoryResponse{first, second} {
		require.Len(t, page.Items, 1)
		if page.Items[0].Ref.Id == moduleID {
			require.ElementsMatch(t, []int64{slots[0].Board.InstallationId, slots[1].Board.InstallationId}, page.Items[0].MatchingHashboardInstallationIds)
		} else {
			require.Len(t, page.Items[0].MatchingHashboardInstallationIds, 1)
		}
	}

	filter := &fleetpb.MinerListFilter{SearchQuery: "sn-00", DeviceStatus: []fleetpb.DeviceStatus{fleetpb.DeviceStatus_DEVICE_STATUS_ERROR}}
	filtered := list(&pb.ListInventoryRequest{MinerFilter: filter})
	require.Len(t, filtered.Items, 1)
	require.Equal(t, "psu-two", filtered.Items[0].ReportedId)
	require.Len(t, filtered.Items[0].MatchingHashboardInstallationIds, 1)
	require.Zero(t, list(&pb.ListInventoryRequest{SearchQuery: "psu-one", MinerFilter: filter}).TotalCount)
	require.Zero(t, list(&pb.ListInventoryRequest{SearchQuery: "sn-001", IncludeUnassigned: true}).TotalCount)
	denied, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, SearchQuery: "sn-001"},
		[]fleetinventory.Scope{{OrgWide: true}, {OrgWide: true, Sites: []int64{site.ID}, TelemetryOnly: true}})
	require.NoError(t, err)
	require.Zero(t, denied.TotalCount)

	_, err = db.ExecContext(ctx, `UPDATE hashboard_slot SET observed_at=now()-interval '3 minutes' WHERE module_id=$1 AND position=1`, moduleID)
	require.NoError(t, err)
	require.Zero(t, search("aa:bb:cc:dd:ee:01").TotalCount)
	_, err = db.ExecContext(ctx, `UPDATE hashboard_installation SET removed_at=now() WHERE id=$1`, slots[2].Board.InstallationId)
	require.NoError(t, err)
	require.Zero(t, search("aa:bb:cc:dd:ee:03").TotalCount)
	_, err = db.ExecContext(ctx, `UPDATE hashboard_slot SET occupancy='unknown' WHERE module_id=$1 AND position=2`, moduleID)
	require.NoError(t, err)
	require.EqualValues(t, 1, search("sn-001").TotalCount)
}
