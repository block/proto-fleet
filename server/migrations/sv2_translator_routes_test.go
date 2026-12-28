package migrations_test

import (
	"database/sql"
	"encoding/base64"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/infrastructure/sv2translator"
	"github.com/block/proto-fleet/server/internal/testutil/dbtest"
	"github.com/block/proto-fleet/server/migrations"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSV2TranslatorUpgradePreservesNullPreUpgradeHistoryAndDowngradeProtectsRoutes(t *testing.T) {
	conn := dbtest.GetTestDB(t)
	ctx := t.Context()

	downSQL, err := migrations.Current.ReadFile("current/001132_shared_sv2_translator_routes.down.sql")
	require.NoError(t, err)
	upSQL, err := migrations.Current.ReadFile("current/001132_shared_sv2_translator_routes.up.sql")
	require.NoError(t, err)

	// Start from pre-1132 state so we can seed pre-upgrade pool operation history.
	_, err = conn.ExecContext(ctx, string(downSQL))
	require.NoError(t, err)
	t.Cleanup(func() {
		var exists bool
		if scanErr := conn.QueryRowContext(ctx, `SELECT to_regclass('sv2_translator_route') IS NOT NULL`).Scan(&exists); scanErr == nil && !exists {
			_, _ = conn.ExecContext(ctx, string(upSQL))
		}
	})

	q := sqlc.New(conn)
	orgID, err := q.CreateOrganization(ctx, sqlc.CreateOrganizationParams{OrgID: uuid.NewString(), Name: "SV2 Upgrade Org"})
	require.NoError(t, err)
	userID, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		UserID:       uuid.NewString(),
		Username:     "sv2-upgrade-admin",
		PasswordHash: "hash",
		CreatedAt:    time.Now(),
	})
	require.NoError(t, err)
	identifier := uuid.NewString()
	discoveredID, err := q.UpsertDiscoveredDevice(ctx, sqlc.UpsertDiscoveredDeviceParams{
		OrgID:            orgID,
		DeviceIdentifier: identifier,
		IpAddress:        "192.0.2.55",
		Port:             "80",
		UrlScheme:        "http",
		IsActive:         true,
		DriverName:       "antminer",
		DeviceClass:      1,
	})
	require.NoError(t, err)
	deviceID, err := q.InsertDevice(ctx, sqlc.InsertDeviceParams{
		OrgID:              orgID,
		DeviceIdentifier:   identifier,
		MacAddress:         "02:00:00:00:00:55",
		DiscoveredDeviceID: discoveredID,
	})
	require.NoError(t, err)

	cipher, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: deviceID, DeviceID: deviceID}

	preUpgradeCfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "Pre-Upgrade SV1 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://legacy.pool.example.com:3333", Username: "legacy"}},
		})
	})
	require.NoError(t, err)

	// Seed pre-1132 verified target history using pre-1132 columns (before applied_at/confirmed_at exist).
	preOpID := uuid.NewString()
	_, err = conn.ExecContext(ctx,
		`INSERT INTO pool_configuration_operation(operation_id, organization_id, configuration_id, revision_id, actor_id, kind) VALUES ($1, $2, $3, $4, $5, 'apply')`,
		preOpID, orgID, preUpgradeCfg.ID, preUpgradeCfg.RevisionID, userID,
	)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx,
		`INSERT INTO pool_configuration_assignment(organization_id, target_kind, target_id, device_id, configuration_id, revision_id, version, operation_id) VALUES ($1, 'device', $2, $2, $3, $4, 1, $5)`,
		orgID, deviceID, preUpgradeCfg.ID, preUpgradeCfg.RevisionID, preOpID,
	)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx,
		`INSERT INTO pool_configuration_operation_target(organization_id, operation_id, target_kind, target_id, assignment_version, reviewed_binding, state) VALUES ($1, $2, 'device', $3, 1, '{"Version":1}', 'verified')`,
		orgID, preOpID, deviceID,
	)
	require.NoError(t, err)

	// Apply migration 001132: pre-upgrade verified rows must keep applied_at and confirmed_at NULL.
	_, err = conn.ExecContext(ctx, string(upSQL))
	require.NoError(t, err)

	var preAppliedAt, preConfirmedAt sql.NullTime
	require.NoError(t, conn.QueryRowContext(
		ctx,
		`SELECT applied_at, confirmed_at FROM pool_configuration_operation_target WHERE operation_id = $1`,
		preOpID,
	).Scan(&preAppliedAt, &preConfirmedAt))
	assert.False(t, preAppliedAt.Valid, "upgrade must not rewrite pre-upgrade applied_at history")
	assert.False(t, preConfirmedAt.Valid, "upgrade must not rewrite pre-upgrade confirmed_at history")

	// Post-upgrade bridge assignment and replacement work with retained pre-upgrade history.
	const sv2Upstream = "stratum2+tcp://upgrade-route.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	sv2Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "Post-Upgrade SV2 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2Upstream, Username: "alice"}},
		})
	})
	require.NoError(t, err)

	store := sv2translator.NewSQLRouteStore(conn)
	route, err := store.GetOrCreate(ctx, orgID, sv2Upstream, "alice")
	require.NoError(t, err)

	opBridge, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	attBridge, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, opBridge.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, opBridge.ID, target, attBridge, "verified", "")
	}))

	active, err := store.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)
	assert.Equal(t, route.ListenPort, active[0].ListenPort)

	// Downgrade must refuse while the route is active.
	_, err = conn.ExecContext(ctx, string(downSQL))
	require.ErrorContains(t, err, "active or quarantined Stratum V2 translation routes prevent rollback")

	// Verify route mapping survived the refused downgrade.
	savedRoute, ok, err := store.Get(ctx, orgID, sv2Upstream, "alice")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, route.ListenPort, savedRoute.ListenPort)

	// Replace with verified direct SV1 pool and tombstone the route into 7-day quarantine.
	opDirect, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, preUpgradeCfg.ID, preUpgradeCfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 2,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)
	attDirect, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, opDirect.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, opDirect.ID, target, attDirect, "verified", "")
	}))

	active, err = store.ListActive(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)

	// Mark idle (released_at = now, still within 7-day quarantine): downgrade must STILL refuse.
	require.NoError(t, store.PruneIdle(ctx, time.Now().Add(time.Hour), time.Now().Add(-time.Hour)))
	_, err = conn.ExecContext(ctx, string(downSQL))
	require.ErrorContains(t, err, "active or quarantined Stratum V2 translation routes prevent rollback")

	// Once the 7-day quarantine expires, downgrade succeeds cleanly.
	_, err = conn.ExecContext(ctx, `UPDATE sv2_translator_route SET released_at = clock_timestamp() - INTERVAL '8 days'`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, string(downSQL))
	require.NoError(t, err)

	// Re-apply migration 001132 so shared test DB stays at LATEST.
	_, err = conn.ExecContext(ctx, string(upSQL))
	require.NoError(t, err)
}
