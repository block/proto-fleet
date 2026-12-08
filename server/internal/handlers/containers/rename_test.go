package containers_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"connectrpc.com/connect"
	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/activity"
	activitymodels "github.com/block/proto-fleet/server/internal/domain/activity/models"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	domain "github.com/block/proto-fleet/server/internal/domain/containers"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces/mocks"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/handlers/containers"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestRenameContainer(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(db)
	orgID, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: "rename", Name: "Rename"})
	require.NoError(t, err)
	site, err := q.CreateSite(ctx, sqlc.CreateSiteParams{OrgID: orgID, Name: "North", Slug: "north"})
	require.NoError(t, err)
	other, err := q.CreateSite(ctx, sqlc.CreateSiteParams{OrgID: orgID, Name: "South", Slug: "south"})
	require.NoError(t, err)
	devices := sqlstores.NewSQLDeviceStore(db)
	pair := func(identifier string, class commonpb.DeviceClass) {
		t.Helper()
		device := &discoverymodels.DiscoveredDevice{Device: pairingpb.Device{DeviceIdentifier: identifier, DeviceClass: class, Model: "CT1", Manufacturer: "Proto", DriverName: "proto", IpAddress: "192.0.2.1", Port: "8080", UrlScheme: "http"}, OrgID: orgID, IsActive: true}
		_, err := sqlstores.NewSQLDiscoveredDeviceStore(db).Save(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: orgID, DeviceIdentifier: identifier}, device)
		require.NoError(t, err)
		require.NoError(t, devices.InsertDevice(ctx, &device.Device, orgID, identifier))
		require.NoError(t, devices.UpsertDevicePairing(ctx, &device.Device, orgID, "PAIRED"))
		_, err = db.ExecContext(ctx, `UPDATE device SET site_id=$1, serial_number=$2 WHERE org_id=$3 AND device_identifier=$4`, site.ID, "SN-"+identifier, orgID, identifier)
		require.NoError(t, err)
	}
	pair("ct1", commonpb.DeviceClass_DEVICE_CLASS_CONTAINER)
	pair("miner", commonpb.DeviceClass_DEVICE_CLASS_RIG)
	// Each successful rename must record one activity event. A rejected write
	// must record none.
	var events []*activitymodels.Event
	activityStore := mocks.NewMockActivityStore(gomock.NewController(t))
	activityStore.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, event *activitymodels.Event) error {
		events = append(events, event)
		return nil
	}).AnyTimes()
	service := domain.NewService(sqlstores.NewSQLContainerStore(db)).WithActivity(activity.NewService(activityStore))
	handler := containers.NewHandler(service)

	read := []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead}
	rename := append(append([]string{}, read...), authz.PermMinerRename)
	renamer := handlerstest.CtxWithAssignments(t, orgID, handlerstest.SiteAssignment(site.ID, rename...))
	call := func(caller context.Context, identifier, name string) (string, error) {
		response, err := handler.RenameContainer(caller, connect.NewRequest(&pb.RenameContainerRequest{DeviceIdentifier: identifier, Name: name}))
		if err != nil {
			return "", err
		}
		return response.Msg.Name, nil
	}
	stored := func(identifier string) sql.NullString {
		t.Helper()
		var name sql.NullString
		require.NoError(t, db.QueryRowContext(ctx, `SELECT custom_name FROM device WHERE org_id=$1 AND device_identifier=$2`, orgID, identifier).Scan(&name))
		return name
	}
	shown := func() string {
		t.Helper()
		response, err := handler.GetContainer(renamer, connect.NewRequest(&pb.GetContainerRequest{DeviceIdentifier: "ct1"}))
		require.NoError(t, err)
		return response.Msg.Container.Name
	}

	name, err := call(renamer, "ct1", "  North yard  ")
	require.NoError(t, err)
	require.Equal(t, "North yard", name)
	require.Equal(t, sql.NullString{String: "North yard", Valid: true}, stored("ct1"))
	require.Equal(t, "North yard", shown())
	require.Len(t, events, 1)
	require.Equal(t, "container.renamed", events[0].Type)
	require.Equal(t, activitymodels.CategoryFleetManagement, events[0].Category)
	require.Equal(t, &orgID, events[0].OrganizationID)
	require.Equal(t, &site.ID, events[0].SiteID)
	require.Equal(t, "ct1", events[0].Metadata["container_identifier"])
	require.Equal(t, "North yard", events[0].Metadata["name"])
	require.Equal(t, false, events[0].Metadata["custom_name_cleared"])

	t.Run("rejected writes leave the name unchanged", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			assignments []authz.Assignment
			check       func(error) bool
		}{
			{"no rename permission", []authz.Assignment{handlerstest.SiteAssignment(site.ID, read...)}, fleeterror.IsForbiddenError},
			{"rename permission at a different site", []authz.Assignment{handlerstest.OrgAssignment(read...), handlerstest.SiteAssignment(other.ID, rename...), handlerstest.SiteAssignment(site.ID, read...)}, fleeterror.IsForbiddenError},
			{"no read access", []authz.Assignment{handlerstest.SiteAssignment(other.ID, rename...)}, fleeterror.IsNotFoundError},
		} {
			_, err := call(handlerstest.CtxWithAssignments(t, orgID, tc.assignments...), "ct1", "Denied")
			require.True(t, tc.check(err), "%s: got %v", tc.name, err)
		}
		_, err := call(ctx, "ct1", "Denied")
		require.True(t, fleeterror.IsAuthenticationError(err), "got %v", err)
		_, err = call(renamer, "ct1", strings.Repeat("é", domain.MaxNameLength+1))
		require.True(t, fleeterror.IsInvalidArgumentError(err), "got %v", err)
		_, err = call(renamer, "ct1", "North\nyard")
		require.True(t, fleeterror.IsInvalidArgumentError(err), "got %v", err)
		require.Equal(t, "North yard", shown())
		require.Len(t, events, 1)
	})

	t.Run("accepts the maximum length in characters", func(t *testing.T) {
		longest := strings.Repeat("é", domain.MaxNameLength)
		name, err := call(renamer, "ct1", longest)
		require.NoError(t, err)
		require.Equal(t, longest, name)
	})

	t.Run("a miner is not a container", func(t *testing.T) {
		recorded := len(events)
		_, err := call(renamer, "miner", "Not a container")
		require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)
		require.False(t, stored("miner").Valid)
		require.Len(t, events, recorded)
	})

	t.Run("an empty name restores the generated name", func(t *testing.T) {
		name, err := call(renamer, "ct1", "   ")
		require.NoError(t, err)
		require.Equal(t, "Container SN-ct1", name)
		require.False(t, stored("ct1").Valid)
		require.Equal(t, "Container SN-ct1", shown())
		last := events[len(events)-1]
		require.Equal(t, "Container SN-ct1", last.Metadata["name"])
		require.Equal(t, true, last.Metadata["custom_name_cleared"])
	})

	t.Run("the write applies only at the authorized site", func(t *testing.T) {
		recorded := len(events)
		_, err := service.Rename(ctx, orgID, "ct1", "Moved", &other.ID)
		require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)
		_, err = service.Rename(ctx, orgID, "ct1", "Moved", nil)
		require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)
		require.False(t, stored("ct1").Valid)
		require.Len(t, events, recorded)
	})

	t.Run("an unassigned container needs organization-wide permission", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `UPDATE device SET site_id=NULL WHERE org_id=$1 AND device_identifier='ct1'`, orgID)
		require.NoError(t, err)
		recorded := len(events)
		_, err = call(renamer, "ct1", "Yard spare")
		require.True(t, fleeterror.IsNotFoundError(err), "site-scoped caller: got %v", err)
		_, err = call(handlerstest.CtxWithAssignments(t, orgID, handlerstest.OrgAssignment(read...)), "ct1", "Yard spare")
		require.True(t, fleeterror.IsForbiddenError(err), "organization reader: got %v", err)
		require.False(t, stored("ct1").Valid)
		require.Len(t, events, recorded)

		name, err := call(handlerstest.CtxWithAssignments(t, orgID, handlerstest.OrgAssignment(rename...)), "ct1", "Yard spare")
		require.NoError(t, err)
		require.Equal(t, "Yard spare", name)
		require.Equal(t, sql.NullString{String: "Yard spare", Valid: true}, stored("ct1"))
		require.Len(t, events, recorded+1)
		require.Nil(t, events[recorded].SiteID)
	})
}
