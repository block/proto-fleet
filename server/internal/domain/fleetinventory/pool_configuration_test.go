package fleetinventory_test

import (
	"testing"
	"time"

	telemetry "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	sdk "github.com/block/proto-fleet/server/sdk/v1"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestPoolConfigurationFilterAndSort(t *testing.T) {
	infra := testutil.InitializeDBServiceInfrastructure(t)
	user := infra.DatabaseService.CreateSuperAdminUser()
	org := user.OrganizationID
	db := infra.ServiceProvider.DB
	ctx := t.Context()
	miners := infra.DatabaseService.CreateTestMiners(org, 4, "https://192.0.2.1:80")
	_, err := db.ExecContext(ctx, `UPDATE discovered_device SET device_class=1 WHERE org_id=$1`, org)
	require.NoError(t, err)
	for _, config := range []struct{ id, name string }{{"z", "Zebra"}, {"a", "alpha"}, {"b", "Beta"}} {
		_, err := db.ExecContext(ctx, `INSERT INTO pool_configuration(configuration_id,organization_id,name) VALUES($1,$2,$3)`, config.id, org, config.name)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_revision(revision_id,organization_id,configuration_id,number,slots)
   VALUES($1,$2,$1,1,'[{"id":"primary","url":"stratum+tcp://pool:3333","username":"worker","worker_template":"","password_ciphertext":"encrypted","has_password":false}]')`, config.id, org)
		require.NoError(t, err)
	}
	for index, config := range []string{"z", "a", "b"} {
		_, err := db.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at)
   SELECT org_id,'device',id,id,$1,$1,1,now() FROM device WHERE org_id=$2 AND device_identifier=$3`, config, org, miners[index])
		require.NoError(t, err)
	}
	service := fleetinventory.NewService(sqlc.New(db))
	scopes := []fleetinventory.Scope{{OrgWide: true}}
	for _, tc := range []struct {
		name       string
		descending bool
		configs    []string
		want       []string
	}{
		{"ascending across pages", false, nil, []string{miners[1], miners[2], miners[0], miners[3]}},
		{"descending keeps missing last", true, nil, []string{miners[0], miners[2], miners[1], miners[3]}},
		{"multiple configurations", false, []string{"z", "a"}, []string{miners[1], miners[0]}},
		{"unknown configuration", false, []string{"missing"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PageSize: 1, Sort: pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION, Descending: tc.descending, PoolConfigurationIds: tc.configs}
			var got []string
			for {
				result, err := service.List(ctx, org, request, scopes)
				require.NoError(t, err)
				require.EqualValues(t, len(tc.want), result.TotalCount)
				for _, item := range result.Items {
					got = append(got, item.DeviceIdentifier)
				}
				if result.NextPageToken == "" {
					break
				}
				request.PageToken = result.NextPageToken
			}
			require.Equal(t, tc.want, got)
		})
	}

	container := infra.DatabaseService.CreateTestMiners(org, 1, "https://192.0.3.1:80")[0]
	_, err = db.ExecContext(ctx, `UPDATE discovered_device SET device_class=2 WHERE device_identifier=$1`, container)
	require.NoError(t, err)
	metrics, err := timescaledb.NewTelemetryStore(db, timescaledb.DefaultConfig())
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, metrics.StoreDeviceMetrics(ctx, telemetry.DeviceMetrics{DeviceIdentifier: container, Timestamp: now, Container: &sdk.ContainerSnapshot{
		ObservedAt: now, TopologyComplete: true, Tanks: []sdk.ContainerTank{{Position: 1, Modules: []sdk.ContainerModule{{Position: 1, ObservedAt: now, Hashboards: []sdk.ContainerHashboard{
			{Position: 1, Occupancy: "occupied", MACAddress: "aa:bb:cc:dd:ee:01", ObservedAt: now},
			{Position: 2, Occupancy: "occupied", MACAddress: "aa:bb:cc:dd:ee:02", ObservedAt: now},
		}}}}},
	}}))
	for position, config := range []string{"a", "b"} {
		_, err = db.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at)
    SELECT d.org_id,'hashboard_installation',i.id,d.id,$1,$1,1,now() FROM hashboard_installation i JOIN device d ON d.id=i.device_id
    WHERE d.device_identifier=$2 AND i.removed_at IS NULL AND i.position=$3`, config, container, position+1)
		require.NoError(t, err)
	}
	for _, config := range []string{"a", "b"} {
		result, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{config}}, scopes)
		require.NoError(t, err)
		require.EqualValues(t, 2, result.TotalCount, "a module matches any assigned board configuration")
		require.Len(t, result.Items, 2)
	}
	result, err := service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, Sort: pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION}, scopes)
	require.NoError(t, err)
	require.Equal(t, pb.EntityKind_ENTITY_KIND_MODULE, result.Items[2].Ref.Kind, "mixed configurations sort between Beta and Zebra")
	_, err = db.ExecContext(ctx, `UPDATE pool_configuration_assignment SET retired_at=now(),version=version+1 WHERE organization_id=$1 AND configuration_id='a'`, org)
	require.NoError(t, err)
	result, err = service.List(ctx, org, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, PoolConfigurationIds: []string{"a"}}, scopes)
	require.NoError(t, err)
	require.Zero(t, result.TotalCount)
}
