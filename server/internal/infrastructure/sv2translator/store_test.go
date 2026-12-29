package sv2translator

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/testutil"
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
	assert.GreaterOrEqual(t, portA, int32(24000))
	assert.GreaterOrEqual(t, portB, int32(24000))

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
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	target := poolconfigurations.AssignmentTarget{
		Kind:     poolconfigurations.TargetDevice,
		ID:       device.DatabaseID,
		DeviceID: device.DatabaseID,
	}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	const sv2URL = "stratum2+tcp://v2.lifecycle.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const sv2User = "alice"
	const sv1URL = "stratum+tcp://v1.lifecycle.example.com:3333"

	store := NewSQLRouteStore(conn)
	sv2Route, err := store.GetOrCreate(ctx, orgID, sv2URL, sv2User)
	require.NoError(t, err)

	sv2Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2URL, Username: sv2User}},
		})
	})
	require.NoError(t, err)

	sv1Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV1 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv1URL, Username: "bob"}},
		})
	})
	require.NoError(t, err)

	bridgedBinding := `{"sv2_bridge":true}`
	sv1Binding := `{"sv2_bridge":false}`

	assign := func(cfg poolconfigurations.Configuration, expectedVersion int64, binding string) poolconfigurations.Operation {
		t.Helper()
		op, assignErr := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
			return repo.Assign(ctx, q, scope, userID, cfg.ID, cfg.RevisionID, []poolconfigurations.AssignmentChange{{
				Target:          target,
				ExpectedVersion: expectedVersion,
				ReviewedBinding: binding,
			}})
		})
		require.NoError(t, assignErr)
		return op
	}
	claim := func(opID string) int32 {
		t.Helper()
		attempt, claimErr := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
			return repo.ClaimTarget(ctx, q, scope, opID, target)
		})
		require.NoError(t, claimErr)
		return attempt
	}
	finish := func(opID string, attempt int32, state, code string) {
		t.Helper()
		require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
			return repo.FinishTarget(ctx, q, scope, opID, target, attempt, state, code)
		}))
	}

	// 1. Pending bridged target keeps the route active and safe from pruning.
	op1 := assign(sv2Cfg, 0, bridgedBinding)

	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)
	assert.Equal(t, sv2Route.ListenPort, active[0].ListenPort)

	require.NoError(t, store.PruneIdle(ctx, time.Now().Add(time.Minute), time.Now().Add(time.Hour)))
	_, ok, err := store.Get(ctx, orgID, sv2URL, sv2User)
	require.NoError(t, err)
	assert.True(t, ok, "active pending route must not be pruned")

	// 2. Bridged apply finishes as applied_unverified (write succeeded, readback unavailable).
	attempt1 := claim(op1.ID)
	finish(op1.ID, attempt1, "applied_unverified", "readback_unavailable")

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)

	// 3. Re-assigning to SV1 calls SupersedePoolConfigurationTarget, overwriting
	// op1's state from applied_unverified -> superseded while op2 is pending.
	// Both pending/applying replacement work AND superseded applied_unverified
	// history must keep the previous bridged route alive.
	op2 := assign(sv1Cfg, 1, sv1Binding)

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "previous bridged route must stay active while replacement SV1 apply is pending")
	assert.Equal(t, sv2Route.ListenPort, active[0].ListenPort)

	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.True(t, bridged, "superseded applied_unverified bridged write must remain visible")

	// 4. Replacement SV1 apply is applying -> previous bridged route still stays active.
	attempt2 := claim(op2.ID)
	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "previous bridged route must stay active while replacement SV1 apply is applying")

	// 5. Replacement SV1 apply ends failed -> previous bridged route stays active.
	finish(op2.ID, attempt2, "failed", "write_failed")
	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)

	// 6. Retry SV1 apply and end different -> previous bridged route stays active.
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.RetryTarget(ctx, q, scope, op2.ID, target)
	}))
	attempt2Retry := claim(op2.ID)
	finish(op2.ID, attempt2Retry, "different", "settings_differ")
	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)

	// 7. Completed clear via sqlc removal queries supersedes prior bridged apply;
	// a subsequent failed SV1 apply must NOT keep the old bridged route pinned.
	completeTestClear(t, conn, repo, scope, userID, sv1Cfg, target, 2, sv1Binding)

	op4 := assign(sv1Cfg, 3, sv1Binding)
	attempt4 := claim(op4.ID)
	finish(op4.ID, attempt4, "failed", "write_failed")

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)

	bridged, err = q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.False(t, bridged)
}

func TestSQLRouteStoreActiveRouteRetainsAcrossMiningGroupActivation(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID

	// Create a CT1 container device (device_class = 2) via sqlc.
	containerIdent := uuid.NewString()
	discoveredID, err := q.UpsertDiscoveredDevice(ctx, sqlc.UpsertDiscoveredDeviceParams{
		OrgID:            orgID,
		DeviceIdentifier: containerIdent,
		Model:            sql.NullString{String: "CT1", Valid: true},
		Manufacturer:     sql.NullString{String: "Proto", Valid: true},
		IpAddress:        "127.0.9.10",
		Port:             "8080",
		UrlScheme:        "https",
		IsActive:         true,
		DriverName:       "proto",
		DeviceClass:      2,
	})
	require.NoError(t, err)
	containerID, err := q.InsertDevice(ctx, sqlc.InsertDeviceParams{
		OrgID:              orgID,
		DiscoveredDeviceID: discoveredID,
		DeviceIdentifier:   containerIdent,
		MacAddress:         "00-1A-2B-3C-4D-99",
	})
	require.NoError(t, err)
	container := testutil.DeviceIdentification{DatabaseID: containerID, ID: containerIdent}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	const sv2URL = "stratum2+tcp://v2.ct1.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const sv2User = "ct1-alice"

	store := NewSQLRouteStore(conn)
	sv2Route, err := store.GetOrCreate(ctx, orgID, sv2URL, sv2User)
	require.NoError(t, err)

	sv2Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "CT1 SV2 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2URL, Username: sv2User}},
		})
	})
	require.NoError(t, err)

	// Reconcile one container inventory, tank, module, hashboard, and installation via sqlc.
	observedAt := time.Now().UTC().Truncate(time.Microsecond)
	_, err = q.AdvanceContainerInventory(ctx, sqlc.AdvanceContainerInventoryParams{
		DeviceIdentifier: container.ID,
		ObservedAt:       observedAt,
	})
	require.NoError(t, err)
	require.NoError(t, q.ReconcileContainerTanks(ctx, sqlc.ReconcileContainerTanksParams{
		DeviceID:   container.DatabaseID,
		ObservedAt: observedAt,
		Tanks:      json.RawMessage(`[{"position":1}]`),
	}))
	require.NoError(t, q.ReconcileContainerModules(ctx, sqlc.ReconcileContainerModulesParams{
		DeviceID:   container.DatabaseID,
		ObservedAt: observedAt,
		Modules:    json.RawMessage(`[{"tank_position":1,"position":1,"reported_id":"mod-1","identity_confirmed":true,"state":"active","observed_at":"` + observedAt.Format(time.RFC3339Nano) + `"}]`),
	}))
	modules, err := q.ListHashboardModules(ctx, container.DatabaseID)
	require.NoError(t, err)
	require.Len(t, modules, 1)

	boards, err := q.EnsureHashboards(ctx, sqlc.EnsureHashboardsParams{
		OrgID:      orgID,
		ObservedAt: observedAt,
		Boards:     json.RawMessage(`[{"mac_address":"aa:bb:cc:dd:ee:11","serial":"HB-001"}]`),
	})
	require.NoError(t, err)
	require.Len(t, boards, 1)

	installPayload, err := json.Marshal([]map[string]any{{
		"board_id":  boards[0].ID,
		"module_id": modules[0].ID,
		"position":  1,
		"metadata":  map[string]any{"macAddress": "aa:bb:cc:dd:ee:11"},
	}})
	require.NoError(t, err)
	require.NoError(t, q.UpsertHashboardInstallations(ctx, sqlc.UpsertHashboardInstallationsParams{
		ObservedAt: observedAt,
		Boards:     installPayload,
	}))
	installs, err := q.GetHashboardInstallations(ctx, sqlc.GetHashboardInstallationsParams{
		OrgID:    orgID,
		DeviceID: container.DatabaseID,
		BoardIds: []int64{boards[0].ID},
	})
	require.NoError(t, err)
	require.Len(t, installs, 1)
	installationID := installs[0].ID

	// 1. Apply bridged whole-container assignment and verify it.
	deviceTarget := poolconfigurations.AssignmentTarget{
		Kind:     poolconfigurations.TargetDevice,
		ID:       container.DatabaseID,
		DeviceID: container.DatabaseID,
	}
	op, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          deviceTarget,
			ExpectedVersion: 0,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	attempt, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, op.ID, deviceTarget)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, op.ID, deviceTarget, attempt, "verified", "")
	}))

	// 2. Simulate mining-group activation handoff: retire the whole-device
	// assignment and adopt the hashboard assignment + board intent without
	// rewriting the container's Default pools.
	snapshotID := uuid.NewString()
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		rev, revErr := q.GetPoolConfigurationRevision(ctx, sqlc.GetPoolConfigurationRevisionParams{
			OrganizationID:  orgID,
			ConfigurationID: sv2Cfg.ID,
			RevisionID:      sv2Cfg.RevisionID,
		})
		if revErr != nil {
			return revErr
		}
		if err := q.CreatePoolGroupSnapshot(ctx, sqlc.CreatePoolGroupSnapshotParams{
			SnapshotID:      snapshotID,
			OrganizationID:  orgID,
			DeviceID:        container.DatabaseID,
			ConfigurationID: sv2Cfg.ID,
			RevisionID:      sv2Cfg.RevisionID,
			Slots:           rev.Slots,
		}); err != nil {
			return err
		}
		if err := repo.RetireAssignment(ctx, q, scope, deviceTarget, 1); err != nil {
			return err
		}
		if _, err := q.AdoptPoolConfigurationAssignment(ctx, sqlc.AdoptPoolConfigurationAssignmentParams{
			OrganizationID:  orgID,
			TargetKind:      poolconfigurations.TargetInstallation,
			TargetID:        installationID,
			DeviceID:        container.DatabaseID,
			ConfigurationID: sv2Cfg.ID,
			RevisionID:      sv2Cfg.RevisionID,
		}); err != nil {
			return err
		}
		return q.AdoptPoolGroupIntent(ctx, sqlc.AdoptPoolGroupIntentParams{
			OrganizationID:  orgID,
			InstallationID:  installationID,
			GroupSnapshotID: snapshotID,
		})
	}))

	// The inherited bridged route MUST stay active after device retirement.
	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "bridged route must stay active while adopted board intent exists")
	assert.Equal(t, sv2Route.ListenPort, active[0].ListenPort)

	require.NoError(t, store.PruneIdle(ctx, time.Now().Add(time.Minute), time.Now().Add(time.Hour)))
	_, ok, err := store.Get(ctx, orgID, sv2URL, sv2User)
	require.NoError(t, err)
	assert.True(t, ok, "route retained by adopted board intent must not be pruned")

	// 3. Ownership retirement without a pool clear or replacement must keep the
	// applied bridge active until a new owner replaces or clears the pools.
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.RetireAssignment(ctx, q, scope, poolconfigurations.AssignmentTarget{
			Kind:     poolconfigurations.TargetInstallation,
			ID:       installationID,
			DeviceID: container.DatabaseID,
		}, 1)
	}))

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "applied bridge must remain active after ownership retirement without pool change")
	assert.Equal(t, sv2Route.ListenPort, active[0].ListenPort)

	// 4. Replacing the container's pools with a verified SV1 config releases the bridge.
	sv1Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "CT1 SV1 Replacement",
			Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://v1.ct1.example.com:3333", Username: "bob"}},
		})
	})
	require.NoError(t, err)
	opSV1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          deviceTarget,
			ExpectedVersion: 2,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)
	attSV1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, opSV1.ID, deviceTarget)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, opSV1.ID, deviceTarget, attSV1, "verified", "")
	}))

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)
}

func TestSQLRouteStoreBridgedDifferentWriteSurvivesSupersession(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	target := poolconfigurations.AssignmentTarget{
		Kind:     poolconfigurations.TargetDevice,
		ID:       device.DatabaseID,
		DeviceID: device.DatabaseID,
	}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	const sv2URL = "stratum2+tcp://v2.diff.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const sv2User = "diff-alice"
	const sv1URL = "stratum+tcp://v1.diff.example.com:3333"

	store := NewSQLRouteStore(conn)
	sv2Route, err := store.GetOrCreate(ctx, orgID, sv2URL, sv2User)
	require.NoError(t, err)

	sv2Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 Diff Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2URL, Username: sv2User}},
		})
	})
	require.NoError(t, err)
	sv1Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV1 Replacement",
			Slots: []poolconfigurations.SlotOptions{{URL: sv1URL, Username: "bob"}},
		})
	})
	require.NoError(t, err)

	// 1. First bridged write succeeds on hardware, but backup slot differs -> state = 'different'.
	op1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 0,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	attempt1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, op1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, op1.ID, target, attempt1, "different", "settings_differ")
	}))

	// 2. Non-bridged replacement supersedes op1 (different -> superseded) while pending.
	_, err = db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)

	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "superseded bridged write with readback diff must keep primary bridge active")
	assert.Equal(t, sv2Route.ListenPort, active[0].ListenPort)

	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.True(t, bridged)
}

func TestSQLRouteStoreRetainsPriorBridgeWhenReplacementBridgeDiffers(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	target := poolconfigurations.AssignmentTarget{
		Kind:     poolconfigurations.TargetDevice,
		ID:       device.DatabaseID,
		DeviceID: device.DatabaseID,
	}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	const bridgeAURL = "stratum2+tcp://v2-a.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const bridgeBURL = "stratum2+tcp://v2-b.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const sv1URL = "stratum+tcp://v1.final.example.com:3333"

	store := NewSQLRouteStore(conn)
	routeA, err := store.GetOrCreate(ctx, orgID, bridgeAURL, "alice-a")
	require.NoError(t, err)
	routeB, err := store.GetOrCreate(ctx, orgID, bridgeBURL, "alice-b")
	require.NoError(t, err)

	cfgA, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "Bridge A",
			Slots: []poolconfigurations.SlotOptions{{URL: bridgeAURL, Username: "alice-a"}},
		})
	})
	require.NoError(t, err)
	cfgB, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "Bridge B",
			Slots: []poolconfigurations.SlotOptions{{URL: bridgeBURL, Username: "alice-b"}},
		})
	})
	require.NoError(t, err)
	cfgSV1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV1 Final",
			Slots: []poolconfigurations.SlotOptions{{URL: sv1URL, Username: "bob"}},
		})
	})
	require.NoError(t, err)

	// 1. Bridge A applied and verified.
	opA, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, cfgA.ID, cfgA.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 0,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	attA, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, opA.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, opA.ID, target, attA, "verified", "")
	}))

	// 2. Replacing Bridge A with Bridge B ends 'different' (miner may still be on Bridge A).
	opB, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, cfgB.ID, cfgB.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	attB, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, opB.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, opB.ID, target, attB, "different", "settings_differ")
	}))

	// BOTH Bridge A and Bridge B must stay active until replacement is confirmed.
	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 2, "both prior Bridge A and unconfirmed Bridge B must remain active")
	ports := []int32{active[0].ListenPort, active[1].ListenPort}
	assert.ElementsMatch(t, []int32{routeA.ListenPort, routeB.ListenPort}, ports)

	// 3. Confirmed SV1 replacement releases both Bridge A and Bridge B.
	opSV1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, cfgSV1.ID, cfgSV1.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 2,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)
	attSV1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, opSV1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, opSV1.ID, target, attSV1, "verified", "")
	}))

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)
}

func TestSQLRouteStoreRespectsConfiguredPortRange(t *testing.T) {
	conn := dbtest.GetTestDB(t)
	ctx := t.Context()
	q := sqlc.New(conn)

	orgID, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: uuid.NewString(), Name: "SV2 Port Range Org"})
	require.NoError(t, err)

	_, err = NewSQLRouteStoreWithPortRange(conn, 23999, 24049)
	require.Error(t, err)
	_, err = NewSQLRouteStoreWithPortRange(conn, 24050, 24049)
	require.Error(t, err)

	store, err := NewSQLRouteStoreWithPortRange(conn, 24000, 24001)
	require.NoError(t, err)

	r1, err := store.GetOrCreate(ctx, orgID, "stratum2+tcp://p1.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72", "u1")
	require.NoError(t, err)
	assert.Equal(t, int32(24000), r1.ListenPort)

	r2, err := store.GetOrCreate(ctx, orgID, "stratum2+tcp://p2.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72", "u2")
	require.NoError(t, err)
	assert.Equal(t, int32(24001), r2.ListenPort)

	// 3rd distinct route must fail cleanly instead of allocating unpublished port 24002.
	_, err = store.GetOrCreate(ctx, orgID, "stratum2+tcp://p3.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72", "u3")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "24000-24001")
}

func TestSQLRouteStoreInterruptedBridgedWriteSurvivesSupersession(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	target := poolconfigurations.AssignmentTarget{
		Kind:     poolconfigurations.TargetDevice,
		ID:       device.DatabaseID,
		DeviceID: device.DatabaseID,
	}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	const sv2URL = "stratum2+tcp://v2.interrupted.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const sv2User = "int-alice"
	const sv1URL = "stratum+tcp://v1.interrupted.example.com:3333"

	store := NewSQLRouteStore(conn)
	sv2Route, err := store.GetOrCreate(ctx, orgID, sv2URL, sv2User)
	require.NoError(t, err)

	sv2Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 Interrupted Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2URL, Username: sv2User}},
		})
	})
	require.NoError(t, err)
	sv1Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV1 Replacement Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv1URL, Username: "bob"}},
		})
	})
	require.NoError(t, err)

	// 1. Bridged write is interrupted after admission -> state = 'failed', result_code = 'interrupted'.
	op1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 0,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	att1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, op1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, op1.ID, target, att1, "failed", "interrupted")
	}))

	// 2. Non-bridged replacement supersedes op1 while pending; interrupted bridge must stay active.
	_, err = db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)

	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "interrupted bridged write must stay active across supersession")
	assert.Equal(t, sv2Route.ListenPort, active[0].ListenPort)

	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.True(t, bridged)
}

func TestSQLRouteStoreSupersededApplyingBridgedWriteRetainsRoute(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	target := poolconfigurations.AssignmentTarget{
		Kind:     poolconfigurations.TargetDevice,
		ID:       device.DatabaseID,
		DeviceID: device.DatabaseID,
	}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	const sv2URL = "stratum2+tcp://v2.applying.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const sv2User = "app-alice"
	const sv1URL = "stratum+tcp://v1.applying.example.com:3333"

	store := NewSQLRouteStore(conn)
	sv2Route, err := store.GetOrCreate(ctx, orgID, sv2URL, sv2User)
	require.NoError(t, err)

	sv2Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 Applying Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2URL, Username: sv2User}},
		})
	})
	require.NoError(t, err)
	sv1Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV1 Superseding Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv1URL, Username: "bob"}},
		})
	})
	require.NoError(t, err)

	// 1. Bridged write claims target, links a physical write attempt that
	// completes on hardware, but finish() fails so target remains 'applying'.
	op1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 0,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)

	attemptID := uuid.New()
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		if fenceErr := q.EnsureDeviceWriteFences(ctx, []int64{device.DatabaseID}); fenceErr != nil {
			return fenceErr
		}
		if createErr := q.CreateDeviceWriteAttempt(ctx, sqlc.CreateDeviceWriteAttemptParams{
			AttemptID:       attemptID,
			DeviceID:        device.DatabaseID,
			OrganizationID:  orgID,
			Epoch:           0,
			OwnerInstanceID: uuid.New(),
			OperationKind:   "mutation",
			IdentityKeys:    []string{"serial:applying-test"},
			CommandType:     "UpdateMiningPools",
		}); createErr != nil {
			return createErr
		}
		att, claimErr := repo.ClaimTarget(ctx, q, scope, op1.ID, target)
		if claimErr != nil {
			return claimErr
		}
		changed, linkErr := q.LinkPoolConfigurationAttempt(ctx, sqlc.LinkPoolConfigurationAttemptParams{
			OrganizationID: orgID,
			OperationID:    op1.ID,
			TargetKind:     target.Kind,
			TargetID:       target.ID,
			Attempt:        att,
			AttemptID:      uuid.NullUUID{UUID: attemptID, Valid: true},
		})
		if linkErr != nil {
			return linkErr
		}
		require.Equal(t, int64(1), changed)
		_, finishErr := q.FinishDeviceWriteAttempt(ctx, sqlc.FinishDeviceWriteAttemptParams{
			AttemptID:    attemptID,
			Status:       "complete",
			WriteOutcome: json.RawMessage(`{}`),
		})
		return finishErr
	}))

	// 2. Before RecoverSettledPoolConfigurationWork runs, Assign() supersedes the
	// applying bridged target directly (applying -> superseded) with a pending SV1 replacement.
	_, err = db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)

	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "superseded applying bridged write with physical attempt must retain bridge route")
	assert.Equal(t, sv2Route.ListenPort, active[0].ListenPort)

	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.True(t, bridged)
}

func TestSQLRouteStoreIgnoresEmptyAndNonJSONReviewedBindings(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	target := poolconfigurations.AssignmentTarget{
		Kind:     poolconfigurations.TargetDevice,
		ID:       device.DatabaseID,
		DeviceID: device.DatabaseID,
	}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	store := NewSQLRouteStore(conn)

	const upstream = "stratum2+tcp://opaque-binding.example.com:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	sv2Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: upstream, Username: "worker"}},
		})
	})
	require.NoError(t, err)
	_, err = store.GetOrCreate(ctx, orgID, upstream, "worker")
	require.NoError(t, err)

	// 1. Pending target with empty reviewed_binding must not fail or activate the route.
	op1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: "",
		}})
	})
	require.NoError(t, err)
	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)

	// Mark verified with empty reviewed_binding: applied_at latches, still not bridged.
	attempt1, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, op1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, op1.ID, target, attempt1, "verified", "")
	}))
	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)
	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.False(t, bridged)

	// 2. Non-JSON opaque reviewed_binding across pending and verified states.
	op2, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: "device-epoch-1",
		}})
	})
	require.NoError(t, err)
	attempt2, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, op2.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, op2.ID, target, attempt2, "verified", "")
	}))
	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)
	bridged, err = q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.False(t, bridged)
}

func TestSQLRouteStoreVerifiedObservationRetiresPriorBridge(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")

	enc, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(enc)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: device.DatabaseID, DeviceID: device.DatabaseID}
	store := NewSQLRouteStore(conn)

	const sv2Upstream = "stratum2+tcp://obs-retire.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	sv2Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2Upstream, Username: "alice"}},
		})
	})
	require.NoError(t, err)
	sv1Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "SV1 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://sv1.example.com:3333", Username: "alice"}},
		})
	})
	require.NoError(t, err)

	_, err = store.GetOrCreate(ctx, orgID, sv2Upstream, "alice")
	require.NoError(t, err)

	// 1. Apply and verify the SV2 bridged configuration (assignment_version = 1).
	op1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	attempt1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op1.ID, target, attempt1, "verified", "")
	}))

	// 1b. A CheckConfiguration verified observation on the SAME bridged assignment_version = 1
	// must NOT self-retire the active bridge route or dependency guards.
	_, err = q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{
		OrganizationID:    orgID,
		TargetKind:        poolconfigurations.TargetDevice,
		TargetID:          device.DatabaseID,
		AssignmentVersion: 1,
		State:             "verified",
		ResultCode:        "",
	})
	require.NoError(t, err)
	activeAfterSelfCheck, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, activeAfterSelfCheck, 1, "verified observation on the same bridged assignment version must keep the bridge active")
	bridgedAfterSelfCheck, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.True(t, bridgedAfterSelfCheck)
	usesAfterSelfCheck, err := q.AnyDeviceUsesSV2TranslatorBridge(ctx, sqlc.AnyDeviceUsesSV2TranslatorBridgeParams{
		OrganizationID: orgID,
		DeviceIds:      []int64{device.DatabaseID},
	})
	require.NoError(t, err)
	assert.True(t, usesAfterSelfCheck)

	// 2. Replace with SV1 (assignment_version = 2) that initially reports "different"
	// so confirmed_at remains NULL on the operation target.
	op2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)
	attempt2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op2.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op2.ID, target, attempt2, "different", "settings_differ")
	}))

	// Before CheckConfiguration verifies SV1, the prior SV2 bridge remains protected.
	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)
	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.True(t, bridged)
	usesBridge, err := q.AnyDeviceUsesSV2TranslatorBridge(ctx, sqlc.AnyDeviceUsesSV2TranslatorBridgeParams{
		OrganizationID: orgID,
		DeviceIds:      []int64{device.DatabaseID},
	})
	require.NoError(t, err)
	assert.True(t, usesBridge)

	// 3. A later CheckConfiguration saves a verified observation for assignment_version = 2.
	_, err = q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{
		OrganizationID:    orgID,
		TargetKind:        poolconfigurations.TargetDevice,
		TargetID:          device.DatabaseID,
		AssignmentVersion: 2,
		State:             "verified",
		ResultCode:        "",
	})
	require.NoError(t, err)

	// The verified observation retires the old bridge across the view and both guards.
	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)
	bridged, err = q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.False(t, bridged)
	usesBridge, err = q.AnyDeviceUsesSV2TranslatorBridge(ctx, sqlc.AnyDeviceUsesSV2TranslatorBridgeParams{
		OrganizationID: orgID,
		DeviceIds:      []int64{device.DatabaseID},
	})
	require.NoError(t, err)
	assert.False(t, usesBridge)

	// 4. Assign version 3 (direct SV1) whose write reports "different", and run a check
	// on version 3 that overwrites the single per-target row in pool_configuration_observation
	// with state = "different". Verified replacement history from version 2 must persist so
	// version 1's old bridge does not become active again or re-block unpairing.
	op3, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 2,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)
	attempt3, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op3.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op3.ID, target, attempt3, "different", "settings_differ")
	}))
	_, err = q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{
		OrganizationID:    orgID,
		TargetKind:        poolconfigurations.TargetDevice,
		TargetID:          device.DatabaseID,
		AssignmentVersion: 3,
		State:             "different",
		ResultCode:        "settings_differ",
	})
	require.NoError(t, err)

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active, "later different check on v3 must not reactivate v1 bridge after v2 was verified")
	bridged, err = q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.False(t, bridged)
	usesBridge, err = q.AnyDeviceUsesSV2TranslatorBridge(ctx, sqlc.AnyDeviceUsesSV2TranslatorBridgeParams{
		OrganizationID: orgID,
		DeviceIds:      []int64{device.DatabaseID},
	})
	require.NoError(t, err)
	assert.False(t, usesBridge)
}

func TestSQLRouteStoreFailedBridgedReapplyVerifiedByLaterCheckRetainsBridge(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")

	enc, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(enc)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: device.DatabaseID, DeviceID: device.DatabaseID}
	store := NewSQLRouteStore(conn)

	const sv2Upstream = "stratum2+tcp://reapply-check.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	p1 := "p1"
	p2 := "p2"
	sv2Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 Reapply Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2Upstream, Username: "alice", Password: &p1}},
		})
	})
	require.NoError(t, err)
	route, err := store.GetOrCreate(ctx, orgID, sv2Upstream, "alice")
	require.NoError(t, err)

	// 1. Version 1 applies and verifies the bridged route.
	op1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	att1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op1.ID, target, att1, "verified", "")
	}))

	// 2. Password-only edit creates revision 2 (same bridged endpoint, local password remains "x").
	// Its write fails before dispatch so applied_at is NULL on version 2.
	rev2Saved, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.SaveResult, error) {
		return repo.Revise(ctx, tq, scope, sv2Cfg.ID, sv2Cfg.Version, poolconfigurations.RevisionOptions{
			Name:  "SV2 Reapply Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2Upstream, Username: "alice", Password: &p2}},
		})
	})
	require.NoError(t, err)
	sv2CfgRev2 := rev2Saved.Configuration
	op2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv2CfgRev2.ID, sv2CfgRev2.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	att2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op2.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op2.ID, target, att2, "failed", "unavailable")
	}))

	// 3. A subsequent CheckConfiguration verifies version 2 against the existing local bridge.
	_, err = q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{
		OrganizationID:    orgID,
		TargetKind:        poolconfigurations.TargetDevice,
		TargetID:          device.DatabaseID,
		AssignmentVersion: 2,
		State:             "verified",
		ResultCode:        "",
	})
	require.NoError(t, err)

	// Version 2 must be recorded as an active bridged dependency before retiring version 1.
	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "verified check on failed bridged reapply must keep the bridge active")
	assert.Equal(t, route.ListenPort, active[0].ListenPort)

	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.True(t, bridged)

	usesBridge, err := q.AnyDeviceUsesSV2TranslatorBridge(ctx, sqlc.AnyDeviceUsesSV2TranslatorBridgeParams{
		OrganizationID: orgID,
		DeviceIds:      []int64{device.DatabaseID},
	})
	require.NoError(t, err)
	assert.True(t, usesBridge)
}

func TestSQLRouteStoreReplacementAppliedUnverifiedRetainsPreviousBridgeUntilVerified(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")

	enc, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(enc)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: device.DatabaseID, DeviceID: device.DatabaseID}
	store := NewSQLRouteStore(conn)

	const sv2Upstream = "stratum2+tcp://unverified-replace.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	sv2Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 Original",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2Upstream, Username: "alice"}},
		})
	})
	require.NoError(t, err)
	sv1Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "SV1 Replacement",
			Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://direct.example.com:3333", Username: "alice"}},
		})
	})
	require.NoError(t, err)
	route, err := store.GetOrCreate(ctx, orgID, sv2Upstream, "alice")
	require.NoError(t, err)

	// 1. Apply and verify bridged v1.
	op1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	att1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op1.ID, target, att1, "verified", "")
	}))

	// 2. Replacement direct SV1 apply finishes as applied_unverified (readback failed).
	op2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)
	att2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op2.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op2.ID, target, att2, "applied_unverified", "readback_unavailable")
	}))

	// Previous bridge must survive unavailable readback.
	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "previous bridge route must survive applied_unverified replacement")
	assert.Equal(t, route.ListenPort, active[0].ListenPort)

	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.True(t, bridged)

	// 3. Once readback verifies v2, the previous bridge retires.
	_, err = q.SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{
		OrganizationID:    orgID,
		TargetKind:        poolconfigurations.TargetDevice,
		TargetID:          device.DatabaseID,
		AssignmentVersion: 2,
		State:             "verified",
		ResultCode:        "",
	})
	require.NoError(t, err)

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active, "previous bridge route must retire after replacement is verified")

	bridged, err = q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.False(t, bridged)
}

func TestSQLRouteStoreAutomaticOwnershipClearRetiresBridgeWhileNoOpPairingDoesNot(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "proto")

	enc, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(enc)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: device.DatabaseID, DeviceID: device.DatabaseID}
	store := NewSQLRouteStore(conn)

	const sv2Upstream = "stratum2+tcp://auto-clear.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	sv2Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 Host Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2Upstream, Username: "host"}},
		})
	})
	require.NoError(t, err)
	route, err := store.GetOrCreate(ctx, orgID, sv2Upstream, "host")
	require.NoError(t, err)

	// 1. Apply and verify bridged assignment under host ownership.
	op1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	att1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op1.ID, target, att1, "verified", "")
	}))

	// 2. Pair the device (enqueues a pairing lifecycle transition with no default pool)
	// and complete it as a no-op ("no_default", physical_attempt_id IS NULL).
	// A no-op pairing completion must NOT retire the active bridge.
	_, err = q.UpsertDevicePairing(ctx, sqlc.UpsertDevicePairingParams{
		DeviceID:      device.DatabaseID,
		PairingStatus: sqlc.PairingStatusEnumPAIRED,
	})
	require.NoError(t, err)
	pending, err := q.ListPendingPoolLifecycleTransitions(ctx)
	require.NoError(t, err)
	var pairingTransitionID uuid.UUID
	for _, item := range pending {
		if item.DeviceID == device.DatabaseID && item.Reason == "pairing" {
			pairingTransitionID = item.TransitionID
		}
	}
	require.NotEqual(t, uuid.Nil, pairingTransitionID)
	_, err = q.FinishPoolLifecycleTransition(ctx, sqlc.FinishPoolLifecycleTransitionParams{
		TransitionID: pairingTransitionID,
		State:        "completed",
		ResultCode:   "no_default",
	})
	require.NoError(t, err)

	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "no-op pairing transition without physical attempt must not retire bridge")
	assert.Equal(t, route.ListenPort, active[0].ListenPort)

	// 3. Allocate the device to a customer hosted account with no default pool,
	// triggering an ownership pool_lifecycle_transition, and complete its physical
	// whole-device clear via FinishPoolRemoval.
	rootAccount, err := q.GetHostPoolAccount(ctx, orgID)
	require.NoError(t, err)
	account, err := q.CreateHostedAccount(ctx, sqlc.CreateHostedAccountParams{
		AccountID:      uuid.NewString(),
		OrganizationID: orgID,
		ParentID:       sql.NullInt64{Int64: rootAccount.ID, Valid: true},
		Depth:          1,
		Name:           "Customer A",
		Capabilities:   1,
	})
	require.NoError(t, err)
	require.NoError(t, repo.RetireAssignment(ctx, q, scope, target, 1))
	_, err = q.SetHostedAccountAsset(ctx, sqlc.SetHostedAccountAssetParams{
		OrganizationID: orgID,
		Kind:           5,
		AssetID:        device.DatabaseID,
		DeviceID:       device.DatabaseID,
		MinerID:        sql.NullInt64{Int64: device.DatabaseID, Valid: true},
		ClientID:       sql.NullInt64{Int64: account.ID, Valid: true},
	})
	require.NoError(t, err)

	pending, err = q.ListPendingPoolLifecycleTransitions(ctx)
	require.NoError(t, err)
	var ownershipTransitionID uuid.UUID
	for _, item := range pending {
		if item.DeviceID == device.DatabaseID && item.Reason == "ownership" {
			ownershipTransitionID = item.TransitionID
		}
	}
	require.NotEqual(t, uuid.Nil, ownershipTransitionID)

	_, err = q.PreparePoolLifecycleTransition(ctx, sqlc.PreparePoolLifecycleTransitionParams{
		TransitionID:    ownershipTransitionID,
		TargetKind:      poolconfigurations.TargetDevice,
		TargetID:        device.DatabaseID,
		ReviewedBinding: `{"sv2_bridge":true}`,
	})
	require.NoError(t, err)

	writes := devicewrite.NewService(conn)
	require.NoError(t, writes.WithRecordedHostAttempt(
		devicewrite.WithPoolOperation(ctx, ownershipTransitionID),
		orgID,
		device.DatabaseID,
		0,
		commandtype.UpdateMiningPools,
		func(tq sqlc.Querier, attemptID uuid.UUID) error {
			n, acceptErr := tq.AcceptPoolRemoval(ctx, sqlc.AcceptPoolRemovalParams{
				RemovalID:         ownershipTransitionID,
				PhysicalAttemptID: uuid.NullUUID{UUID: attemptID, Valid: true},
			})
			require.EqualValues(t, 1, n)
			return acceptErr
		},
		func(runCtx context.Context) error {
			n, finishErr := q.FinishPoolRemoval(runCtx, sqlc.FinishPoolRemovalParams{
				RemovalID: ownershipTransitionID,
				State:     "completed",
			})
			require.EqualValues(t, 1, n)
			return finishErr
		},
	))

	// All three dependency checks must recognize the completed physical automatic clear.
	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)

	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.False(t, bridged)

	usesBridge, err := q.AnyDeviceUsesSV2TranslatorBridge(ctx, sqlc.AnyDeviceUsesSV2TranslatorBridgeParams{
		OrganizationID: orgID,
		DeviceIds:      []int64{device.DatabaseID},
	})
	require.NoError(t, err)
	assert.False(t, usesBridge)
}

func TestSQLRouteStoreCompletedWriteFailureRetainsBridgeWhilePreDispatchFailuresDoNot(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID

	enc, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(enc)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	store := NewSQLRouteStore(conn)

	// 1. Pre-dispatch failures (unavailable, rejected) must NOT latch applied_at on a fresh device.
	for i, preCode := range []string{"unavailable", "rejected"} {
		preDev := database.CreateDevice(orgID, "antminer")
		preTarget := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: preDev.DatabaseID, DeviceID: preDev.DatabaseID}
		preURL := fmt.Sprintf("stratum2+tcp://predispatch-%d.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72", i)
		preCfg, createErr := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
			return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
				Name:  fmt.Sprintf("PreDispatch %s", preCode),
				Slots: []poolconfigurations.SlotOptions{{URL: preURL, Username: "alice"}},
			})
		})
		require.NoError(t, createErr)
		_, routeErr := store.GetOrCreate(ctx, orgID, preURL, "alice")
		require.NoError(t, routeErr)

		opPre, assignErr := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
			return repo.Assign(ctx, tq, scope, userID, preCfg.ID, preCfg.RevisionID, []poolconfigurations.AssignmentChange{{
				Target:          preTarget,
				ReviewedBinding: `{"sv2_bridge":true}`,
			}})
		})
		require.NoError(t, assignErr)
		attPre, claimErr := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
			return repo.ClaimTarget(ctx, tq, scope, opPre.ID, preTarget)
		})
		require.NoError(t, claimErr)
		require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
			return repo.FinishTarget(ctx, tq, scope, opPre.ID, preTarget, attPre, "failed", preCode)
		}))

		bridged, checkErr := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
			OrganizationID: orgID,
			DeviceID:       preDev.DatabaseID,
		})
		require.NoError(t, checkErr)
		assert.False(t, bridged, "pre-dispatch %s must not mark device bridge-dependent", preCode)
	}
	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active, "pre-dispatch failures must not retain active routes")

	// 2. First bridged write ending failed/write_failed (DEVICE_WRITE_COMPLETED after
	// partial slot mutation) MUST latch applied_at, keep the route active across idle
	// pruning and supersession, and protect unpair/dependency queries until verified replacement.
	device := database.CreateDevice(orgID, "antminer")
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: device.DatabaseID, DeviceID: device.DatabaseID}
	const sv2URL = "stratum2+tcp://write-failed-retain.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	sv2Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "Completed Write Failure SV2 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2URL, Username: "alice"}},
		})
	})
	require.NoError(t, err)
	sv1Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "Direct SV1 Replacement",
			Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://direct-sv1.example.com:3333", Username: "alice"}},
		})
	})
	require.NoError(t, err)

	route, err := store.GetOrCreate(ctx, orgID, sv2URL, "alice")
	require.NoError(t, err)

	op1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	att1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op1.ID, target, att1, "failed", "write_failed")
	}))

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "completed write failure must retain active SV2 translator route")
	assert.Equal(t, route.ListenPort, active[0].ListenPort)

	bridged, err := q.IsDeviceLastAppliedPoolSV2Bridged(ctx, sqlc.IsDeviceLastAppliedPoolSV2BridgedParams{
		OrganizationID: orgID,
		DeviceID:       device.DatabaseID,
	})
	require.NoError(t, err)
	assert.True(t, bridged)

	usesBridge, err := q.AnyDeviceUsesSV2TranslatorBridge(ctx, sqlc.AnyDeviceUsesSV2TranslatorBridgeParams{
		OrganizationID: orgID,
		DeviceIds:      []int64{device.DatabaseID},
	})
	require.NoError(t, err)
	assert.True(t, usesBridge)

	// Pending non-bridged replacement supersedes op1, but bridge stays active until verified.
	op2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1, "superseded write_failed bridge must stay active until replacement verifies")

	att2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op2.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op2.ID, target, att2, "verified", "")
	}))

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active, "verified non-bridged replacement retires write_failed bridge")
}

func completeTestClear(
	t *testing.T,
	conn *sql.DB,
	repo *poolconfigurations.Repository,
	scope poolconfigurations.Scope,
	actorID int64,
	cfg poolconfigurations.Configuration,
	target poolconfigurations.AssignmentTarget,
	expectedVersion int64,
	binding string,
) {
	t.Helper()
	ctx := t.Context()
	reviewID := uuid.New()
	targetsJSON, err := json.Marshal([]poolconfigurations.RemovalReviewTarget{{
		Change:            poolconfigurations.AssignmentChange{Target: target, ExpectedVersion: expectedVersion},
		Binding:           binding,
		RevisionID:        cfg.RevisionID,
		VerificationState: "verified",
		ClearSupported:    true,
	}})
	require.NoError(t, err)

	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		rev, revErr := q.GetPoolConfigurationRevision(ctx, sqlc.GetPoolConfigurationRevisionParams{
			OrganizationID:  scope.OrganizationID,
			ConfigurationID: cfg.ID,
			RevisionID:      cfg.RevisionID,
		})
		if revErr != nil {
			return revErr
		}
		if _, err := q.CreatePoolConfigurationReview(ctx, sqlc.CreatePoolConfigurationReviewParams{
			ReviewID:             reviewID.String(),
			OrganizationID:       scope.OrganizationID,
			ConfigurationID:      cfg.ID,
			ActorID:              actorID,
			ConfigurationVersion: cfg.Version,
			AssignmentVersion:    expectedVersion,
			Name:                 cfg.Name,
			Slots:                rev.Slots,
			Targets:              targetsJSON,
			Kind:                 "remove",
		}); err != nil {
			return err
		}
		if _, err := q.EnqueuePoolRemoval(ctx, sqlc.EnqueuePoolRemovalParams{
			ReviewID:           reviewID.String(),
			KeepDeviceSettings: false,
		}); err != nil {
			return err
		}
		if _, err := q.AcceptPoolRemoval(ctx, sqlc.AcceptPoolRemovalParams{RemovalID: reviewID}); err != nil {
			return err
		}
		if _, err := q.FinishPoolRemoval(ctx, sqlc.FinishPoolRemovalParams{
			RemovalID: reviewID,
			State:     "completed",
		}); err != nil {
			return err
		}
		return repo.RetireAssignment(ctx, q, scope, target, expectedVersion)
	}))
}
