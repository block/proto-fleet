package authz_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestEffectivePermissionChecksLockUserBeforeAssignments(t *testing.T) {
	conn := testutil.GetTestDB(t)
	orgID, userID := setupOrgWithSuperAdmin(t, conn)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	reader, writer := beginPermissionTx(t, ctx, conn), beginPermissionTx(t, ctx, conn)

	// Hosted-account read admission locks the actor before rechecking
	// permissions. A competing update check must wait before locking any
	// assignments or roles the admitted reader will need.
	_, err := reader.ExecContext(ctx, `SELECT id FROM "user" WHERE id = $1 FOR SHARE`, userID)
	require.NoError(t, err)
	readerPID, writerPID := permissionTxPID(t, ctx, reader), permissionTxPID(t, ctx, writer)

	finished := make(chan error, 1)
	go func() {
		_, err := authz.LoadEffectiveForUpdate(ctx, sqlc.New(writer), userID, orgID)
		finished <- err
	}()
	waitForPermissionLock(t, ctx, conn, writerPID, readerPID)

	permissions, err := authz.LoadEffectiveForShare(ctx, sqlc.New(reader), userID, orgID)
	require.NoError(t, err)
	require.True(t, permissions.Has(authz.PermRoleManage, authz.ResourceContext{}))
	require.NoError(t, reader.Commit())
	require.NoError(t, <-finished)
	require.NoError(t, writer.Commit())
}

func TestEffectivePermissionChecksLockSharedRolesByRoleID(t *testing.T) {
	conn := testutil.GetTestDB(t)
	orgID, _ := setupOrgWithSuperAdmin(t, conn)
	readerID, writerID := insertTestUser(t, conn), insertTestUser(t, conn)
	firstRole := createCustomRoleWithPermissions(t, conn, orgID, "First role", []string{authz.PermFleetRead})
	secondRole := createCustomRoleWithPermissions(t, conn, orgID, "Second role", []string{authz.PermMinerRead})
	firstSite, secondSite := insertTestSite(t, conn, orgID), insertTestSite(t, conn, orgID)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	q := sqlc.New(conn)
	for _, item := range []struct{ user, role, site int64 }{
		{readerID, secondRole, secondSite}, {readerID, firstRole, firstSite},
		{writerID, firstRole, firstSite}, {writerID, secondRole, secondSite},
	} {
		_, err := q.AssignRole(ctx, sqlc.AssignRoleParams{
			UserID: item.user, OrganizationID: orgID, RoleID: item.role, ScopeType: "site",
			ScopeID: sql.NullInt64{Int64: item.site, Valid: true},
		})
		require.NoError(t, err)
	}

	for name, load := range map[string]func(context.Context, sqlc.Querier, int64, int64) (*authz.EffectivePermissions, error){
		"share":  authz.LoadEffectiveForShare,
		"update": authz.LoadEffectiveForUpdate,
	} {
		t.Run(name, func(t *testing.T) {
			reader, writer := beginPermissionTx(t, ctx, conn), beginPermissionTx(t, ctx, conn)
			_, err := sqlc.New(writer).GetRoleByIDForUpdate(ctx, firstRole)
			require.NoError(t, err)
			readerPID, writerPID := permissionTxPID(t, ctx, reader), permissionTxPID(t, ctx, writer)

			finished := make(chan error, 1)
			go func() {
				_, err := load(ctx, sqlc.New(reader), readerID, orgID)
				finished <- err
			}()
			waitForPermissionLock(t, ctx, conn, readerPID, writerPID)

			// A reader that follows assignment order already holds the second role
			// here. By role ID it waits on the first without holding the second.
			permissions, err := authz.LoadEffectiveForUpdate(ctx, sqlc.New(writer), writerID, orgID)
			require.NoError(t, err)
			require.True(t, permissions.Has(authz.PermMinerRead, authz.ResourceContext{SiteID: &secondSite}))
			require.NoError(t, writer.Commit())
			require.NoError(t, <-finished)
			require.NoError(t, reader.Commit())
		})
	}
}

func TestEffectivePermissionChecksReadRoleEditsAfterWaiting(t *testing.T) {
	conn := testutil.GetTestDB(t)
	orgID, _ := setupOrgWithSuperAdmin(t, conn)
	userID := insertTestUser(t, conn)
	roleID := createCustomRoleWithPermissions(t, conn, orgID, "Scoped operator", []string{authz.PermMinerRead})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := sqlc.New(conn).AssignRole(ctx, sqlc.AssignRoleParams{
		UserID: userID, OrganizationID: orgID, RoleID: roleID, ScopeType: "org",
	})
	require.NoError(t, err)
	editor, reader := beginPermissionTx(t, ctx, conn), beginPermissionTx(t, ctx, conn)
	edit := sqlc.New(editor)
	_, err = edit.GetRoleByIDForUpdate(ctx, roleID)
	require.NoError(t, err)
	require.NoError(t, edit.ClearRolePermissions(ctx, roleID))
	editorPID, readerPID := permissionTxPID(t, ctx, editor), permissionTxPID(t, ctx, reader)

	type result struct {
		permissions *authz.EffectivePermissions
		err         error
	}
	finished := make(chan result, 1)
	go func() {
		permissions, err := authz.LoadEffectiveForShare(ctx, sqlc.New(reader), userID, orgID)
		finished <- result{permissions, err}
	}()
	waitForPermissionLock(t, ctx, conn, readerPID, editorPID)
	require.NoError(t, editor.Commit())
	got := <-finished
	require.NoError(t, got.err)
	require.False(t, got.permissions.Has(authz.PermMinerRead, authz.ResourceContext{}))
	require.NoError(t, reader.Commit())
}

func TestEffectivePermissionChecksRejectAssignmentsAddedWhileWaiting(t *testing.T) {
	conn := testutil.GetTestDB(t)
	orgID, _ := setupOrgWithSuperAdmin(t, conn)
	userID := insertTestUser(t, conn)
	orgRole := createCustomRoleWithPermissions(t, conn, orgID, "Organization operator", []string{authz.PermMinerRead})
	siteRole := createCustomRoleWithPermissions(t, conn, orgID, "Site restriction", nil)
	siteID := insertTestSite(t, conn, orgID)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := sqlc.New(conn).AssignRole(ctx, sqlc.AssignRoleParams{
		UserID: userID, OrganizationID: orgID, RoleID: orgRole, ScopeType: "org",
	})
	require.NoError(t, err)
	editor, reader := beginPermissionTx(t, ctx, conn), beginPermissionTx(t, ctx, conn)
	edit := sqlc.New(editor)
	_, err = edit.GetRoleByIDForUpdate(ctx, orgRole)
	require.NoError(t, err)
	editorPID, readerPID := permissionTxPID(t, ctx, editor), permissionTxPID(t, ctx, reader)

	finished := make(chan error, 1)
	go func() {
		_, err := authz.LoadEffectiveForShare(ctx, sqlc.New(reader), userID, orgID)
		finished <- err
	}()
	waitForPermissionLock(t, ctx, conn, readerPID, editorPID)
	// The new site assignment narrows the organization grant at this site.
	_, err = edit.AssignRole(ctx, sqlc.AssignRoleParams{
		UserID: userID, OrganizationID: orgID, RoleID: siteRole, ScopeType: "site",
		ScopeID: sql.NullInt64{Int64: siteID, Valid: true},
	})
	require.NoError(t, err)
	require.NoError(t, editor.Commit())
	require.ErrorContains(t, <-finished, "permission assignments changed while acquiring locks")
}

func beginPermissionTx(t *testing.T, ctx context.Context, conn *sql.DB) *sql.Tx {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func permissionTxPID(t *testing.T, ctx context.Context, tx *sql.Tx) int {
	t.Helper()
	var pid int
	require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid))
	return pid
}

func waitForPermissionLock(t *testing.T, ctx context.Context, conn *sql.DB, waiting, blocking int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var blocked bool
		err := conn.QueryRowContext(ctx, "SELECT $1 = ANY(pg_blocking_pids($2))", blocking, waiting).Scan(&blocked)
		return err == nil && blocked
	}, 3*time.Second, 10*time.Millisecond)
}
