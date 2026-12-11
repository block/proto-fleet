//go:build !race

// This file holds the one test of this package that needs PostgreSQL. CI runs
// this package two times: the Lint job runs it with the race detector and with
// no database, and the `other` test shard runs it with a database and without
// the race detector. The build constraint keeps this test in the shard only.

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"testing"
	"time"

	"connectrpc.com/authn"
	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	minercommandv1 "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/internal/domain/apikey"
	"github.com/block/proto-fleet/server/internal/domain/deviceendpoints"
	fleetnodeauth "github.com/block/proto-fleet/server/internal/domain/fleetnode/auth"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	fleetnodediscovery "github.com/block/proto-fleet/server/internal/domain/fleetnode/discovery"
	fleetnodeenrollment "github.com/block/proto-fleet/server/internal/domain/fleetnode/enrollment"
	fleetnodepairing "github.com/block/proto-fleet/server/internal/domain/fleetnode/pairing"
	"github.com/block/proto-fleet/server/internal/domain/miner"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	minermodels "github.com/block/proto-fleet/server/internal/domain/miner/models"
	serverpairing "github.com/block/proto-fleet/server/internal/domain/pairing"
	"github.com/block/proto-fleet/server/internal/domain/plugins"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/handlers/fleetnode/gateway"
	pairinghandler "github.com/block/proto-fleet/server/internal/handlers/pairing"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// streamAcker carries the node's acknowledgements back to Fleet's control
// stream.
type streamAcker struct{ stream *control.Stream }

func (a streamAcker) Send(req *pb.ControlStreamRequest) error {
	if ack := req.GetAck(); ack != nil {
		a.stream.PublishAck(ack)
	}
	return nil
}

// reportingGateway sends the node's pairing reports to Fleet's gateway handler
// as the node that Fleet authenticated.
type reportingGateway struct {
	gatewayClient
	handler *gateway.Handler
	subject *fleetnodeauth.Subject
}

func (g reportingGateway) ReportPairedDevices(ctx context.Context, req *connect.Request[pb.ReportPairedDevicesRequest]) (*connect.Response[pb.ReportPairedDevicesResponse], error) {
	return g.handler.ReportPairedDevices(authn.SetInfo(ctx, g.subject), req)
}

// An operator saves the update token of a healthy CT1 container that a Fleet
// Node manages, with the Pair call of the Update ProtoOS dialog. Fleet sends
// the token to the node in a pair command, the node checks both controllers
// with it, and Fleet stores the credential that the node sealed. The next
// update call carries the token, and the controllers install ProtoOS.
// Only the control stream between Fleet and the node is replaced.
func TestCT1SimulatorUpdateTokenSavedWithPairThroughNode(t *testing.T) {
	const token, tag = "update-token-1", "v0.6.2"
	key, keyFile := ct1ReleaseKey(t)
	container := startCT1BehindNode(t, true, "CT1_TANKS=1", "CT1_MODULES_PER_TANK=1", "CT1_UPDATE_STEP=150ms",
		"CT1_PROTOOS_TRUSTED_KEY_FILES="+keyFile, "CT1_PROTOOS_UPDATE_TOKEN="+token)

	// Fleet, with a confirmed node that discovered the container.
	infra := testutil.InitializeDBServiceInfrastructure(t)
	admin := infra.DatabaseService.CreateSuperAdminUser()
	db, orgID := infra.ServiceProvider.DB, admin.OrganizationID
	ctx := testutil.MockAuthContextForTesting(t.Context(), admin.DatabaseID, orgID)
	transactor := sqlstores.NewSQLTransactor(db)
	enrollmentStore := sqlstores.NewSQLFleetNodeEnrollmentStore(db)
	enrollment := fleetnodeenrollment.NewService(enrollmentStore, apikey.NewService(sqlstores.NewSQLApiKeyStore(db), nil), transactor, nil)
	identity, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	code, pending, _, err := enrollment.CreateCodeWithEnrollmentID(ctx, admin.DatabaseID, orgID, time.Hour)
	require.NoError(t, err)
	node, _, err := enrollment.RegisterFleetNode(ctx, code, "ct1-node", identity, []byte("01234567890123456789012345678901"))
	require.NoError(t, err)
	_, _, err = enrollment.ConfirmExpected(ctx, node.ID, orgID, pending, admin.DatabaseID)
	require.NoError(t, err)
	const identifier = "ct1-behind-node"
	endpointKey, err := deviceendpoints.Key(container.config.Endpoints)
	require.NoError(t, err)
	endpoints, err := deviceendpoints.Encode(container.config.Endpoints)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO discovered_device (org_id, device_identifier, ip_address, port, url_scheme, rpc_port,
			driver_name, model, manufacturer, device_class, is_active, discovered_by_fleet_node_id, endpoint_key, endpoints)
		VALUES ($1, $2, $3, $4, $5, $6, 'proto', 'CT1', 'Proto', $7, TRUE, $8, $9, $10)`,
		orgID, identifier, container.config.IPAddress, container.config.Port, container.config.URLScheme, container.config.RPCPort,
		int32(commonpb.DeviceClass_DEVICE_CLASS_CONTAINER), node.ID, endpointKey, endpoints)
	require.NoError(t, err)

	registry := control.NewRegistry()
	stream := registry.Register(node.ID)
	t.Cleanup(stream.Unregister)
	miners := miner.NewMinerService(db, sqlstores.NewSQLUserStore(db), infra.ServiceProvider.EncryptService, infra.ServiceProvider.FilesService,
		plugins.NewManager(&plugins.Config{})).WithCommandSender(container.link)
	pairing := fleetnodepairing.NewService(sqlstores.NewSQLFleetNodePairingStore(db), enrollmentStore, transactor).
		WithProvisioning(sqlstores.NewSQLDeviceStore(db), sqlstores.NewSQLDiscoveredDeviceStore(db), registry).
		// Discovery ranges are private IPv4 networks, and the simulator listens
		// on the loopback address.
		WithDiscoveryConfig(nil)
	pairing.WithMinerInvalidator(miners.InvalidateMinerByID)
	// The server's own pairing refuses a device that a node discovered.
	direct := serverpairing.NewService(sqlstores.NewSQLDiscoveredDeviceStore(db), sqlstores.NewSQLDeviceStore(db), transactor,
		infra.ServiceProvider.EncryptService, nil, nil, nil, nil)
	handler := pairinghandler.NewHandler(direct, fleetnodediscovery.NewService(registry, enrollment), pairing, false)
	reports := reportingGateway{
		gatewayClient: container.link.client,
		handler:       gateway.NewHandler(enrollment, nil, pairing, registry, infra.ServiceProvider.FilesService),
		subject:       &fleetnodeauth.Subject{FleetNodeID: node.ID, OrgID: orgID, Name: "ct1-node"},
	}
	// The node runs each pair command that Fleet sends on the control stream.
	go func() {
		for {
			select {
			case <-t.Context().Done():
				return
			case cmd := <-stream.Outgoing:
				var wire pb.AgentCommand
				if err := proto.Unmarshal(cmd.GetPayload(), &wire); err != nil || wire.GetPair() == nil {
					stream.PublishAck(&pb.ControlAck{CommandId: cmd.GetCommandId(), Code: pb.AckCode_ACK_CODE_BAD_REQUEST})
					continue
				}
				container.link.run.handlePairCommand(t.Context(), reports, streamAcker{stream}, cmd.GetCommandId(), wire.GetPair(), discardLogger(t))
			}
		}
	}()
	pair := func(credentials *pairingpb.Credentials) (*pairingpb.PairResponse, error) {
		response, err := handler.Pair(ctx, connect.NewRequest(&pairingpb.PairRequest{
			Credentials: credentials,
			DeviceSelector: &minercommandv1.DeviceSelector{SelectionType: &minercommandv1.DeviceSelector_IncludeDevices{
				IncludeDevices: &commonpb.DeviceIdentifierList{DeviceIdentifiers: []string{identifier}},
			}},
		}))
		if err != nil {
			return nil, err
		}
		return response.Msg, nil
	}
	type binding struct {
		deviceID, node  int64
		status          string
		endpoints       string
		password        sql.NullString
		devicesInOrgNow int
	}
	bindingOf := func() binding {
		t.Helper()
		var b binding
		require.NoError(t, db.QueryRowContext(ctx, `SELECT d.id, fnd.fleet_node_id, dp.pairing_status, dd.endpoints::text, mc.password_enc,
				(SELECT count(*) FROM device WHERE org_id = $1 AND deleted_at IS NULL)
			FROM device d
			JOIN fleet_node_device fnd ON fnd.device_id = d.id
			JOIN device_pairing dp ON dp.device_id = d.id
			JOIN discovered_device dd ON dd.id = d.discovered_device_id
			LEFT JOIN miner_credentials mc ON mc.device_id = d.id
			WHERE d.org_id = $1 AND d.device_identifier = $2 AND d.deleted_at IS NULL`, orgID, identifier).
			Scan(&b.deviceID, &b.node, &b.status, &b.endpoints, &b.password, &b.devicesInOrgNow))
		return b
	}
	updater := func() interfaces.FrigateUpdater {
		t.Helper()
		handle, err := miners.GetMinerFromDeviceIdentifier(ctx, minermodels.DeviceIdentifier(identifier))
		require.NoError(t, err)
		u, ok := handle.(interfaces.FrigateUpdater)
		require.True(t, ok, "the handle reaches the controllers through the node")
		return u
	}
	supportOf := func(u interfaces.FrigateUpdater) []sdk.FrigateInstanceSupport {
		t.Helper()
		var supports []sdk.FrigateInstanceSupport
		require.Eventually(t, func() bool {
			supports, err = u.FrigateUpdateSupport(t.Context())
			return err == nil && len(supports) == 2 && supports[0].Err == "" && supports[1].Err == ""
		}, 20*time.Second, 100*time.Millisecond, "the controllers did not report update support: %v", err)
		return supports
	}

	// The node pairs the container with no credential. It is healthy, but the
	// controllers refuse a ProtoOS update from Fleet.
	response, err := pair(nil)
	require.NoError(t, err)
	require.Empty(t, response.GetFailedDeviceIds())
	paired := bindingOf()
	require.Equal(t, node.ID, paired.node)
	require.Equal(t, "PAIRED", paired.status)
	require.False(t, paired.password.Valid, "the container is paired with no credential")
	for _, s := range supportOf(updater()) {
		require.False(t, s.ProtoOS.SelfSupported, s.InstanceID)
		require.Equal(t, "UPDATE_UNAUTHENTICATED", s.ProtoOS.SupportReason, s.InstanceID)
	}

	// Controllers with MDK authentication off accept any bearer credential on
	// the calls that pairing makes. Thus a wrong token is saved, as on the
	// direct path, and the controllers still refuse ProtoOS updates.
	password := "wrong-token"
	response, err = pair(&pairingpb.Credentials{Password: &password})
	require.NoError(t, err)
	require.Empty(t, response.GetFailedDeviceIds())
	for _, s := range supportOf(updater()) {
		require.Equal(t, "UPDATE_UNAUTHENTICATED", s.ProtoOS.SupportReason, s.InstanceID)
	}

	// The dialog saves the token: Pair with an empty username and the token as
	// the password. Pair returns after Fleet stored the node's credential.
	password = token
	response, err = pair(&pairingpb.Credentials{Password: &password})
	require.NoError(t, err)
	require.Empty(t, response.GetFailedDeviceIds())
	saved := bindingOf()
	require.Equal(t, paired.deviceID, saved.deviceID, "the device keeps its identity")
	require.Equal(t, paired.node, saved.node, "the node keeps the device")
	require.Equal(t, "PAIRED", saved.status)
	require.Equal(t, paired.endpoints, saved.endpoints, "the endpoint group does not change")
	require.Equal(t, 1, saved.devicesInOrgNow, "re-authentication creates no second device")
	require.True(t, saved.password.Valid, "Fleet stores the credential that the node sealed")
	require.NotContains(t, saved.password.String, token, "Fleet stores the token only in the node's sealed form")

	// The next update calls carry the token, and both controllers install the
	// ProtoOS package.
	authorized := updater()
	for _, s := range supportOf(authorized) {
		require.True(t, s.ProtoOS.SelfSupported, s.InstanceID)
		require.Empty(t, s.ProtoOS.SupportReason, s.InstanceID)
	}
	const job = "d1e2f3a4-0000-4000-8000-000000000008"
	instances := []string{"pair-a", "pair-b"}
	pkg, digest, statement, signature := ct1SignedPackage(t, key, 1<<20+777, map[string]any{
		"package": "proto-os", "version": sdk.ProtoOSDebianVersion(tag), "architecture": "all",
		"repository": "block/proto-fleet", "min_installed_version": "",
	})
	ref := interfaces.FrigatePackageRef{ID: "pkg-" + job, Filename: sdk.ProtoOSAssetName(tag), SizeBytes: int64(len(pkg)), SHA256: digest}
	container.artifacts.files[ref.ID] = pkg
	targets := make([]interfaces.FrigateStageTarget, 0, len(instances))
	for _, instance := range instances {
		manifest := sdk.FrigateManifest{
			JobID: job, InstanceID: instance, ExpectedInstanceIDs: instances, ReleaseTag: tag, AssetName: sdk.ProtoOSAssetName(tag),
			TargetVersion: sdk.ProtoOSDebianVersion(tag), SHA256: digest, SizeBytes: int64(len(pkg)), Actor: "fleet:tester@example.com",
			Coordination: sdk.FrigateCoordinationSelf, Package: sdk.FrigatePackageProtoOS, ReleaseStatement: statement, ReleaseSignature: signature,
		}
		progress, err := authorized.FrigateStageBegin(t.Context(), instance, manifest)
		require.NoError(t, err, instance)
		targets = append(targets, interfaces.FrigateStageTarget{InstanceID: instance, Manifest: manifest, ManifestSHA256: progress.ManifestSHA256})
	}
	stager, ok := authorized.(interfaces.FrigatePackageStager)
	require.True(t, ok)
	outcomes, err := stager.FrigateStagePackage(t.Context(), ref, targets)
	require.NoError(t, err)
	for i, outcome := range outcomes {
		require.NoError(t, outcome.Err, instances[i])
	}
	require.Eventually(t, func() bool {
		supports, err := authorized.FrigateUpdateSupport(t.Context())
		if err != nil || len(supports) != 2 {
			return false
		}
		for _, s := range supports {
			if s.ProtoOS.Job.JobID != job || s.ProtoOS.Job.State != sdk.FrigateProtoOSJobSucceeded || s.ProtoOS.InstalledVersion != sdk.ProtoOSDebianVersion(tag) {
				return false
			}
		}
		return true
	}, 40*time.Second, 50*time.Millisecond, "both controllers install the package")
}
