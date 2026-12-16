package pairing_test

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fleetmanagementv1 "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	minercommandv1 "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	fleetnodepairing "github.com/block/proto-fleet/server/internal/domain/fleetnode/pairing"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
)

func discoveredDeviceID(t *testing.T, db *sql.DB, orgID int64, identifier string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.QueryRow(
		`SELECT id FROM discovered_device WHERE org_id=$1 AND device_identifier=$2 AND deleted_at IS NULL`,
		orgID, identifier).Scan(&id))
	return id
}

// An explicit selection reaches a container that the requesting node already
// manages, so that the node can re-authenticate it. Each other selection and
// each other device stays as it was: pair-all, filter pairing and the listing
// do not show a managed device, and an explicit selection does not reach a
// managed miner, a cloud-paired container, a container that another node
// manages, a container whose discovery row was re-created, or a container that
// has an unbound second row.
func TestExplicitSelectionReachesOnlyDevicesThatTheRequestingNodeManages(t *testing.T) {
	ctx := t.Context()
	db, orgID, pairing, enrollment := setupPairingTest(t)
	nodeA := createFleetNode(t, enrollment, orgID, "node-reauth-a")
	nodeB := createFleetNode(t, enrollment, orgID, "node-reauth-b")
	ids := []string{
		"mac:nb-paired", "mac:nb-default", "mac:nb-authneeded", "mac:nb-fresh",
		"mac:nb-cloud", "mac:nb-other-node", "mac:nb-recreated", "mac:nb-multi", "mac:nb-miner",
	}
	for _, id := range ids {
		upsertNodeDiscovered(t, pairing, orgID, nodeA, id)
	}
	boundTo := func(node int64, identifier, status string) int64 {
		device := deviceForDiscovered(t, db, orgID, identifier)
		bindDeviceToNode(t, db, orgID, node, device)
		setPairingStatus(t, db, device, status)
		return device
	}
	boundTo(nodeA, "mac:nb-paired", "PAIRED")
	boundTo(nodeA, "mac:nb-default", "DEFAULT_PASSWORD")
	boundTo(nodeA, "mac:nb-authneeded", "AUTHENTICATION_NEEDED")
	setPairingStatus(t, db, deviceForDiscovered(t, db, orgID, "mac:nb-cloud"), "PAIRED")
	boundTo(nodeB, "mac:nb-other-node", "PAIRED")
	boundTo(nodeA, "mac:nb-multi", "PAIRED")
	boundTo(nodeA, "mac:nb-miner", "PAIRED")
	_, err := db.Exec(`INSERT INTO device (device_identifier, mac_address, serial_number, org_id, discovered_device_id)
		VALUES ('dev-nb-multi-unbound', 'aa:bb:cc:00:fe:01', 'sn-nb-multi-unbound', $1, $2)`,
		orgID, discoveredDeviceID(t, db, orgID, "mac:nb-multi"))
	require.NoError(t, err)
	// A paired device keeps its identifier when the node re-creates its
	// discovery row, but it links to the old row.
	oldRow := discoveredDeviceID(t, db, orgID, "mac:nb-recreated")
	var recreated int64
	require.NoError(t, db.QueryRow(`INSERT INTO device (device_identifier, mac_address, serial_number, org_id, discovered_device_id)
		VALUES ('mac:nb-recreated', 'aa:bb:cc:00:fe:02', 'sn-nb-recreated', $1, $2) RETURNING id`, orgID, oldRow).Scan(&recreated))
	bindDeviceToNode(t, db, orgID, nodeA, recreated)
	setPairingStatus(t, db, recreated, "PAIRED")
	_, err = db.Exec(`UPDATE discovered_device SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1`, oldRow)
	require.NoError(t, err)
	upsertNodeDiscovered(t, pairing, orgID, nodeA, "mac:nb-recreated")
	require.NotEqual(t, oldRow, discoveredDeviceID(t, db, orgID, "mac:nb-recreated"))
	// upsertNodeDiscovered reports containers. The managed miner is a rig.
	_, err = db.Exec(`UPDATE discovered_device SET device_class = 1 WHERE id = $1`, discoveredDeviceID(t, db, orgID, "mac:nb-miner"))
	require.NoError(t, err)
	password := "update-token-1"
	credentials := &pairingpb.Credentials{Password: &password}

	explicit, err := pairing.ResolvePairTargets(ctx, nodeA, orgID, ids, false, credentials)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"mac:nb-paired", "mac:nb-default", "mac:nb-authneeded", "mac:nb-fresh"}, targetIdentifiers(explicit))
	otherNode, err := pairing.ResolvePairTargets(ctx, nodeB, orgID, ids, false, credentials)
	require.NoError(t, err)
	assert.Empty(t, otherNode, "a node does not reach the devices that another node discovered or manages")

	// The selections and the listing that existed before stay the same.
	unmanaged := []string{"mac:nb-authneeded", "mac:nb-fresh"}
	for _, creds := range []*pairingpb.Credentials{nil, {Password: new(string)}} {
		withoutToken, err := pairing.ResolvePairTargets(ctx, nodeA, orgID, ids, false, creds)
		require.NoError(t, err)
		assert.ElementsMatch(t, unmanaged, targetIdentifiers(withoutToken), "no new credential for a healthy container")
	}
	pairAll, err := pairing.ResolvePairTargets(ctx, nodeA, orgID, nil, true, credentials)
	require.NoError(t, err)
	assert.ElementsMatch(t, unmanaged, targetIdentifiers(pairAll))
	pairAllWithoutCredentials, err := pairing.ResolvePairTargets(ctx, nodeA, orgID, nil, true, nil)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"mac:nb-fresh"}, targetIdentifiers(pairAllWithoutCredentials))
	filter := &minercommandv1.DeviceFilter{PairingStatus: []fleetmanagementv1.PairingStatus{
		fleetmanagementv1.PairingStatus_PAIRING_STATUS_UNPAIRED,
		fleetmanagementv1.PairingStatus_PAIRING_STATUS_AUTHENTICATION_NEEDED,
	}}
	byFilter, _, err := pairing.ResolvePairTargetsByFilterPage(ctx, nodeA, orgID, filter, credentials, nil)
	require.NoError(t, err)
	assert.ElementsMatch(t, unmanaged, targetIdentifiers(byFilter))
	candidates, err := pairing.ListDiscoveredPairCandidateIDs(ctx, orgID, filter, credentials)
	require.NoError(t, err)
	assert.Subset(t, candidates, unmanaged)
	listed, _, err := pairing.ListDiscoveredDevicesForFleetNode(ctx, orgID, &nodeA, nil, nil)
	require.NoError(t, err)
	assert.ElementsMatch(t, unmanaged, discoveredIdentifiers(listed))
	listedInOrg, _, err := pairing.ListDiscoveredDevicesForFleetNode(ctx, orgID, nil, nil, nil)
	require.NoError(t, err)
	for _, managed := range []string{"mac:nb-paired", "mac:nb-default", "mac:nb-cloud", "mac:nb-other-node", "mac:nb-recreated", "mac:nb-multi", "mac:nb-miner"} {
		assert.NotContains(t, candidates, managed)
		assert.NotContains(t, discoveredIdentifiers(listedInOrg), managed)
	}
}

// A re-authentication of a device that the node manages keeps the device, its
// endpoints, its node binding and its pairing state, and replaces only its
// credential. When the device refuses the new credential, or the node cannot
// reach it, nothing changes and the operator sees a failure. A report with no
// credential (AUTH_NEEDED) also changes nothing, as on the direct path.
func TestReauthenticationKeepsAManagedDeviceAndReplacesOnlyItsCredential(t *testing.T) {
	ctx := t.Context()
	db, orgID, pairing, enrollment := setupPairingTest(t)
	node := createFleetNode(t, enrollment, orgID, "node-reauth-persist")
	const identifier = "mac:nb-reauth"
	upsertNodeDiscovered(t, pairing, orgID, node, identifier)
	ddID := discoveredDeviceID(t, db, orgID, identifier)
	var deviceID int64
	require.NoError(t, db.QueryRow(`INSERT INTO device (device_identifier, mac_address, serial_number, org_id, discovered_device_id)
		VALUES ($1, 'aa:bb:cc:00:fd:01', 'sn-nb-reauth', $2, $3) RETURNING id`, identifier, orgID, ddID).Scan(&deviceID))
	bindDeviceToNode(t, db, orgID, node, deviceID)
	setPairingStatus(t, db, deviceID, "PAIRED")
	upsertMinerCredentialsForDevice(t, db, deviceID, "b2xkLXVzZXI=", "b2xkLXBhc3M=")
	type snapshot struct {
		deviceIDs, nodes, endpoints, owner string
	}
	state := func() snapshot {
		t.Helper()
		var s snapshot
		require.NoError(t, db.QueryRow(`SELECT
			(SELECT string_agg(id::text, ',') FROM device WHERE org_id=$1 AND discovered_device_id=$2 AND deleted_at IS NULL),
			(SELECT string_agg(fleet_node_id::text, ',') FROM fleet_node_device WHERE device_id=$3),
			(SELECT endpoints::text FROM discovered_device WHERE id=$2),
			(SELECT discovered_by_fleet_node_id::text FROM discovered_device WHERE id=$2)`,
			orgID, ddID, deviceID).Scan(&s.deviceIDs, &s.nodes, &s.endpoints, &s.owner))
		return s
	}
	before := state()
	assignedBy := int64(1)
	persist := func(result *gatewaypb.FleetNodePairResult) string {
		t.Helper()
		status, err := pairing.PersistFleetNodePairResult(ctx, pairPersistMeta(t, db, node, orgID, &assignedBy, identifier), result)
		require.NoError(t, err)
		return status
	}

	accepted := pairResult(identifier, gatewaypb.PairOutcome_PAIR_OUTCOME_PAIRED)
	accepted.EncryptedCredentials = &gatewaypb.EncryptedCredentials{Username: []byte("sealed-empty-username"), Password: []byte("sealed-update-token")}
	require.Equal(t, fleetnodepairing.StatusPaired, persist(accepted))
	assert.Equal(t, before, state(), "the device, its node binding and its endpoints do not change")
	assert.Equal(t, "PAIRED", devicePairingStatus(t, db, orgID, identifier))
	username, password := fleetNodeEncryptedCredentials(t, db, orgID, identifier)
	assert.Equal(t, []byte("sealed-empty-username"), username)
	assert.Equal(t, []byte("sealed-update-token"), password)

	refused := pairResult(identifier, gatewaypb.PairOutcome_PAIR_OUTCOME_AUTH_FAILED)
	refused.EncryptedCredentials = nil
	unreachable := pairResult(identifier, gatewaypb.PairOutcome_PAIR_OUTCOME_ERROR)
	for _, result := range []*gatewaypb.FleetNodePairResult{refused, unreachable} {
		require.Equal(t, fleetnodepairing.StatusFailed, persist(result), result.GetOutcome().String())
		assert.Equal(t, before, state(), result.GetOutcome().String())
		assert.Equal(t, "PAIRED", devicePairingStatus(t, db, orgID, identifier), result.GetOutcome().String())
		username, password = fleetNodeEncryptedCredentials(t, db, orgID, identifier)
		assert.Equal(t, []byte("sealed-update-token"), password, "%s keeps the stored credential", result.GetOutcome())
		assert.Equal(t, []byte("sealed-empty-username"), username, result.GetOutcome().String())
	}
	require.Equal(t, fleetnodepairing.StatusPaired, persist(pairResult(identifier, gatewaypb.PairOutcome_PAIR_OUTCOME_AUTH_NEEDED)))
	assert.Equal(t, before, state())
	_, password = fleetNodeEncryptedCredentials(t, db, orgID, identifier)
	assert.Equal(t, []byte("sealed-update-token"), password)
}

// A store call with IncludeNodeBound but with no node or no identifiers adds
// nothing: only an explicit selection for one node reaches a managed container.
func TestIncludeNodeBoundNeedsANodeAndIdentifiers(t *testing.T) {
	ctx := t.Context()
	db, orgID, pairing, enrollment := setupPairingTest(t)
	store := sqlstores.NewSQLFleetNodePairingStore(db)
	node := createFleetNode(t, enrollment, orgID, "node-reauth-scope")
	upsertNodeDiscovered(t, pairing, orgID, node, "mac:nb-scope")
	device := deviceForDiscovered(t, db, orgID, "mac:nb-scope")
	bindDeviceToNode(t, db, orgID, node, device)
	setPairingStatus(t, db, device, "PAIRED")

	withoutNode, err := store.ListFleetNodeDiscoveredDevices(ctx, orgID, nil, fleetnodepairing.FleetNodeDiscoveredDeviceFilter{
		Identifiers: []string{"mac:nb-scope"}, IncludeNodeBound: true,
	})
	require.NoError(t, err)
	withoutIdentifiers, err := store.ListFleetNodeDiscoveredDevices(ctx, orgID, &node, fleetnodepairing.FleetNodeDiscoveredDeviceFilter{IncludeNodeBound: true})
	require.NoError(t, err)
	explicit, err := store.ListFleetNodeDiscoveredDevices(ctx, orgID, &node, fleetnodepairing.FleetNodeDiscoveredDeviceFilter{
		Identifiers: []string{"mac:nb-scope"}, IncludeNodeBound: true,
	})
	require.NoError(t, err)

	assert.Empty(t, withoutNode)
	assert.Empty(t, withoutIdentifiers)
	require.Len(t, explicit, 1)
	assert.Equal(t, "PAIRED", explicit[0].PairingStatus)
}
