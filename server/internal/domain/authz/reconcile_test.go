package authz_test

import (
	"context"
	"database/sql"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/migrations"
)

func TestReconcile_FreshInstall_OrgGetsAllBuiltins(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()

	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))

	q := sqlc.New(db)
	roles, err := q.ListBuiltinRolesForOrg(ctx, sql.NullInt64{Int64: orgID, Valid: true})
	require.NoError(t, err)
	require.Len(t, roles, 3, "expected three built-in roles per org after reconcile")

	keys := make([]string, len(roles))
	for i, r := range roles {
		require.True(t, r.IsBuiltin)
		require.True(t, r.BuiltinKey.Valid)
		require.True(t, r.OrganizationID.Valid, "per-org built-in must carry organization_id")
		require.Equal(t, orgID, r.OrganizationID.Int64)
		keys[i] = r.BuiltinKey.String
	}
	sort.Strings(keys)
	require.Equal(t, []string{"ADMIN", "FIELD_TECH", "SUPER_ADMIN"}, keys)
}

func TestReconcile_FreshInstall_SuperAdminHasEveryCatalogPermission(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))

	got := orgRolePermissionKeys(t, db, orgID, "SUPER_ADMIN")
	want := authz.AllPermissionsSorted()
	require.Equal(t, want, got)
}

func TestReconcile_FreshInstall_AdminExcludesRoleManagement(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))

	got := orgRolePermissionKeys(t, db, orgID, "ADMIN")
	require.NotContains(t, got, authz.PermRoleManage, "ADMIN must not seed with role:manage")
	require.NotContains(t, got, authz.PermInstanceUpdate, "ADMIN must not seed with instance:update; instance administration is reserved for SUPER_ADMIN")
	require.NotContains(t, got, authz.PermControllerSoftwareUpdate, "ADMIN must not seed with controller:software_update; it stops mining controllers")
	require.NotContains(t, got, authz.PermServerlogRead)
	require.Contains(t, got, authz.PermUserRead, "ADMIN holds user:read so org admins can view the team roster")
	require.Contains(t, got, authz.PermUserManage, "ADMIN holds user:manage; hierarchy check blocks elevated targets at the domain layer")
	require.Contains(t, got, authz.PermMinerReboot, "ADMIN should still hold miner action permissions")
	require.Contains(t, got, authz.PermMinerFirmwareUpdate, "ADMIN should seed with firmware update permissions")
}

func TestReconcile_ServerLogReadStaysRevokedAfterMigration(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgs := []int64{insertTestOrganization(t, db), insertTestOrganization(t, db)}
	require.NoError(t, authz.Reconcile(ctx, db))
	for _, orgID := range orgs {
		addOrgPermission(t, db, orgID, "ADMIN", authz.PermServerlogRead)
		require.Contains(t, orgRolePermissionKeys(t, db, orgID, "ADMIN"), authz.PermServerlogRead)
	}

	q := sqlc.New(db)
	operator, err := q.CreateCustomRole(ctx, sqlc.CreateCustomRoleParams{
		Name:           "Log operator",
		OrganizationID: sql.NullInt64{Int64: orgs[0], Valid: true},
	})
	require.NoError(t, err)
	logPermission, err := q.GetPermissionByKey(ctx, authz.PermServerlogRead)
	require.NoError(t, err)
	require.NoError(t, q.AssignPermissionToRole(ctx, sqlc.AssignPermissionToRoleParams{
		RoleID:       operator.ID,
		PermissionID: logPermission.ID,
	}))

	up, err := migrations.Active.ReadFile("current/001119_shared_revoke_admin_serverlog_read.up.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(up))
	require.NoError(t, err)

	for _, orgID := range orgs {
		adminPermissions := orgRolePermissionKeys(t, db, orgID, "ADMIN")
		require.NotContains(t, adminPermissions, authz.PermServerlogRead)
		require.Contains(t, adminPermissions, authz.PermUserManage)
		require.Contains(t, orgRolePermissionKeys(t, db, orgID, "SUPER_ADMIN"), authz.PermServerlogRead)
	}

	require.NoError(t, authz.Reconcile(ctx, db))
	for _, orgID := range orgs {
		require.NotContains(t, orgRolePermissionKeys(t, db, orgID, "ADMIN"), authz.PermServerlogRead)
	}
	operatorPermissions, err := q.ListRolePermissionKeys(ctx, operator.ID)
	require.NoError(t, err)
	require.Equal(t, []string{authz.PermServerlogRead}, operatorPermissions)
}

func TestReconcile_FreshInstall_FieldTechHasExactSeedSet(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))

	got := orgRolePermissionKeys(t, db, orgID, "FIELD_TECH")
	want := []string{
		authz.PermFleetRead,
		authz.PermMaintenanceManage,
		authz.PermMaintenanceRead,
		authz.PermMinerBlinkLED,
		authz.PermMinerDownloadLogs,
		authz.PermMinerRead,
		authz.PermRackManage,
		authz.PermRackRead,
	}
	sort.Strings(want)
	require.Equal(t, want, got)
}

func TestReconcile_Idempotent(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)

	require.NoError(t, authz.Reconcile(ctx, db))
	first := snapshotOrgRolePermissions(t, db, orgID)

	require.NoError(t, authz.Reconcile(ctx, db))
	second := snapshotOrgRolePermissions(t, db, orgID)

	require.Equal(t, first, second, "reconcile must be idempotent")
}

func TestReconcile_PerOrgIsolation_EditingOneOrgDoesNotAffectAnother(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgA := insertTestOrganization(t, db)
	orgB := insertTestOrganization(t, db)

	require.NoError(t, authz.Reconcile(ctx, db))

	// Operator in org A removes miner:firmware_update from their ADMIN.
	revokeOrgPermission(t, db, orgA, "ADMIN", authz.PermMinerFirmwareUpdate)

	require.NoError(t, authz.Reconcile(ctx, db))

	require.NotContains(t, orgRolePermissionKeys(t, db, orgA, "ADMIN"), authz.PermMinerFirmwareUpdate,
		"org A's ADMIN edit must persist")
	require.Contains(t, orgRolePermissionKeys(t, db, orgB, "ADMIN"), authz.PermMinerFirmwareUpdate,
		"org B's ADMIN must NOT be affected by an org A edit")
}

// Reconcile must not silently restore a sensitive permission that an
// operator explicitly revoked from ADMIN. Anything that re-asserts the
// seed set on every boot would re-enable pool changes or firmware
// flashes for users who were deliberately restricted.
func TestReconcile_OperatorRevokedSensitivePermStaysRevokedOnRestart(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))

	for _, perm := range []string{authz.PermMinerUpdatePools, authz.PermMinerFirmwareUpdate, authz.PermMinerReboot} {
		revokeOrgPermission(t, db, orgID, "ADMIN", perm)
	}

	// Two extra reconciles for good measure — none of them should
	// touch the revoked entries.
	require.NoError(t, authz.Reconcile(ctx, db))
	require.NoError(t, authz.Reconcile(ctx, db))

	got := orgRolePermissionKeys(t, db, orgID, "ADMIN")
	for _, perm := range []string{authz.PermMinerUpdatePools, authz.PermMinerFirmwareUpdate, authz.PermMinerReboot} {
		require.NotContains(t, got, perm,
			"sensitive permission %q must stay revoked across restarts", perm)
	}
}

// Catalog growth (a new permission added in a future release) must NOT
// silently propagate to an existing org's ADMIN or FIELD_TECH. Once
// the role exists, reconciliation does not change it; a new permission
// reaches the role only through a migration.
func TestReconcile_NewCatalogPermissionDoesNotPropagateToExistingBuiltins(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))

	beforeAdmin := orgRolePermissionKeys(t, db, orgID, "ADMIN")
	beforeFieldTech := orgRolePermissionKeys(t, db, orgID, "FIELD_TECH")

	// Simulate catalog growth by inserting a brand-new permission row
	// directly. (In production this would happen via a code change in
	// catalog.go plus a redeploy.)
	_, err := db.ExecContext(ctx,
		`INSERT INTO permission (key, description) VALUES ('synthetic:new_key', 'simulated future catalog addition')`,
	)
	require.NoError(t, err)
	require.NoError(t, authz.Reconcile(ctx, db))

	require.Equal(t, beforeAdmin, orgRolePermissionKeys(t, db, orgID, "ADMIN"),
		"new catalog permissions must not auto-add to an existing org's ADMIN; seed-formula changes that need to reach existing rows ship as explicit one-off migrations")
	require.Equal(t, beforeFieldTech, orgRolePermissionKeys(t, db, orgID, "FIELD_TECH"),
		"new catalog permissions must not auto-add to an existing org's FIELD_TECH")
}

func TestReconcile_OperatorAdditionToFieldTechSurvivesRestart(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))

	addOrgPermission(t, db, orgID, "FIELD_TECH", authz.PermMinerReboot)
	require.NoError(t, authz.Reconcile(ctx, db))

	got := orgRolePermissionKeys(t, db, orgID, "FIELD_TECH")
	require.Contains(t, got, authz.PermMinerReboot,
		"additive-only reconcile must preserve operator-added permissions on FIELD_TECH")
}

func TestReconcile_SuperAdminTamperingRepaired(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))

	revokeOrgPermission(t, db, orgID, "SUPER_ADMIN", authz.PermMinerReboot)
	require.NoError(t, authz.Reconcile(ctx, db))

	got := orgRolePermissionKeys(t, db, orgID, "SUPER_ADMIN")
	require.Contains(t, got, authz.PermMinerReboot,
		"full reconcile must restore tampered SUPER_ADMIN permissions")
	require.Equal(t, authz.AllPermissionsSorted(), got,
		"SUPER_ADMIN must converge back to the full catalog")
}

// instance:update ships with no role-grant seed: migration 000131 seeds only
// the permission catalog row, and it is the boot-time reconcile that upserts
// the catalog and grants the permission to SUPER_ADMIN. This pins that path,
// including repair after tampering, so the permission is grantable (and held
// by SUPER_ADMIN) on both fresh and upgraded installs.
func TestReconcile_SuperAdminHoldsInstanceUpdate(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))

	require.Contains(t, orgRolePermissionKeys(t, db, orgID, "SUPER_ADMIN"), authz.PermInstanceUpdate,
		"reconcile must grant instance:update to SUPER_ADMIN without a role-grant seed migration")

	revokeOrgPermission(t, db, orgID, "SUPER_ADMIN", authz.PermInstanceUpdate)
	require.NoError(t, authz.Reconcile(ctx, db))
	require.Contains(t, orgRolePermissionKeys(t, db, orgID, "SUPER_ADMIN"), authz.PermInstanceUpdate,
		"full reconcile must restore instance:update after tampering")
}

func TestReconcile_ConcurrentRunsConverge(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)

	errs := make(chan error, 2)
	go func() { errs <- authz.Reconcile(ctx, db) }()
	go func() { errs <- authz.Reconcile(ctx, db) }()
	for range 2 {
		require.NoError(t, <-errs)
	}

	require.Equal(t, authz.AllPermissionsSorted(), orgRolePermissionKeys(t, db, orgID, "SUPER_ADMIN"))
}

// ---------------------------------------------------------------
// helpers
// ---------------------------------------------------------------

func orgRolePermissionKeys(t *testing.T, db *sql.DB, orgID int64, builtinKey string) []string {
	t.Helper()
	q := sqlc.New(db)
	role, err := q.GetBuiltinRoleForOrg(t.Context(), sqlc.GetBuiltinRoleForOrgParams{
		OrganizationID: sql.NullInt64{Int64: orgID, Valid: true},
		BuiltinKey:     sql.NullString{String: builtinKey, Valid: true},
	})
	require.NoError(t, err)
	keys, err := q.ListRolePermissionKeys(t.Context(), role.ID)
	require.NoError(t, err)
	sort.Strings(keys)
	return keys
}

func snapshotOrgRolePermissions(t *testing.T, db *sql.DB, orgID int64) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, key := range []string{"SUPER_ADMIN", "ADMIN", "FIELD_TECH"} {
		out[key] = orgRolePermissionKeys(t, db, orgID, key)
	}
	return out
}

func revokeOrgPermission(t *testing.T, db *sql.DB, orgID int64, builtinKey, permKey string) {
	t.Helper()
	q := sqlc.New(db)
	role, err := q.GetBuiltinRoleForOrg(t.Context(), sqlc.GetBuiltinRoleForOrgParams{
		OrganizationID: sql.NullInt64{Int64: orgID, Valid: true},
		BuiltinKey:     sql.NullString{String: builtinKey, Valid: true},
	})
	require.NoError(t, err)
	perm, err := q.GetPermissionByKey(t.Context(), permKey)
	require.NoError(t, err)
	require.NoError(t, q.RevokePermissionFromRole(t.Context(), sqlc.RevokePermissionFromRoleParams{
		RoleID:       role.ID,
		PermissionID: perm.ID,
	}))
}

func addOrgPermission(t *testing.T, db *sql.DB, orgID int64, builtinKey, permKey string) {
	t.Helper()
	q := sqlc.New(db)
	role, err := q.GetBuiltinRoleForOrg(t.Context(), sqlc.GetBuiltinRoleForOrgParams{
		OrganizationID: sql.NullInt64{Int64: orgID, Valid: true},
		BuiltinKey:     sql.NullString{String: builtinKey, Valid: true},
	})
	require.NoError(t, err)
	perm, err := q.GetPermissionByKey(t.Context(), permKey)
	require.NoError(t, err)
	require.NoError(t, q.AssignPermissionToRole(t.Context(), sqlc.AssignPermissionToRoleParams{
		RoleID:       role.ID,
		PermissionID: perm.ID,
	}))
}

var (
	_ = context.Background
	_ = authz.Reconcile
)

func TestReconcile_RecoveryPermissionCanBeGrantedToCustomRole(t *testing.T) {
	db := testutil.GetTestDB(t)
	ctx := t.Context()
	orgID := insertTestOrganization(t, db)
	require.NoError(t, authz.Reconcile(ctx, db))
	require.Contains(t, orgRolePermissionKeys(t, db, orgID, "SUPER_ADMIN"), authz.PermDeviceWriteRecover)
	require.NotContains(t, orgRolePermissionKeys(t, db, orgID, "ADMIN"), authz.PermDeviceWriteRecover)
	require.NotContains(t, orgRolePermissionKeys(t, db, orgID, "FIELD_TECH"), authz.PermDeviceWriteRecover)

	q := sqlc.New(db)
	role, err := q.CreateCustomRole(ctx, sqlc.CreateCustomRoleParams{
		Name:           "Super Admin",
		OrganizationID: sql.NullInt64{Int64: orgID, Valid: true},
	})
	require.NoError(t, err)
	require.NoError(t, authz.Reconcile(ctx, db))
	keys, err := q.ListRolePermissionKeys(ctx, role.ID)
	require.NoError(t, err)
	require.Empty(t, keys, "a display name must not grant recovery access")

	permission, err := q.GetPermissionByKey(ctx, authz.PermDeviceWriteRecover)
	require.NoError(t, err)
	require.NoError(t, q.AssignPermissionToRole(ctx, sqlc.AssignPermissionToRoleParams{RoleID: role.ID, PermissionID: permission.ID}))
	require.NoError(t, authz.Reconcile(ctx, db))
	keys, err = q.ListRolePermissionKeys(ctx, role.ID)
	require.NoError(t, err)
	require.Equal(t, []string{authz.PermDeviceWriteRecover}, keys)
}
