package fleetinventory_test

import (
	"testing"
	"time"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	fleetpb "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	telemetry "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	sdkerrors "github.com/block/proto-fleet/server/sdk/v1/errors"
	"github.com/stretchr/testify/require"
)

// A module with a current fault or warning needs attention in the list, the
// status filter and the health counts, as a miner with an open error does.
func TestModuleStateFollowsCurrentIssues(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(db)
	org, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: "module-issue-state", Name: "Module issue state"})
	require.NoError(t, err)
	devices := sqlstores.NewSQLDeviceStore(db)
	d := &discoverymodels.DiscoveredDevice{Device: pairingpb.Device{DeviceIdentifier: "ct1", DeviceClass: commonpb.DeviceClass_DEVICE_CLASS_CONTAINER, Model: "CT1", Manufacturer: "Proto", DriverName: "proto", IpAddress: "192.0.2.1", Port: "8080", UrlScheme: "http"}, OrgID: org, IsActive: true}
	_, err = sqlstores.NewSQLDiscoveredDeviceStore(db).Save(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: org, DeviceIdentifier: "ct1"}, d)
	require.NoError(t, err)
	require.NoError(t, devices.InsertDevice(ctx, &d.Device, org, "ct1"))
	require.NoError(t, devices.UpsertDevicePairing(ctx, &d.Device, org, "PAIRED"))

	now := time.Now().UTC().Truncate(time.Microsecond)
	sources := map[string]time.Time{"psu": now}
	for _, mac := range []string{"00:00:5e:00:53:01", "00:00:5e:00:53:02", "00:00:5e:00:53:03"} {
		sources["hashboard:"+mac] = now
	}
	issues := func(severity string, at time.Time) *sdk.ContainerModuleIssues {
		// A Major cause: the controller leaves the module state active.
		return &sdk.ContainerModuleIssues{ObservedAt: now, Complete: true, SourceTimes: sources, Items: []sdk.ContainerModuleIssue{{
			Component: "hashboard", ComponentID: "00:00:5e:00:53:01", Cause: "ASIC_ENUMERATION", Severity: severity,
			CanonicalError: sdkerrors.ASICEnumerationFailed, ObservedAt: at,
		}}}
	}
	// want is the state that every Fleet surface reads.
	modules := []struct {
		name   string
		state  sdk.MinerStatus
		issues *sdk.ContainerModuleIssues
		want   string
	}{
		{"fault", sdk.MinerStatusActive, issues("fault", now), "error"},
		{"warning", sdk.MinerStatusActive, issues("warning", now), "error"},
		{"fault-unknown-state", sdk.MinerStatusUnknown, issues("fault", now), "error"},
		{"fault-updating", sdk.MinerStatusUpdating, issues("fault", now), "error"},
		{"clear", sdk.MinerStatusActive, &sdk.ContainerModuleIssues{ObservedAt: now, Complete: true, SourceTimes: sources}, "active"},
		{"no-report", sdk.MinerStatusActive, nil, "active"},
		{"observation", sdk.MinerStatusActive, issues("observation", now), "active"},
		{"expired-fault", sdk.MinerStatusActive, issues("fault", now.Add(-3*time.Minute)), "active"},
		// Offline and sleeping states win, as they do for a miner.
		{"fault-sleeping", sdk.MinerStatusInactive, issues("fault", now), "inactive"},
		{"fault-offline", sdk.MinerStatusOffline, issues("fault", now), "offline"},
	}
	snapshot := &sdk.ContainerSnapshot{ObservedAt: now, TopologyComplete: true, Tanks: []sdk.ContainerTank{{Position: 1}}}
	for i, m := range modules {
		snapshot.Tanks[0].Modules = append(snapshot.Tanks[0].Modules, sdk.ContainerModule{
			Position: int32(i + 1), ReportedID: m.name, State: m.state, ObservedAt: now, Issues: m.issues, //nolint:gosec // small test index
		})
	}
	metrics, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	require.NoError(t, metrics.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: "ct1", Timestamp: now, Container: snapshot}))

	service := fleetinventory.NewService(q).WithBuildings(sqlstores.NewSQLBuildingStore(db))
	list := func(statuses ...fleetpb.DeviceStatus) map[string]*pb.InventoryItem {
		t.Helper()
		request := &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS}
		if len(statuses) > 0 {
			request.MinerFilter = &fleetpb.MinerListFilter{DeviceStatus: statuses}
		}
		result, err := service.List(ctx, org, request, []fleetinventory.Scope{{OrgWide: true}})
		require.NoError(t, err)
		items := map[string]*pb.InventoryItem{}
		for _, item := range result.Items {
			items[item.ReportedId] = item
		}
		return items
	}
	names := func(state string) []string {
		var out []string
		for _, m := range modules {
			if m.want == state {
				out = append(out, m.name)
			}
		}
		return out
	}
	keys := func(items map[string]*pb.InventoryItem) []string {
		var out []string
		for name := range items {
			out = append(out, name)
		}
		return out
	}

	all := list()
	require.Len(t, all, len(modules))
	for _, m := range modules {
		item := all[m.name]
		require.Equal(t, m.want, item.State, m.name)
		// The row's health counts use the same state.
		stats := item.GetListStats()
		require.EqualValues(t, map[bool]int{true: 1}[m.want == "error"], stats.GetBrokenCount(), m.name)
		require.EqualValues(t, map[bool]int{true: 1}[m.want == "active"], stats.GetHashingCount(), m.name)
	}
	// The detail page reads the issue from the same row that carries the state.
	require.Len(t, all["fault"].GetModuleIssues().GetItems(), 1)

	require.ElementsMatch(t, names("error"), keys(list(fleetpb.DeviceStatus_DEVICE_STATUS_ERROR)))
	require.ElementsMatch(t, names("active"), keys(list(fleetpb.DeviceStatus_DEVICE_STATUS_ONLINE)))
	require.ElementsMatch(t, names("inactive"), keys(list(fleetpb.DeviceStatus_DEVICE_STATUS_INACTIVE)))

	counts, err := q.CountContainerModulesByState(ctx, sqlc.CountContainerModulesByStateParams{OrgID: org, ReadOrgWide: true})
	require.NoError(t, err)
	require.EqualValues(t, len(modules), counts.ModuleCount)
	require.EqualValues(t, len(names("error")), counts.BrokenCount)
	require.EqualValues(t, len(names("active")), counts.HashingCount)
	require.EqualValues(t, 1, counts.SleepingCount)
	require.EqualValues(t, 1, counts.OfflineCount)
}
