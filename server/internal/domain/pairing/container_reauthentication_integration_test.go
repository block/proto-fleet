package pairing_test

import (
	"context"
	"testing"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/internal/domain/deviceendpoints"
	"github.com/block/proto-fleet/server/internal/domain/miner"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	minermodels "github.com/block/proto-fleet/server/internal/domain/miner/models"
	discovery "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/pairing"
	"github.com/block/proto-fleet/server/internal/domain/plugins"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	sdkmocks "github.com/block/proto-fleet/server/sdk/v1/mocks"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// updateTokenDevice is a CT1 handle that answers update support. Only support
// is read; the other update calls are not used.
type updateTokenDevice struct {
	*sdkmocks.MockDevice
	sdk.DeviceFrigateUpdater
}

func (d updateTokenDevice) FrigateUpdateSupport(context.Context) ([]sdk.FrigateInstanceSupport, error) {
	return []sdk.FrigateInstanceSupport{{InstanceID: "pair-a"}, {InstanceID: "pair-b"}}, nil
}

// A healthy HA pair that Fleet paired with no token gets the update token of
// its controllers through the existing re-authentication (Pair with an empty
// username and the token as the password). Pairing keeps the device, its
// endpoint group and its pairing state, and stores the token, so that the next
// update call sends it to the controllers.
func TestReauthenticatingAPairedHAContainerStoresItsUpdateToken(t *testing.T) {
	const token = "update-token-1"
	infra := testutil.InitializeDBServiceInfrastructure(t)
	admin := infra.DatabaseService.CreateSuperAdminUser()
	db := infra.ServiceProvider.DB
	discoveredStore := sqlstores.NewSQLDiscoveredDeviceStore(db)
	deviceStore := sqlstores.NewSQLDeviceStore(db)
	encryption := infra.ServiceProvider.EncryptService

	endpoints := []*commonpb.DeviceEndpoint{
		{Id: "pair-a", DeviceKey: "ct1:cluster-1", MemberIds: []string{"pair-a", "pair-b"}, Host: "10.20.0.1", Port: 8080, UrlScheme: "http", RpcPort: 9095},
		{Id: "pair-b", DeviceKey: "ct1:cluster-1", MemberIds: []string{"pair-a", "pair-b"}, Host: "10.20.0.2", Port: 8080, UrlScheme: "http", RpcPort: 9095},
	}
	container := pb.Device{
		DeviceClass: commonpb.DeviceClass_DEVICE_CLASS_CONTAINER, DriverName: "proto", Model: "CT1", Manufacturer: "Proto",
		IpAddress: "10.20.0.1", Port: "8080", UrlScheme: "http", RpcPort: 9095, SerialNumber: "pair-a", FirmwareVersion: "1.4.0",
		Endpoints: endpoints,
	}
	ctx := testutil.MockAuthContextForTesting(t.Context(), admin.DatabaseID, admin.OrganizationID)
	saved, err := discoveredStore.SaveDirect(ctx, discovery.DeviceOrgIdentifier{OrgID: admin.OrganizationID, DeviceIdentifier: "ct1-pair"},
		&discovery.DiscoveredDevice{Device: container, OrgID: admin.OrganizationID, IsActive: true})
	require.NoError(t, err)
	identifier := saved.DeviceIdentifier
	require.NoError(t, deviceStore.InsertDevice(ctx, &saved.Device, admin.OrganizationID, identifier))
	require.NoError(t, deviceStore.UpsertDevicePairing(ctx, &saved.Device, admin.OrganizationID, pairing.StatusPaired))
	var deviceID int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT id FROM device WHERE device_identifier=$1 AND deleted_at IS NULL`, identifier).Scan(&deviceID))
	endpointsBefore, err := deviceendpoints.Encode(endpoints)
	require.NoError(t, err)

	ctrl := gomock.NewController(t)
	driver := sdkmocks.NewMockDriver(ctrl)
	tokenCredential := sdk.UsernamePassword{Password: token}
	driver.EXPECT().PairDevice(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, info sdk.DeviceInfo, access sdk.SecretBundle) (sdk.DeviceInfo, error) {
			require.Equal(t, tokenCredential, access.Kind, "pairing checks the controllers with the new credential")
			require.Len(t, info.Endpoints, 2, "pairing reaches both controllers")
			info.SerialNumber, info.Model, info.Manufacturer, info.FirmwareVersion = "pair-a", "CT1", "Proto", "1.4.0"
			info.DeviceClass = sdk.DeviceClassContainer
			return info, nil
		})
	manager := plugins.NewManager(&plugins.Config{})
	require.NoError(t, manager.RegisterPluginForTest(&plugins.LoadedPlugin{
		Name: "ct1", Identifier: sdk.DriverIdentifier{DriverName: "proto"}, Driver: &sdkmocks.ScopedDriverFixture{Driver: driver},
		Caps: sdk.Capabilities{sdk.CapabilityPairing: true, sdk.CapabilityFrigateServerUpdate: true},
	}))
	pairer := plugins.NewPairer(manager, sqlstores.NewSQLTransactor(db), discoveredStore, deviceStore, encryption)
	service, ctx := setupTestService(t, infra, admin, pairer, &MockDiscoverer{})

	request := createPairRequest([]string{identifier})
	password := token
	request.Credentials = &pb.Credentials{Password: &password}
	response, err := service.PairDevices(ctx, request)

	require.NoError(t, err)
	require.Empty(t, response.GetFailedDeviceIds())
	var sameDevice int64
	var devices int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT max(id), count(*) FROM device WHERE org_id=$1 AND deleted_at IS NULL`, admin.OrganizationID).Scan(&sameDevice, &devices))
	require.Equal(t, 1, devices, "re-authentication creates no second device")
	require.Equal(t, deviceID, sameDevice, "the device keeps its identity and history")
	status, err := deviceStore.GetDevicePairingStatusByIdentifier(ctx, identifier, admin.OrganizationID)
	require.NoError(t, err)
	require.Equal(t, pairing.StatusPaired, status)
	after, err := discoveredStore.GetDevice(ctx, discovery.DeviceOrgIdentifier{OrgID: admin.OrganizationID, DeviceIdentifier: identifier})
	require.NoError(t, err)
	endpointsAfter, err := deviceendpoints.Encode(after.Endpoints)
	require.NoError(t, err)
	require.JSONEq(t, string(endpointsBefore), string(endpointsAfter), "the endpoint group does not change")
	require.Equal(t, "pair-a", after.SerialNumber)

	// The next update call resolves a handle from the stored credential.
	driver.EXPECT().NewDevice(gomock.Any(), identifier, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, info sdk.DeviceInfo, access sdk.SecretBundle) (sdk.NewDeviceResult, error) {
			require.Equal(t, tokenCredential, access.Kind, "the handle holds the token for both controllers")
			require.Len(t, info.Endpoints, 2)
			device := sdkmocks.NewMockDevice(ctrl)
			device.EXPECT().Close(gomock.Any()).Return(nil).AnyTimes()
			return sdk.NewDeviceResult{Device: updateTokenDevice{MockDevice: device}}, nil
		})
	miners := miner.NewMinerService(db, sqlstores.NewSQLUserStore(db), encryption, infra.ServiceProvider.FilesService, manager)
	handle, err := miners.GetMinerFromDeviceIdentifier(ctx, minermodels.DeviceIdentifier(identifier))
	require.NoError(t, err)
	updater, ok := handle.(interfaces.FrigateUpdater)
	require.True(t, ok)
	supports, err := updater.FrigateUpdateSupport(ctx)
	require.NoError(t, err)
	require.Len(t, supports, 2)
}
