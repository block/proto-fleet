package command_test

import (
	"context"
	"testing"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestContainerMiningDispatchChecksOwnershipAuthorizationAndDuplicates(t *testing.T) {
	conn, dbs, user := setupRetentionTest(t)
	q := sqlc.New(conn)
	device := dbs.CreateDevice(user.OrganizationID, "proto")
	_, err := q.UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{OrgID: user.OrganizationID, DeviceIdentifier: device.ID, DriverName: "proto", DeviceClass: 2, IpAddress: "10.0.0.10", Port: "8080", UrlScheme: "http", IsActive: true})
	require.NoError(t, err)
	_, err = q.UpsertDevicePairing(t.Context(), sqlc.UpsertDevicePairingParams{DeviceID: device.DatabaseID, PairingStatus: sqlc.PairingStatusEnumPAIRED})
	require.NoError(t, err)
	realQueue := queue.NewDatabaseMessageQueue(&queue.Config{DequeLimit: 10, MaxFailureRetries: 3}, conn)
	svc := newDispatchIntegrationTestService(t, conn, failingEnqueueQueue{delegate: realQueue})
	ctx := testutil.MockAuthContextForTesting(t.Context(), user.DatabaseID, user.OrganizationID)
	req := sdk.ContainerMiningRequest{Action: "set_mining", Mining: new(false)}
	denied := func(context.Context, *int64, sdk.ContainerMiningRequest) error {
		return fleeterror.NewForbiddenError("denied")
	}
	allow := func(_ context.Context, site *int64, r sdk.ContainerMiningRequest) error {
		require.Nil(t, site)
		require.Equal(t, req, r)
		return nil
	}
	_, err = svc.SetContainerMining(ctx, device.ID, req, denied)
	require.True(t, fleeterror.IsForbiddenError(err))
	_, err = svc.ReadContainerMining(ctx, device.ID, sdk.ContainerMiningRequest{Action: "status"}, denied)
	require.True(t, fleeterror.IsForbiddenError(err))
	foreign := testutil.MockAuthContextForTesting(t.Context(), user.DatabaseID, user.OrganizationID+100)
	_, err = svc.SetContainerMining(foreign, device.ID, req, allow)
	require.True(t, fleeterror.IsNotFoundError(err))
	_, err = svc.ReadContainerMining(foreign, device.ID, sdk.ContainerMiningRequest{Action: "status"}, denied)
	require.True(t, fleeterror.IsNotFoundError(err))
	result, err := svc.SetContainerMining(ctx, device.ID, req, allow)
	require.NoError(t, err)
	require.NotEmpty(t, result.BatchIdentifier)
	_, err = svc.SetContainerMining(ctx, device.ID, req, allow)
	require.ErrorContains(t, err, "already pending")
	batch, err := svc.GetContainerControlResult(ctx, device.ID, result.BatchIdentifier, func(context.Context, *int64) error { return nil })
	require.NoError(t, err)
	require.EqualValues(t, 1, batch.TotalCount)
	_, err = svc.SetContainerMining(ctx, device.ID, sdk.ContainerMiningRequest{Action: "status"}, allow)
	require.Error(t, err)
	_, err = svc.ReadContainerMining(ctx, device.ID, req, allow)
	require.Error(t, err)
}

// The web app sends "select all" without a filter if its capability check fails.
func TestSleepForAllDevicesDoesNotStopAContainer(t *testing.T) {
	conn, dbs, user := setupRetentionTest(t)
	container, _, _ := seedTankController(t, conn, dbs, user.OrganizationID)
	rig := dbs.CreateDevice(user.OrganizationID, "proto")
	_, err := conn.ExecContext(t.Context(), `INSERT INTO device_pairing(device_id,pairing_status) VALUES($1,'PAIRED')`, rig.DatabaseID)
	require.NoError(t, err)
	svc := newDispatchIntegrationTestService(t, conn, failingEnqueueQueue{delegate: queue.NewDatabaseMessageQueue(&queue.Config{DequeLimit: 10, MaxFailureRetries: 3}, conn)})
	ctx := testutil.MockAuthContextForTesting(t.Context(), user.DatabaseID, user.OrganizationID)

	all := &pb.DeviceSelector{SelectionType: &pb.DeviceSelector_AllDevices{}}
	result, err := svc.StopMining(ctx, all)
	require.NoError(t, err)
	require.Equal(t, []string{rig.ID}, result.DispatchedDeviceIdentifiers)
	result, err = svc.Reboot(ctx, all)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{rig.ID, container}, result.DispatchedDeviceIdentifiers, "other commands do not change")

	result, err = svc.StopMining(ctx, &pb.DeviceSelector{SelectionType: &pb.DeviceSelector_IncludeDevices{
		IncludeDevices: &commonpb.DeviceIdentifierList{DeviceIdentifiers: []string{container}},
	}})
	require.NoError(t, err)
	require.Equal(t, []string{container}, result.DispatchedDeviceIdentifiers)
}

func TestContainerResumeRequiresAnUpdatedFleetNode(t *testing.T) {
	for _, tc := range []struct {
		version gatewaypb.CommandProtocolVersion
		resume  bool
	}{
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V23, false},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V24, true},
	} {
		t.Run(tc.version.String(), func(t *testing.T) {
			conn, dbs, user := setupRetentionTest(t)
			identifier, deviceID, _ := seedTankController(t, conn, dbs, user.OrganizationID)
			registry := control.NewRegistry()
			stream, err := registry.RegisterAuthenticated(bindTankControllerToFleetNode(t, conn, user.OrganizationID, deviceID), "session", tc.version)
			require.NoError(t, err)
			defer stream.Unregister()
			svc := newDispatchIntegrationTestService(t, conn, failingEnqueueQueue{delegate: queue.NewDatabaseMessageQueue(&queue.Config{DequeLimit: 10, MaxFailureRetries: 1}, conn)})
			svc.SetCommandProtocolChecker(registry)
			ctx := testutil.MockAuthContextForTesting(t.Context(), user.DatabaseID, user.OrganizationID)
			allow := func(context.Context, *int64, sdk.ContainerMiningRequest) error { return nil }
			_, err = svc.SetContainerMining(ctx, identifier, sdk.ContainerMiningRequest{Action: sdk.ContainerMiningResume}, allow)
			if tc.resume {
				require.NoError(t, err)
				return
			}
			require.True(t, fleeterror.IsFailedPreconditionError(err), "got %v", err)
			_, err = svc.SetContainerMining(ctx, identifier, sdk.ContainerMiningRequest{Action: "set_mining", Mining: new(true)}, allow)
			require.NoError(t, err, "an older node still wakes a container")
		})
	}
}
