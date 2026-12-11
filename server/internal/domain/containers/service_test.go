package containers_test

import (
	"testing"
	"time"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/containers"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	telemetry "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestContainerPersistenceAndMinerSeparation(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(db)
	orgID, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: "containers", Name: "Containers"})
	require.NoError(t, err)
	discovered := sqlstores.NewSQLDiscoveredDeviceStore(db)
	devices := sqlstores.NewSQLDeviceStore(db)
	device := &discoverymodels.DiscoveredDevice{Device: pairingpb.Device{DeviceIdentifier: "ct1", DeviceClass: commonpb.DeviceClass_DEVICE_CLASS_CONTAINER, SerialNumber: "container-serial", Model: "CT1", Manufacturer: "Proto", DriverName: "proto", IpAddress: "192.0.2.1", Port: "8080", UrlScheme: "http"}, OrgID: orgID, IsActive: true}
	_, err = discovered.Save(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: orgID, DeviceIdentifier: "ct1"}, device)
	require.NoError(t, err)
	require.NoError(t, devices.InsertDevice(ctx, &device.Device, orgID, "ct1"))
	require.NoError(t, devices.UpsertDevicePairing(ctx, &device.Device, orgID, "PAIRED"))
	service := containers.NewService(sqlstores.NewSQLContainerStore(db))
	allow := func(*int64) (bool, error) { return true, nil }
	// A paired controller appears before its first successful observation.
	rows, err := service.List(ctx, orgID, []int64{}, false, allow)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.True(t, rows[0].Stale)
	require.True(t, rows[0].EmbeddedWebViewAvailable, "a paired, directly reachable proto controller can be proxied")
	got, err := service.Get(ctx, orgID, "ct1", allow)
	require.NoError(t, err)
	require.Equal(t, rows[0], got)
	_, err = service.Get(ctx, orgID, "missing", allow)
	require.True(t, fleeterror.IsNotFoundError(err), "denied or missing containers must read as not found, got %v", err)
	_, err = service.Get(ctx, orgID, "", allow)
	require.True(t, fleeterror.IsNotFoundError(err), "an empty identifier must not resolve to the first container, got %v", err)
	_, err = service.Get(ctx, orgID+1, "ct1", allow)
	require.True(t, fleeterror.IsNotFoundError(err), "denied or missing containers must read as not found, got %v", err)
	_, err = service.Get(ctx, orgID, "ct1", func(*int64) (bool, error) { return false, nil })
	require.True(t, fleeterror.IsNotFoundError(err), "denied or missing containers must read as not found, got %v", err)
	var nodeID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO fleet_node (org_id,name,identity_pubkey,encryption_pubkey,enrollment_status) VALUES ($1,'node',$2,$3,'CONFIRMED') RETURNING id`, orgID, []byte("container-node"), make([]byte, 32)).Scan(&nodeID))
	_, err = db.ExecContext(ctx, `INSERT INTO fleet_node_device (fleet_node_id,device_id,org_id) SELECT $1,id,org_id FROM device WHERE device_identifier='ct1'`, nodeID)
	require.NoError(t, err)
	remoteRows, err := service.List(ctx, orgID, nil, false, allow)
	require.NoError(t, err)
	remoteDetail, err := service.Get(ctx, orgID, "ct1", allow)
	require.NoError(t, err)
	require.Equal(t, remoteRows[0], remoteDetail, "native details must not require a FleetNode proxy")
	require.Positive(t, remoteDetail.Id)
	require.False(t, remoteDetail.EmbeddedWebViewAvailable, "a node that did not discover the controller cannot relay it")
	_, err = db.ExecContext(ctx, `UPDATE discovered_device SET discovered_by_fleet_node_id=$1 WHERE device_identifier='ct1'`, nodeID)
	require.NoError(t, err)
	relay := &containerRelayStub{}
	relayed := containers.NewService(sqlstores.NewSQLContainerStore(db)).WithContainerWebRelay(relay)
	oldNode, err := relayed.Get(ctx, orgID, "ct1", allow)
	require.NoError(t, err)
	require.False(t, oldNode.EmbeddedWebViewAvailable, "a node that does not relay containers falls back to the native page")
	relay.nodeID = nodeID
	relayedDetail, err := relayed.Get(ctx, orgID, "ct1", allow)
	require.NoError(t, err)
	require.True(t, relayedDetail.EmbeddedWebViewAvailable, "a live node that relays containers opens the embedded view")
	_, err = db.ExecContext(ctx, `UPDATE discovered_device SET discovered_by_fleet_node_id=NULL WHERE device_identifier='ct1'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `DELETE FROM fleet_node_device WHERE fleet_node_id=$1`, nodeID)
	require.NoError(t, err)
	for _, status := range []string{"AUTHENTICATION_NEEDED", "DEFAULT_PASSWORD", "PAIRED"} {
		require.NoError(t, devices.UpsertDevicePairing(ctx, &device.Device, orgID, status))
		views, err := service.List(ctx, orgID, nil, false, allow)
		require.NoError(t, err)
		require.Len(t, views, 1, "native details do not depend on pairing credentials")
		require.Equal(t, status != "AUTHENTICATION_NEEDED", views[0].EmbeddedWebViewAvailable, "embedded view follows proxy pairing eligibility for %s", status)
	}
	_, err = db.ExecContext(ctx, `UPDATE discovered_device SET is_active=false WHERE device_identifier='ct1'`)
	require.NoError(t, err)
	inactive, err := service.List(ctx, orgID, nil, false, allow)
	require.NoError(t, err)
	inactiveDetail, err := service.Get(ctx, orgID, "ct1", allow)
	require.NoError(t, err)
	require.Equal(t, inactive[0], inactiveDetail, "native details remain readable when the controller is unreachable")
	require.False(t, inactiveDetail.EmbeddedWebViewAvailable, "an inactive discovery row is not proxyable")
	_, err = db.ExecContext(ctx, `UPDATE discovered_device SET is_active=true WHERE device_identifier='ct1'`)
	require.NoError(t, err)

	store, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	snapshot := &sdk.ContainerSnapshot{ObservedAt: now, Tanks: []sdk.ContainerTank{{Position: 1, Modules: []sdk.ContainerModule{{Position: 1, ReportedID: "psu-1", State: sdk.MinerStatusError, ObservedAt: now}, {Position: 2, ReportedID: "psu-2", State: sdk.MinerStatusActive, ObservedAt: now}}}}}
	pue := 1.05
	snapshot.Plant = &sdk.ContainerPlant{ObservedAt: now, PUE: &pue}
	snapshot.Metrics = &sdk.ContainerRollup{PowerW: new(9000.0), PowerSource: "facility", Power: sdk.MetricCoverage{Reporting: 1, Expected: 1, TopologyComplete: true, OldestAt: now, NewestAt: now}, SourceTimes: map[string]time.Time{"facility": now}}
	snapshot.UnlocatedHashboards = make([]sdk.ContainerHashboard, 6)
	require.NoError(t, store.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: device.DeviceIdentifier, Timestamp: now, Container: snapshot, PowerW: &telemetry.MetricValue{Value: 9000}}))
	var plantCount int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM container_plant_metrics").Scan(&plantCount))
	require.Equal(t, 1, plantCount)
	// An older successful response must not overwrite more recent health.
	snapshot.ObservedAt = now.Add(-time.Minute)
	snapshot.UnlocatedHashboards = nil // An older map cannot clear the current location warning.
	snapshot.Tanks[0].Modules[0].State = sdk.MinerStatusActive
	require.NoError(t, store.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: device.DeviceIdentifier, Timestamp: snapshot.ObservedAt, Container: snapshot}))
	rows, err = service.List(ctx, orgID, nil, false, allow)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.False(t, rows[0].Stale)
	require.EqualValues(t, 1, rows[0].Tanks[0].AttentionCount)
	require.EqualValues(t, 1, rows[0].Tanks[0].HashingCount)
	require.Equal(t, 9000.0, rows[0].GetPowerW())
	require.EqualValues(t, 6, rows[0].GetUnlocatedHashboards())

	t.Run("card counts use current inventory states", func(t *testing.T) {
		for _, state := range []sdk.MinerStatus{sdk.MinerStatusActive, sdk.MinerStatusError, sdk.MinerStatusOffline, sdk.MinerStatusInactive, sdk.MinerStatusMaintenance, sdk.MinerStatusNeedsMiningPool, sdk.MinerStatusUpdating, sdk.MinerStatusRebootRequired, sdk.MinerStatusUnknown} {
			t.Run(state.String(), func(t *testing.T) {
				_, err := db.ExecContext(ctx, "UPDATE container_module SET state=$1 WHERE position=2", state.String())
				require.NoError(t, err)
				card, err := service.Get(ctx, orgID, "ct1", allow)
				require.NoError(t, err)
				health := card.Tanks[0]
				counts := map[sdk.MinerStatus]int32{
					sdk.MinerStatusActive: health.HashingCount, sdk.MinerStatusError: health.AttentionCount - 1,
					sdk.MinerStatusOffline: health.OfflineCount, sdk.MinerStatusInactive: health.SleepingCount,
					sdk.MinerStatusUnknown: health.UnknownCount,
				}
				require.Zero(t, health.IsolatedCount)
				bucket := state
				switch state {
				case sdk.MinerStatusUnknown, sdk.MinerStatusActive, sdk.MinerStatusOffline, sdk.MinerStatusInactive, sdk.MinerStatusError:
				case sdk.MinerStatusMaintenance:
					bucket = sdk.MinerStatusInactive
				case sdk.MinerStatusNeedsMiningPool, sdk.MinerStatusUpdating, sdk.MinerStatusRebootRequired:
					bucket = sdk.MinerStatusError
				}
				for key, count := range counts {
					if key == bucket {
						require.EqualValues(t, 1, count)
					} else {
						require.Zero(t, count)
					}
				}
			})
		}
		_, err := db.ExecContext(ctx, "UPDATE container_module SET state='active' WHERE position=2")
		require.NoError(t, err)
	})
	t.Run("module freshness matches inventory", func(t *testing.T) {
		for _, query := range []string{
			"UPDATE container_module SET last_seen_at=now()-INTERVAL '3 minutes' WHERE position=2",
			"UPDATE container_module SET state_observed_at=now()+INTERVAL '1 minute' WHERE position=2",
			"UPDATE container_module SET state_observed_at=NULL WHERE position=2",
		} {
			_, err := db.ExecContext(ctx, query)
			require.NoError(t, err)
			card, err := service.Get(ctx, orgID, "ct1", allow)
			require.NoError(t, err)
			require.Zero(t, card.Tanks[0].HashingCount)
			require.EqualValues(t, 1, card.Tanks[0].UnknownCount)
			_, err = db.ExecContext(ctx, "UPDATE container_module SET last_seen_at=$1, state_observed_at=$1 WHERE position=2", now)
			require.NoError(t, err)
		}
	})
	t.Run("empty tanks remain visible and absent tanks are excluded", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `INSERT INTO container_tank (device_id,position,first_seen_at,last_seen_at,present)
			SELECT device_id,position,$1,$1,present FROM container_inventory CROSS JOIN (VALUES (2,TRUE),(3,FALSE)) AS tanks(position,present)`, now)
		require.NoError(t, err)
		card, err := service.Get(ctx, orgID, "ct1", allow)
		require.NoError(t, err)
		require.Len(t, card.Tanks, 2)
		require.EqualValues(t, 1, card.Tanks[0].Position)
		require.EqualValues(t, 2, card.Tanks[1].Position)
		require.Zero(t, card.Tanks[1].UnknownCount, "empty tanks must not invent an unknown module")
		require.Zero(t, card.Tanks[1].HashingCount)
		_, err = db.ExecContext(ctx, "DELETE FROM container_tank WHERE position IN (2,3)")
		require.NoError(t, err)
	})

	_, err = db.ExecContext(ctx, `UPDATE container_module SET state_observed_at=$1 WHERE position=2`, now.Add(-121*time.Second))
	require.NoError(t, err)
	expired, err := service.List(ctx, orgID, nil, false, allow)
	require.NoError(t, err)
	require.False(t, expired[0].Stale, "collection remains recent while source evidence expires")
	require.Zero(t, expired[0].Tanks[0].HashingCount)
	require.EqualValues(t, 1, expired[0].Tanks[0].UnknownCount)
	require.Equal(t, 9000.0, expired[0].GetPowerW())
	// Loss of polling retains topology but never reports it as current health.
	_, err = db.ExecContext(ctx, "UPDATE container_inventory SET observed_at = $1", now.Add(-10*time.Minute))
	require.NoError(t, err)
	rows, err = service.List(ctx, orgID, nil, false, allow)
	require.NoError(t, err)
	require.True(t, rows[0].Stale)
	require.Len(t, rows[0].Tanks, 1)
	miners, _, _, err := devices.ListMinerStateSnapshots(ctx, orgID, "", 10, nil, nil)
	require.NoError(t, err)
	require.Empty(t, miners)
	ids, err := devices.GetDeviceIdentifiersByOrgWithFilter(ctx, orgID, nil)
	require.NoError(t, err)
	require.Empty(t, ids)
	ids, err = devices.GetDeviceIdentifiersByOrgWithFilter(ctx, orgID, &interfaces.MinerFilter{IncludeContainers: true})
	require.NoError(t, err)
	require.Equal(t, []string{"ct1"}, ids)
	count, err := devices.GetTotalPairedMiners(ctx, orgID, nil)
	require.NoError(t, err)
	require.Zero(t, count)
	count, err = devices.GetTotalPairedDevices(ctx, orgID, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	denied, err := service.List(ctx, orgID, nil, false, func(*int64) (bool, error) { return false, nil })
	require.NoError(t, err)
	require.Empty(t, denied)
	otherOrg, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: "other", Name: "Other"})
	require.NoError(t, err)
	rows, err = service.List(ctx, otherOrg, nil, false, allow)
	require.NoError(t, err)
	require.Empty(t, rows)
	_, err = devices.SoftDeleteDevices(ctx, []string{device.DeviceIdentifier}, orgID)
	require.NoError(t, err)
	rows, err = service.List(ctx, orgID, nil, false, allow)
	require.NoError(t, err)
	require.Empty(t, rows)
}

type containerRelayStub struct{ nodeID int64 }

func (s *containerRelayStub) SupportsWebView(fleetNodeID int64, class commonpb.DeviceClass) bool {
	return class == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER && s.nodeID != 0 && fleetNodeID == s.nodeID
}
