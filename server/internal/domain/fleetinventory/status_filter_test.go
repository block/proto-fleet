package fleetinventory_test

import (
	"fmt"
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
	"github.com/stretchr/testify/require"
)

func TestStatusFilterMatchesModuleState(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(db)
	org, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: "status-filter", Name: "Status filter"})
	require.NoError(t, err)
	devices := sqlstores.NewSQLDeviceStore(db)
	addDevice := func(identifier, model string, class commonpb.DeviceClass) int64 {
		t.Helper()
		d := &discoverymodels.DiscoveredDevice{Device: pairingpb.Device{DeviceIdentifier: identifier, DeviceClass: class, Model: model, Manufacturer: "Proto", DriverName: "proto", IpAddress: "192.0.2.1", Port: "8080", UrlScheme: "http"}, OrgID: org, IsActive: true}
		_, err := sqlstores.NewSQLDiscoveredDeviceStore(db).Save(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: org, DeviceIdentifier: identifier}, d)
		require.NoError(t, err)
		require.NoError(t, devices.InsertDevice(ctx, &d.Device, org, identifier))
		require.NoError(t, devices.UpsertDevicePairing(ctx, &d.Device, org, "PAIRED"))
		var id int64
		require.NoError(t, db.QueryRowContext(ctx, "UPDATE device SET custom_name=$1 WHERE org_id=$2 AND device_identifier=$1 RETURNING id", identifier, org).Scan(&id))
		return id
	}
	addMiner := func(identifier, status string) int64 {
		t.Helper()
		id := addDevice(identifier, "S21", commonpb.DeviceClass_DEVICE_CLASS_RIG)
		_, err := db.ExecContext(ctx, "INSERT INTO device_status(device_id,status,status_timestamp) VALUES($1,$2,now())", id, status)
		require.NoError(t, err)
		return id
	}
	errorMiner := addMiner("error-miner", "ERROR")
	activeMiner := addMiner("active-miner", "ACTIVE")
	container := addDevice("ct1", "CT1", commonpb.DeviceClass_DEVICE_CLASS_CONTAINER)
	metrics, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, metrics.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: "ct1", Timestamp: now, Container: &sdk.ContainerSnapshot{ObservedAt: now, TopologyComplete: true, Tanks: []sdk.ContainerTank{{Position: 1, Modules: []sdk.ContainerModule{
		{Position: 1, ReportedID: "error", State: sdk.MinerStatusError, ObservedAt: now},
		{Position: 2, ReportedID: "active", State: sdk.MinerStatusActive, ObservedAt: now},
		{Position: 3, ReportedID: "pool", State: sdk.MinerStatusNeedsMiningPool, ObservedAt: now},
		{Position: 4, ReportedID: "updating", State: sdk.MinerStatusUpdating, ObservedAt: now},
		{Position: 5, ReportedID: "reboot", State: sdk.MinerStatusRebootRequired, ObservedAt: now},
		{Position: 6, ReportedID: "offline", State: sdk.MinerStatusOffline, ObservedAt: now},
		{Position: 7, ReportedID: "inactive", State: sdk.MinerStatusInactive, ObservedAt: now},
		{Position: 8, ReportedID: "maintenance", State: sdk.MinerStatusMaintenance, ObservedAt: now},
		{Position: 9, ReportedID: "unknown", State: sdk.MinerStatusUnknown, ObservedAt: now},
	}}}}}))
	moduleIDs := map[string]int64{}
	rows, err := db.QueryContext(ctx, "SELECT m.state, m.id FROM container_module m JOIN container_tank t ON t.id=m.tank_id WHERE t.device_id=$1", container)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var state string
		var id int64
		require.NoError(t, rows.Scan(&state, &id))
		moduleIDs[state] = id
	}
	require.NoError(t, rows.Err())
	require.Len(t, moduleIDs, 9)

	ref := func(kind pb.EntityKind, id int64) string { return fmt.Sprintf("%s:%d", kind, id) }
	miner := func(id int64) string { return ref(pb.EntityKind_ENTITY_KIND_MINER, id) }
	module := func(state string) string { return ref(pb.EntityKind_ENTITY_KIND_MODULE, moduleIDs[state]) }
	// Clients send every visible pairing status with a status filter.
	visible := []fleetpb.PairingStatus{fleetpb.PairingStatus_PAIRING_STATUS_PAIRED, fleetpb.PairingStatus_PAIRING_STATUS_AUTHENTICATION_NEEDED, fleetpb.PairingStatus_PAIRING_STATUS_DEFAULT_PASSWORD}
	// The statuses behind each Fleet status option. A module in state unknown
	// belongs to no option.
	needsAttention := []fleetpb.DeviceStatus{fleetpb.DeviceStatus_DEVICE_STATUS_ERROR, fleetpb.DeviceStatus_DEVICE_STATUS_NEEDS_MINING_POOL, fleetpb.DeviceStatus_DEVICE_STATUS_UPDATING, fleetpb.DeviceStatus_DEVICE_STATUS_REBOOT_REQUIRED}
	sleeping := []fleetpb.DeviceStatus{fleetpb.DeviceStatus_DEVICE_STATUS_INACTIVE, fleetpb.DeviceStatus_DEVICE_STATUS_MAINTENANCE}
	needsAttentionModules := []string{module("error"), module("needs_mining_pool"), module("updating"), module("reboot_required")}
	service := fleetinventory.NewService(q).WithBuildings(sqlstores.NewSQLBuildingStore(db))
	for _, tc := range []struct {
		name   string
		filter *fleetpb.MinerListFilter
		want   []string
	}{
		{"needs attention", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, PairingStatuses: visible}, append([]string{miner(errorMiner)}, needsAttentionModules...)},
		{"offline", &fleetpb.MinerListFilter{DeviceStatus: []fleetpb.DeviceStatus{fleetpb.DeviceStatus_DEVICE_STATUS_OFFLINE}, PairingStatuses: visible}, []string{module("offline")}},
		{"sleeping", &fleetpb.MinerListFilter{DeviceStatus: sleeping, PairingStatuses: visible}, []string{module("inactive"), module("maintenance")}},
		{"error only", &fleetpb.MinerListFilter{DeviceStatus: []fleetpb.DeviceStatus{fleetpb.DeviceStatus_DEVICE_STATUS_ERROR}}, []string{miner(errorMiner), module("error")}},
		{"hashing", &fleetpb.MinerListFilter{DeviceStatus: []fleetpb.DeviceStatus{fleetpb.DeviceStatus_DEVICE_STATUS_ONLINE}, PairingStatuses: visible}, []string{miner(activeMiner), module("active")}},
		{"status with search", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, PairingStatuses: visible, SearchQuery: "ct1"}, needsAttentionModules},
		{"status with miner-only model", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, PairingStatuses: visible, Models: []string{"S21"}}, []string{miner(errorMiner)}},
		{"status with narrowed pairing", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, PairingStatuses: []fleetpb.PairingStatus{fleetpb.PairingStatus_PAIRING_STATUS_PAIRED}}, []string{miner(errorMiner)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, MinerFilter: tc.filter}, []fleetinventory.Scope{{OrgWide: true}})
			require.NoError(t, err)
			var got []string
			for _, item := range result.Items {
				got = append(got, ref(item.Ref.Kind, item.Ref.Id))
			}
			require.ElementsMatch(t, tc.want, got)
			require.EqualValues(t, len(tc.want), result.TotalCount)
		})
	}
}
