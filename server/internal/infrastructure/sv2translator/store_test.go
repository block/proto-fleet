package sv2translator

import (
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/testutil/dbtest"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSQLRouteStoreConcurrentGetOrCreateAndQuarantine(t *testing.T) {
	conn := dbtest.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(conn)

	orgA, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: uuid.NewString(), Name: "SV2 Org A"})
	require.NoError(t, err)
	orgB, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: uuid.NewString(), Name: "SV2 Org B"})
	require.NoError(t, err)

	store := NewSQLRouteStore(conn)
	const upstreamA = "stratum2+tcp://pool-a.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const upstreamB = "stratum2+tcp://pool-b.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const upstreamC = "stratum2+tcp://pool-c.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"

	// Concurrently allocate two distinct routes across 8 goroutines.
	const workers = 8
	results := make([]Route, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			url := upstreamA
			if idx%2 == 1 {
				url = upstreamB
			}
			results[idx], errs[idx] = store.GetOrCreate(ctx, orgA, url, "alice")
		}(i)
	}
	close(start)
	wg.Wait()

	var portA, portB int32
	for i := range workers {
		require.NoError(t, errs[i])
		if i%2 == 0 {
			if portA == 0 {
				portA = results[i].ListenPort
			}
			assert.Equal(t, portA, results[i].ListenPort)
		} else {
			if portB == 0 {
				portB = results[i].ListenPort
			}
			assert.Equal(t, portB, results[i].ListenPort)
		}
	}
	assert.NotEqual(t, portA, portB)
	assert.GreaterOrEqual(t, portA, int32(34000))
	assert.GreaterOrEqual(t, portB, int32(34000))

	// Tombstone idle routes without deleting them yet (quarantine window still active).
	now := time.Now()
	require.NoError(t, store.PruneIdle(ctx, now.Add(time.Minute), now.Add(-time.Hour)))

	// A new route for a different org must NOT hijack the quarantined portA or portB.
	routeC, err := store.GetOrCreate(ctx, orgB, upstreamC, "bob")
	require.NoError(t, err)
	assert.NotEqual(t, portA, routeC.ListenPort)
	assert.NotEqual(t, portB, routeC.ListenPort)
	assert.Greater(t, routeC.ListenPort, max(portA, portB))

	// Re-requesting the original (orgA, upstreamA, alice) revives its own tombstoned port.
	revivedA, err := store.GetOrCreate(ctx, orgA, upstreamA, "alice")
	require.NoError(t, err)
	assert.Equal(t, portA, revivedA.ListenPort)

	// Once quarantine expires, idle tombstones are deleted.
	require.NoError(t, store.PruneIdle(ctx, now.Add(time.Minute), now.Add(time.Hour)))
	_, ok, err := store.Get(ctx, orgA, upstreamB, "alice")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestSQLRouteStoreActiveRouteViewLifecycle(t *testing.T) {
	conn := dbtest.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(conn)

	orgID, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: uuid.NewString(), Name: "SV2 Lifecycle Org"})
	require.NoError(t, err)
	userID, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		UserID:       uuid.NewString(),
		Username:     "sv2-op",
		PasswordHash: "hash",
		CreatedAt:    time.Now(),
	})
	require.NoError(t, err)
	deviceID := insertTestDevice(t, conn, orgID)

	store := NewSQLRouteStore(conn)
	const sv2URL = "stratum2+tcp://v2.pool.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const sv1URL = "stratum+tcp://v1.pool.example.com:3333"

	sv2Route, err := store.GetOrCreate(ctx, orgID, sv2URL, "alice")
	require.NoError(t, err)

	sv2CfgID, sv2RevID := insertTestPoolRevision(t, conn, orgID, "SV2 Pool", sv2URL, "alice")
	sv1CfgID, sv1RevID := insertTestPoolRevision(t, conn, orgID, "SV1 Pool", sv1URL, "alice")

	// 1. Pending bridged target keeps route active.
	op1 := insertTestOperation(t, conn, orgID, userID, sv2CfgID, sv2RevID, "apply")
	upsertTestAssignment(t, conn, orgID, deviceID, sv2CfgID, sv2RevID, op1, 1, false)
	insertTestOpTarget(t, conn, orgID, op1, deviceID, 1, "pending", true)

	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)
	assert.Equal(t, sv2Route.ListenPort, active[0].ListenPort)

	// PruneIdle must never delete or tombstone an active route.
	future := time.Now().Add(24 * time.Hour)
	require.NoError(t, store.PruneIdle(ctx, future, future))
	_, ok, err := store.Get(ctx, orgID, sv2URL, "alice")
	require.NoError(t, err)
	require.True(t, ok)

	// 2. Mark bridged apply verified -> still active.
	updateTestOpTargetState(t, conn, op1, deviceID, "verified")
	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)

	// 3. Re-apply to SV1 ends failed -> previous bridged route stays active.
	op2 := insertTestOperation(t, conn, orgID, userID, sv1CfgID, sv1RevID, "apply")
	upsertTestAssignment(t, conn, orgID, deviceID, sv1CfgID, sv1RevID, op2, 2, false)
	insertTestOpTarget(t, conn, orgID, op2, deviceID, 2, "failed", false)

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)
	assert.Equal(t, sv2Route.ListenPort, active[0].ListenPort)

	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       deviceID,
	})
	require.NoError(t, err)
	assert.True(t, bridged)

	// 4. Re-apply to SV1 ends different -> previous bridged route still stays active.
	updateTestOpTargetState(t, conn, op2, deviceID, "different")
	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)

	// 5. Completed clear supersedes prior bridged apply; a subsequent failed SV1 apply
	// must NOT keep the old bridged route pinned.
	opClear := insertTestOperation(t, conn, orgID, userID, sv1CfgID, sv1RevID, "clear")
	upsertTestAssignment(t, conn, orgID, deviceID, sv1CfgID, sv1RevID, opClear, 3, true)
	insertTestOpTarget(t, conn, orgID, opClear, deviceID, 3, "completed", false)

	op4 := insertTestOperation(t, conn, orgID, userID, sv1CfgID, sv1RevID, "apply")
	upsertTestAssignment(t, conn, orgID, deviceID, sv1CfgID, sv1RevID, op4, 4, false)
	insertTestOpTarget(t, conn, orgID, op4, deviceID, 4, "failed", false)

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)

	bridged, err = q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       deviceID,
	})
	require.NoError(t, err)
	assert.False(t, bridged)
}

func insertTestDevice(t *testing.T, conn *sql.DB, orgID int64) int64 {
	t.Helper()
	devIdent := uuid.NewString()
	var discoveredID int64
	require.NoError(t, conn.QueryRowContext(t.Context(), `
		INSERT INTO discovered_device (org_id, device_identifier, ip_address, port, url_scheme, driver_name, is_active)
		VALUES ($1, $2, '192.168.10.20', '80', 'http', 'antminer', true)
		RETURNING id
	`, orgID, devIdent).Scan(&discoveredID))
	var id int64
	require.NoError(t, conn.QueryRowContext(t.Context(), `
		INSERT INTO device (org_id, device_identifier, mac_address, discovered_device_id)
		VALUES ($1, $2, 'aa:bb:cc:dd:ee:01', $3)
		RETURNING id
	`, orgID, devIdent, discoveredID).Scan(&id))
	return id
}

func insertTestPoolRevision(t *testing.T, conn *sql.DB, orgID int64, name, poolURL, username string) (string, string) {
	t.Helper()
	cfgID := uuid.NewString()
	revID := uuid.NewString()
	slots, err := json.Marshal([]map[string]any{{
		"id":                  "slot-1",
		"url":                 poolURL,
		"username":            username,
		"worker_template":     "{miner_name}",
		"has_password":        false,
		"password_ciphertext": "enc",
	}})
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), `
		INSERT INTO pool_configuration (organization_id, configuration_id, name, version, current_revision_id)
		VALUES ($1, $2, $3, 1, NULL)
	`, orgID, cfgID, name)
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), `
		INSERT INTO pool_configuration_revision (organization_id, configuration_id, revision_id, number, slots)
		VALUES ($1, $2, $3, 1, $4::jsonb)
	`, orgID, cfgID, revID, string(slots))
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), `
		UPDATE pool_configuration SET current_revision_id = $3
		WHERE organization_id = $1 AND configuration_id = $2
	`, orgID, cfgID, revID)
	require.NoError(t, err)
	return cfgID, revID
}

func insertTestOperation(t *testing.T, conn *sql.DB, orgID, userID int64, cfgID, revID, kind string) string {
	t.Helper()
	opID := uuid.NewString()
	_, err := conn.ExecContext(t.Context(), `
		INSERT INTO pool_configuration_operation (operation_id, organization_id, configuration_id, revision_id, actor_id, kind)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, opID, orgID, cfgID, revID, userID, kind)
	require.NoError(t, err)
	return opID
}

func upsertTestAssignment(t *testing.T, conn *sql.DB, orgID, deviceID int64, cfgID, revID, opID string, version int64, retired bool) {
	t.Helper()
	var retiredAt any
	if retired {
		retiredAt = time.Now()
	}
	_, err := conn.ExecContext(t.Context(), `
		INSERT INTO pool_configuration_assignment (organization_id, target_kind, target_id, device_id, configuration_id, revision_id, operation_id, version, retired_at)
		VALUES ($1, 'device', $2, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (organization_id, target_kind, target_id) DO UPDATE
		SET configuration_id = EXCLUDED.configuration_id,
		    revision_id = EXCLUDED.revision_id,
		    operation_id = EXCLUDED.operation_id,
		    version = EXCLUDED.version,
		    retired_at = EXCLUDED.retired_at
	`, orgID, deviceID, cfgID, revID, opID, version, retiredAt)
	require.NoError(t, err)
}

func insertTestOpTarget(t *testing.T, conn *sql.DB, orgID int64, opID string, deviceID, version int64, state string, sv2Bridge bool) {
	t.Helper()
	binding, err := json.Marshal(map[string]any{"Version": 1, "sv2_bridge": sv2Bridge})
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), `
		INSERT INTO pool_configuration_operation_target (organization_id, operation_id, target_kind, target_id, assignment_version, state, reviewed_binding)
		VALUES ($1, $2, 'device', $3, $4, $5, $6)
	`, orgID, opID, deviceID, version, state, string(binding))
	require.NoError(t, err)
}

func updateTestOpTargetState(t *testing.T, conn *sql.DB, opID string, deviceID int64, state string) {
	t.Helper()
	_, err := conn.ExecContext(t.Context(), `
		UPDATE pool_configuration_operation_target
		SET state = $3, updated_at = clock_timestamp()
		WHERE operation_id = $1 AND target_kind = 'device' AND target_id = $2
	`, opID, deviceID, state)
	require.NoError(t, err)
}
