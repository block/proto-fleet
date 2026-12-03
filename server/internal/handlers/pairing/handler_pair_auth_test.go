package pairing

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/discovery"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/enrollment"
	fleetnodepairing "github.com/block/proto-fleet/server/internal/domain/fleetnode/pairing"
	domainpairing "github.com/block/proto-fleet/server/internal/domain/pairing"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/testutil/dbtest"
)

func TestPairRequiresMinerPairBeforeRouting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		perms []string
	}{
		{name: "no permissions"},
		{name: "fleet node manage alone", perms: []string{authz.PermFleetnodeManage}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange: any target lookup or local pairing would hit a nil store.
			h := &Handler{
				discovery:        &stubFleetNodeDiscoveryRunner{nodeIDs: []int64{7}},
				fleetNodePairing: fleetnodepairing.NewService(nil, nil, nil),
			}
			req := connect.NewRequest(&pb.PairRequest{DeviceSelector: includeDevicesSelector([]string{"miner-1"})})

			// Act
			resp, err := h.Pair(ctxWithPerms(tc.perms...), req)

			// Assert
			require.Error(t, err)
			assert.True(t, fleeterror.IsForbiddenError(err))
			assert.Nil(t, resp)
		})
	}
}

func TestPair_NodeOnlyRejectsTargetsWithoutANode(t *testing.T) {
	h := &Handler{nodeOnlyDiscovery: true}
	req := connect.NewRequest(&pb.PairRequest{DeviceSelector: includeDevicesSelector([]string{"miner-1"})})

	resp, err := h.Pair(ctxWithPerms(authz.PermMinerPair), req)

	require.Nil(t, resp)
	require.Equal(t, connect.CodeFailedPrecondition, fleeterror.CodeOf(err))
	require.ErrorContains(t, err, "through a Fleet Node")
}

func TestPairWithMinerPairOnlyRoutesWithinOrganization(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database-backed pairing authorization test in short mode")
	}

	// Arrange: an existing server-discovered miner needs credentials after
	// upgrade. Another organization has a Node report for the same identifier.
	db := dbtest.GetTestDB(t)
	_, err := db.Exec(`INSERT INTO organization (id, org_id, name)
		VALUES (1, 'pair-org-1', 'Pair Org 1'), (2, 'pair-org-2', 'Pair Org 2')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO "user" (id, user_id, username, password_hash) VALUES (1, 'pair-admin', 'pair-admin', 'dummy')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO fleet_node
		(id, org_id, name, identity_pubkey, encryption_pubkey, enrollment_status)
		VALUES (7, 1, 'node-1', 'key-1', $1, 'CONFIRMED'),
		       (8, 2, 'node-2', 'key-2', $1, 'CONFIRMED')`,
		[]byte("01234567890123456789012345678901"))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO discovered_device
		(org_id, device_identifier, ip_address, port, url_scheme, driver_name, is_active, discovered_by_fleet_node_id)
		VALUES (1, 'miner-1', '10.0.0.10', '4028', 'tcp', 'virtual', TRUE, NULL),
		       (2, 'miner-1', '10.0.0.20', '4028', 'tcp', 'virtual', TRUE, 8)`)
	require.NoError(t, err)
	registry := control.NewRegistry()
	stream, err := registry.RegisterAuthenticated(7, "session-1", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1)
	require.NoError(t, err)
	stream.SetDiscoveryConfig(&gatewaypb.DiscoveryConfig{Ranges: []string{"10.0.0.0/8", "192.168.0.0/16", "172.16.0.0/12"}})
	defer stream.Unregister()
	otherStream, err := registry.RegisterAuthenticated(8, "session-2", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1)
	require.NoError(t, err)
	otherStream.SetDiscoveryConfig(&gatewaypb.DiscoveryConfig{Ranges: []string{"10.0.0.0/8", "192.168.0.0/16", "172.16.0.0/12"}})
	defer otherStream.Unregister()
	enrollmentStore := sqlstores.NewSQLFleetNodeEnrollmentStore(db)
	transactor := sqlstores.NewSQLTransactor(db)
	enrollmentSvc := enrollment.NewService(enrollmentStore, nil, transactor, nil)
	deviceStore := sqlstores.NewSQLDeviceStore(db)
	existing := &pb.Device{DeviceIdentifier: "miner-1", IpAddress: "10.0.0.10", Port: "4028", UrlScheme: "tcp"}
	require.NoError(t, deviceStore.InsertDevice(t.Context(), existing, 1, "miner-1"))
	require.NoError(t, deviceStore.UpsertDevicePairing(t.Context(), existing, 1, "AUTHENTICATION_NEEDED"))
	nodePairingSvc := fleetnodepairing.NewService(sqlstores.NewSQLFleetNodePairingStore(db), enrollmentStore, transactor).
		WithProvisioning(nil, nil, registry)
	var deviceID int64
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT id FROM device WHERE org_id = 1 AND device_identifier = 'miner-1'`).Scan(&deviceID))
	adminID := int64(1)
	require.NoError(t, nodePairingSvc.PairDevice(t.Context(), 7, deviceID, 1, &adminID))
	// No cloud service: this selection must be fulfilled entirely by the node.
	h := NewHandler(nil, discovery.NewService(registry, enrollmentSvc), nodePairingSvc, true)
	type pairResult struct {
		resp *connect.Response[pb.PairResponse]
		err  error
	}
	done := make(chan pairResult, 1)

	// Act: exercise the normal Pair handler with miner:pair, not fleetnode:manage.
	go func() {
		resp, pairErr := h.Pair(ctxWithPerms(authz.PermMinerPair), connect.NewRequest(&pb.PairRequest{
			DeviceSelector: includeDevicesSelector([]string{"miner-1", "server-only"}),
		}))
		done <- pairResult{resp: resp, err: pairErr}
	}()

	// Assert dispatch and persistence metadata stay scoped to the caller.
	select {
	case cmd := <-stream.Outgoing:
		var envelope gatewaypb.AgentCommand
		require.NoError(t, proto.Unmarshal(cmd.GetPayload(), &envelope))
		targets := envelope.GetPair().GetTargets()
		require.Len(t, targets, 1)
		assert.Equal(t, "miner-1", targets[0].GetDeviceIdentifier())
		assert.Equal(t, "10.0.0.10", targets[0].GetIpAddress())
		results, meta, admitErr := registry.AdmitAndScopePairResults(7, cmd.GetCommandId(), []*gatewaypb.FleetNodePairResult{{
			DeviceIdentifier: "miner-1", Outcome: gatewaypb.PairOutcome_PAIR_OUTCOME_PAIRED,
		}})
		require.NoError(t, admitErr)
		require.Len(t, results, 1)
		assert.Equal(t, int64(1), meta.OrgID)
		require.NotNil(t, meta.AssignedBy)
		assert.Equal(t, int64(1), *meta.AssignedBy)
		registry.PublishPairResults(7, cmd.GetCommandId(), results)
		stream.PublishAck(&gatewaypb.ControlAck{CommandId: cmd.GetCommandId(), Succeeded: true, Code: gatewaypb.AckCode_ACK_CODE_OK})
	case result := <-done:
		t.Fatalf("Pair returned before dispatch: %v", result.err)
	case cmd := <-otherStream.Outgoing:
		t.Fatalf("another organization's node received command %q", cmd.GetCommandId())
	case <-time.After(5 * time.Second):
		t.Fatal("Pair did not dispatch a command")
	}
	select {
	case result := <-done:
		require.NoError(t, result.err)
		require.NotNil(t, result.resp)
		assert.Equal(t, []string{"server-only"}, result.resp.Msg.GetFailedDeviceIds())
	case <-time.After(5 * time.Second):
		t.Fatal("Pair did not finish after acknowledgement")
	}
	select {
	case cmd := <-otherStream.Outgoing:
		t.Fatalf("another organization's node received command %q", cmd.GetCommandId())
	default:
	}
}

func TestPair_NodeOnlyAllDevicesReportsUnroutedMatches(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database-backed bulk pairing test in short mode")
	}

	db := dbtest.GetTestDB(t)
	_, err := db.Exec(`INSERT INTO organization (id, org_id, name)
		VALUES (1, 'pair-org-1', 'Pair Org 1'), (2, 'pair-org-2', 'Pair Org 2')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO fleet_node
		(id, org_id, name, identity_pubkey, encryption_pubkey, enrollment_status)
		VALUES (7, 1, 'online', 'key-1', $1, 'CONFIRMED'),
		       (8, 1, 'offline', 'key-2', $1, 'CONFIRMED'),
		       (9, 2, 'foreign', 'key-3', $1, 'CONFIRMED')`,
		[]byte("01234567890123456789012345678901"))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO discovered_device
		(org_id, device_identifier, ip_address, port, url_scheme, driver_name,
		 is_active, discovered_by_fleet_node_id, model, manufacturer)
		VALUES (1, 'online-success', '10.0.0.1', '4028', 'tcp', 'virtual', TRUE, 7, 'S19', 'Bitmain'),
		       (1, 'online-failed', '10.0.0.2', '4028', 'tcp', 'virtual', TRUE, 7, 'S19', 'Bitmain'),
		       (1, 'offline-discovery', '10.0.0.3', '4028', 'tcp', 'virtual', TRUE, 8, 'S19', 'Bitmain'),
		       (1, 'wrong-model', '10.0.0.4', '4028', 'tcp', 'virtual', TRUE, 8, 'S21', 'Bitmain'),
		       (1, 'wrong-manufacturer', '10.0.0.5', '4028', 'tcp', 'virtual', TRUE, 8, 'S19', 'Other'),
		       (1, 'inventory-only', '10.0.0.6', '4028', 'tcp', 'virtual', TRUE, NULL, 'S19', 'Bitmain'),
		       (2, 'foreign-discovery', '10.0.0.7', '4028', 'tcp', 'virtual', TRUE, 9, 'S19', 'Bitmain')`)
	require.NoError(t, err)
	deviceStore := sqlstores.NewSQLDeviceStore(db)
	existing := &pb.Device{DeviceIdentifier: "inventory-only"}
	require.NoError(t, deviceStore.InsertDevice(t.Context(), existing, 1, existing.GetDeviceIdentifier()))
	require.NoError(t, deviceStore.UpsertDevicePairing(t.Context(), existing, 1, fleetnodepairing.StatusUnpaired))

	registry := control.NewRegistry()
	streams := map[int64]*control.Stream{}
	for _, id := range []int64{7, 9} {
		stream, err := registry.RegisterAuthenticated(id, "pair-session", gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V1)
		require.NoError(t, err)
		stream.SetDiscoveryConfig(&gatewaypb.DiscoveryConfig{Ranges: []string{"10.0.0.0/24"}})
		streams[id] = stream
		t.Cleanup(stream.Unregister)
	}
	enrollmentStore := sqlstores.NewSQLFleetNodeEnrollmentStore(db)
	transactor := sqlstores.NewSQLTransactor(db)
	enrollmentSvc := enrollment.NewService(enrollmentStore, nil, transactor, nil)
	nodePairingSvc := fleetnodepairing.NewService(sqlstores.NewSQLFleetNodePairingStore(db), enrollmentStore, transactor).
		WithProvisioning(nil, nil, registry)
	pairingSvc := domainpairing.NewService(nil, deviceStore, nil, nil, nil, nil, nil, nil, nil)
	nodes := &pairTestNodes{
		handler:  NewHandler(pairingSvc, discovery.NewService(registry, enrollmentSvc), nodePairingSvc, true),
		registry: registry,
		streams:  streams,
	}

	selector := allUnpairedSelector()
	selector.GetAllDevices().Models = []string{"S19"}
	selector.GetAllDevices().Manufacturers = []string{"Bitmain"}
	done := make(chan pairFanOutResult, 1)
	go func() {
		resp, err := nodes.handler.Pair(ctxWithPerms(authz.PermMinerPair), connect.NewRequest(&pb.PairRequest{
			DeviceSelector: selector,
		}))
		result := pairFanOutResult{err: err}
		if resp != nil {
			result.resp = resp.Msg
		}
		done <- result
	}()

	cmd, batch := nodes.nextCommand(t, 7)
	require.Len(t, batch, 2)
	assert.Equal(t, "online-success", batch[0].GetDeviceIdentifier())
	assert.Equal(t, "online-failed", batch[1].GetDeviceIdentifier())

	// If discovery changes during pairing, report the miner that matched when
	// the request started.
	_, err = db.Exec(`UPDATE discovered_device SET is_active = FALSE
		WHERE org_id = 1 AND device_identifier = 'offline-discovery'`)
	require.NoError(t, err)
	nodes.publishPaired(7, cmd, batch[:1])
	nodes.ack(7, cmd)

	result := awaitPairResult(t, done)
	require.NoError(t, result.err)
	require.Equal(t, []string{"inventory-only", "offline-discovery", "online-failed"}, result.resp.GetFailedDeviceIds())
	nodes.assertNoCommand(t, 9)
}
