package fleetinventory_test

import (
	"strings"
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
	_, err = db.ExecContext(ctx, `UPDATE discovered_device SET device_class=CASE WHEN device_identifier=$1 THEN $2::integer ELSE $3::integer END WHERE org_id=$4`,
		controller, sdk.DeviceClassContainer, sdk.DeviceClassRig, org)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE device SET site_id=$1 WHERE org_id=$2`, site.ID, org)
	require.NoError(t, err)
	store, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	now := time.Now().UTC()
	const (
		serialOne  = "SN-001"
		serialTwo  = "SN-002"
		serialFour = "SN-004"
	)
	board := func(pos int32, serial, mac string) sdk.ContainerHashboard {
		return sdk.ContainerHashboard{Position: pos, Occupancy: "occupied", Serial: serial, MACAddress: mac, ObservedAt: now}
	}
	modules := []sdk.ContainerModule{
		{Position: 1, ReportedID: "psu-one", State: sdk.MinerStatusActive, ObservedAt: now, Hashboards: []sdk.ContainerHashboard{
			board(1, serialOne, "aa:bb:cc:dd:ee:01"), board(2, serialTwo, ""), board(3, "", "aabbccddee03"),
		}},
		{Position: 2, ReportedID: "psu-two", State: sdk.MinerStatusError, ObservedAt: now, Hashboards: []sdk.ContainerHashboard{
			board(1, serialFour, "aa:bb:cc:dd:ee:04"),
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
	for query, pos := range map[string]int{
		"Sn-002": 2, "AA:BB:CC:DD:EE:03": 3, "AABBCCDDEE01": 1, "aa-bb-cc-dd-ee-01": 1,
		"AABB.CCDD.EE01": 1, "aa.bb.cc.dd.ee.01": 1, "DD:EE:01": 1, "AABB.CCDD.EE03": 3,
	} {
		result := search(query)
		require.Len(t, result.Items, 1, query)
		require.Equal(t, moduleID, result.Items[0].Ref.Id)
		require.Equal(t, []int64{slots[pos-1].Board.InstallationId}, result.Items[0].MatchingHashboardInstallationIds)
	}
	require.Zero(t, search("DD-EE-01").TotalCount, "partial MAC searches use literal separators")

	// Both terms must match the same asset. Each board appears at most once.
	for _, tc := range []struct {
		outer, inner string
		want         []int64
	}{
		{"psu-one", "AABB.CCDD.EE01", []int64{slots[0].Board.InstallationId}},
		{serialOne, "aa-bb-cc-dd-ee-01", []int64{slots[0].Board.InstallationId}},
		{serialOne, serialTwo, []int64{slots[0].Board.InstallationId, slots[1].Board.InstallationId}},
		{serialOne, serialOne, []int64{slots[0].Board.InstallationId}},
		{serialOne, serialFour, nil},
		{serialFour, serialOne, nil},
	} {
		result := list(&pb.ListInventoryRequest{SearchQuery: tc.outer, MinerFilter: &fleetpb.MinerListFilter{
			SearchQuery: tc.inner, DeviceStatus: []fleetpb.DeviceStatus{fleetpb.DeviceStatus_DEVICE_STATUS_ONLINE, fleetpb.DeviceStatus_DEVICE_STATUS_ERROR},
		}})
		if tc.want == nil {
			require.Zero(t, result.TotalCount, "%s AND %s", tc.outer, tc.inner)
			continue
		}
		require.Len(t, result.Items, 1, "%s AND %s", tc.outer, tc.inner)
		require.Equal(t, moduleID, result.Items[0].Ref.Id)
		require.ElementsMatch(t, tc.want, result.Items[0].MatchingHashboardInstallationIds)
	}

	// Simulate duplicate labels in installed metadata without changing identity reconciliation.
	_, err = db.ExecContext(ctx, `UPDATE hashboard_installation SET metadata=metadata || jsonb_build_object('serial', $1::text) WHERE metadata->>'serial' IN ($2, $3)`,
		serialOne, serialTwo, serialFour)
	require.NoError(t, err)
	duplicateSearch := strings.ToLower(serialOne)
	req := &pb.ListInventoryRequest{SearchQuery: duplicateSearch, PageSize: 1}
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
	require.Zero(t, list(&pb.ListInventoryRequest{SearchQuery: duplicateSearch, IncludeUnassigned: true}).TotalCount)
	denied, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, SearchQuery: duplicateSearch},
		[]fleetinventory.Scope{{OrgWide: true}, {OrgWide: true, Sites: []int64{site.ID}, TelemetryOnly: true}})
	require.NoError(t, err)
	require.Zero(t, denied.TotalCount)

	_, err = db.ExecContext(ctx, `UPDATE hashboard_slot SET observed_at=$1 WHERE module_id=$2 AND position=$3`,
		now.Add(-3*time.Minute), moduleID, slots[0].Position)
	require.NoError(t, err)
	require.Zero(t, search("aa:bb:cc:dd:ee:01").TotalCount)
	_, err = db.ExecContext(ctx, `UPDATE hashboard_installation SET removed_at=$1 WHERE id=$2`, now, slots[2].Board.InstallationId)
	require.NoError(t, err)
	require.Zero(t, search("aa:bb:cc:dd:ee:03").TotalCount)
	_, err = db.ExecContext(ctx, `UPDATE hashboard_slot SET occupancy=$1 WHERE module_id=$2 AND position=$3`,
		"unknown", moduleID, slots[1].Position)
	require.NoError(t, err)
	require.EqualValues(t, 1, search(duplicateSearch).TotalCount)
}
