package fleetmanagement_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	sitesmodels "github.com/block/proto-fleet/server/internal/domain/sites/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/testutil"
)

// A site that holds a CT1 container must report its current modules as
// miners, in the same buckets as the site stats.
func TestService_GetMinerStateCounts_IncludesContainerModules(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database test in short mode")
	}

	infra := testutil.InitializeDBServiceInfrastructure(t)
	user := infra.DatabaseService.CreateSuperAdminUser()
	orgID := user.OrganizationID
	ctx := testutil.MockAuthContextForTesting(t.Context(), user.DatabaseID, orgID)
	db := infra.ServiceProvider.DB
	service := infra.ServiceProvider.FleetManagementService

	siteStore := sqlstores.NewSQLSiteStore(db)
	siteA, err := siteStore.CreateSite(ctx, sitesmodels.CreateSiteParams{OrgID: orgID, Name: "Site A"})
	require.NoError(t, err)
	siteB, err := siteStore.CreateSite(ctx, sitesmodels.CreateSiteParams{OrgID: orgID, Name: "Site B"})
	require.NoError(t, err)

	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}

	// Conventional miners: two in site A (one hashing, one offline with no
	// status) and one unassigned.
	miners := infra.DatabaseService.CreateTestMiners(orgID, 3, "https://172.17.0.10:80")
	exec(`UPDATE device SET site_id=$1 WHERE org_id=$2 AND device_identifier = ANY($3::text[])`, siteA.ID, orgID, []string{miners[0], miners[1]})
	exec(`INSERT INTO device_status(device_id,status) SELECT id,'ACTIVE' FROM device WHERE device_identifier=$1`, miners[0])

	// A paired CT1 controller in site A. The controller itself is not a miner.
	controller := infra.DatabaseService.CreateDevice(orgID, "proto")
	exec(`UPDATE discovered_device SET device_class=2 WHERE device_identifier=$1`, controller.ID)
	exec(`INSERT INTO device_pairing(device_id,pairing_status) VALUES($1,'PAIRED')`, controller.DatabaseID)
	exec(`UPDATE device SET site_id=$1 WHERE id=$2`, siteA.ID, controller.DatabaseID)
	exec(`INSERT INTO container_inventory(device_id,org_id,observed_at) VALUES($1,$2,now())`, controller.DatabaseID, orgID)
	var tank int64
	require.NoError(t, db.QueryRowContext(ctx,
		`INSERT INTO container_tank(device_id,position,first_seen_at,last_seen_at) VALUES($1,1,now(),now()) RETURNING id`,
		controller.DatabaseID).Scan(&tank))
	// Six current modules: one per bucket, two more broken states, and one
	// unknown. A retired module and a module in an absent tank do not count.
	exec(`INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at,state,state_observed_at,observation_site_id)
		VALUES ($1,1,now(),now(),'active',now(),$2),
		       ($1,2,now(),now(),'error',now(),$2),
		       ($1,3,now(),now(),'updating',now(),$2),
		       ($1,4,now(),now(),'offline',now(),$2),
		       ($1,5,now(),now(),'maintenance',now(),$2),
		       ($1,6,now(),now(),'unknown',NULL,$2)`, tank, siteA.ID)
	exec(`INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at,retired_at,state,state_observed_at,observation_site_id)
		VALUES ($1,7,now(),now(),now(),'active',now(),$2)`, tank, siteA.ID)
	var absentTank int64
	require.NoError(t, db.QueryRowContext(ctx,
		`INSERT INTO container_tank(device_id,position,first_seen_at,last_seen_at,present) VALUES($1,2,now(),now(),false) RETURNING id`,
		controller.DatabaseID).Scan(&absentTank))
	exec(`INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at,state,state_observed_at,observation_site_id)
		VALUES ($1,1,now(),now(),'active',now(),$2)`, absentTank, siteA.ID)

	type counts struct{ total, hashing, broken, offline, sleeping int32 }
	get := func(req *pb.GetMinerStateCountsRequest) counts {
		t.Helper()
		resp, err := service.GetMinerStateCounts(ctx, req)
		require.NoError(t, err)
		s := resp.GetStateCounts()
		return counts{resp.GetTotalMiners(), s.GetHashingCount(), s.GetBrokenCount(), s.GetOfflineCount(), s.GetSleepingCount()}
	}

	// Site A: 2 miners + 6 modules. Only the unknown module is outside the
	// buckets, so the buckets sum to total - 1.
	siteACounts := get(&pb.GetMinerStateCountsRequest{SiteIds: []int64{siteA.ID}})
	require.Equal(t, counts{total: 8, hashing: 2, broken: 2, offline: 2, sleeping: 1}, siteACounts)
	require.Equal(t, siteACounts.total-1, siteACounts.hashing+siteACounts.broken+siteACounts.offline+siteACounts.sleeping)

	require.Equal(t, counts{}, get(&pb.GetMinerStateCountsRequest{SiteIds: []int64{siteB.ID}}))
	require.Equal(t, counts{total: 1, offline: 1}, get(&pb.GetMinerStateCountsRequest{IncludeUnassigned: true}))
	require.Equal(t, counts{total: 9, hashing: 2, broken: 2, offline: 3, sleeping: 1}, get(&pb.GetMinerStateCountsRequest{}))

	// The module buckets must match the site stats that the site cards use.
	q := sqlc.New(db)
	siteStats, err := q.ListContainerSiteStats(ctx, sqlc.ListContainerSiteStatsParams{OrgID: orgID, SiteIds: []int64{siteA.ID}})
	require.NoError(t, err)
	require.Len(t, siteStats, 1)
	moduleCounts, err := q.CountContainerModulesByState(ctx, sqlc.CountContainerModulesByStateParams{OrgID: orgID, SiteIds: []int64{siteA.ID}})
	require.NoError(t, err)
	require.EqualValues(t, siteStats[0].ModuleCount, moduleCounts.ModuleCount)
	require.EqualValues(t, siteStats[0].HashingCount, moduleCounts.HashingCount)
	require.EqualValues(t, siteStats[0].BrokenCount, moduleCounts.BrokenCount)
	require.EqualValues(t, siteStats[0].OfflineCount, moduleCounts.OfflineCount)
	require.EqualValues(t, siteStats[0].SleepingCount, moduleCounts.SleepingCount)

	// Modules follow their container's placement. A site change withdraws
	// module readings, so the modules stay in the total as unknown until the
	// next poll.
	exec(`UPDATE device SET site_id=NULL WHERE id=$1`, controller.DatabaseID)
	require.Equal(t, counts{total: 2, hashing: 1, offline: 1}, get(&pb.GetMinerStateCountsRequest{SiteIds: []int64{siteA.ID}}))
	require.Equal(t, counts{total: 7, offline: 1}, get(&pb.GetMinerStateCountsRequest{IncludeUnassigned: true}))
	require.Equal(t, counts{total: 9, hashing: 1, offline: 2}, get(&pb.GetMinerStateCountsRequest{}))

	// A soft-deleted container contributes no modules.
	exec(`UPDATE device SET deleted_at=now() WHERE id=$1`, controller.DatabaseID)
	require.Equal(t, counts{total: 3, hashing: 1, offline: 2}, get(&pb.GetMinerStateCountsRequest{}))
}
