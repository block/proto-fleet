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
	"github.com/block/proto-fleet/server/internal/domain/authz"
	domain "github.com/block/proto-fleet/server/internal/domain/containers"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/handlers/containers"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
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
	handler := containers.NewHandler(domain.NewService(sqlstores.NewSQLContainerStore(db)))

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
	})

	t.Run("accepts the maximum length in characters", func(t *testing.T) {
		longest := strings.Repeat("é", domain.MaxNameLength)
		name, err := call(renamer, "ct1", longest)
		require.NoError(t, err)
		require.Equal(t, longest, name)
	})

	t.Run("a miner is not a container", func(t *testing.T) {
		_, err := call(renamer, "miner", "Not a container")
		require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)
		require.False(t, stored("miner").Valid)
	})

	t.Run("an empty name restores the generated name", func(t *testing.T) {
		name, err := call(renamer, "ct1", "   ")
		require.NoError(t, err)
		require.Equal(t, "Container SN-ct1", name)
		require.False(t, stored("ct1").Valid)
		require.Equal(t, "Container SN-ct1", shown())
	})

	t.Run("the write applies only at the authorized site", func(t *testing.T) {
		service := domain.NewService(sqlstores.NewSQLContainerStore(db))
		_, err := service.Rename(ctx, orgID, "ct1", "Moved", &other.ID)
		require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)
		_, err = service.Rename(ctx, orgID, "ct1", "Moved", nil)
		require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)
		require.False(t, stored("ct1").Valid)
	})
}
