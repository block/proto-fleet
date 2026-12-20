package authz

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
)

// PermissionResolver computes the effective permission set for a
// (user, organization) on each authenticated request. It runs one
// query against the user_organization_role × role × role_permission
// join and materializes the result into an EffectivePermissions value
// the middleware can query via Has().
//
// One PermissionResolver is constructed at server boot and reused for
// every request — it holds no per-request state.
type PermissionResolver struct {
	queries sqlc.Querier
}

// NewPermissionResolver wires the resolver to the application's
// connection pool. LoadEffective is a read-only single query called per
// request, before any handler transaction begins.
func NewPermissionResolver(conn *sql.DB) *PermissionResolver {
	return &PermissionResolver{queries: db.NewFailoverResettingQuerier(db.NewRetryDB(conn))}
}

// LoadEffectiveForUpdateInTx is the resolver-side wrapper around
// LoadEffectiveForUpdate that fetches the tx-bound queries from ctx.
// Use this from auth-domain mutations that already opened a transaction
// via the Transactor abstraction so the parity recheck takes its row
// locks on the same connection as the subsequent write.
//
// Returns an error if ctx is not carrying tx queries — the lock-taking
// path is only correct inside a transaction.
func (r *PermissionResolver) LoadEffectiveForUpdateInTx(ctx context.Context, userID, organizationID int64) (*EffectivePermissions, error) {
	q := db.GetTxQueries(ctx)
	if q == nil {
		return nil, fmt.Errorf("authz resolver: LoadEffectiveForUpdateInTx called outside a transaction")
	}
	return LoadEffectiveForUpdate(ctx, q, userID, organizationID)
}

// LoadEffective returns the user's full set of (role × scope ×
// permission) grants within the given organization, materialized as
// an EffectivePermissions value. Soft-deleted assignments and roles
// are excluded by the underlying SQL.
//
// Returns an empty (non-nil) EffectivePermissions when the user has
// no live assignments in the org. Has() on that empty value denies
// everything, which is the correct fail-closed default for a
// freshly-deactivated user or a user who was never in this org.
func (r *PermissionResolver) LoadEffective(ctx context.Context, userID, organizationID int64) (*EffectivePermissions, error) {
	return LoadEffectiveTx(ctx, r.queries, userID, organizationID)
}

// LoadRoleName returns the user's current primary role in the organization.
// Callers use this alongside effective permissions when a persisted operation
// depends on controls reserved to the built-in Admin and SuperAdmin roles.
func (r *PermissionResolver) LoadRoleName(ctx context.Context, userID, organizationID int64) (string, error) {
	return r.queries.GetUserRoleName(ctx, sqlc.GetUserRoleNameParams{
		UserID:         userID,
		OrganizationID: organizationID,
	})
}

// LoadEffectiveTx runs the same query against a caller-supplied
// sqlc.Querier handle so callers that already hold a transaction can
// re-load the effective set inside their own snapshot. It takes no row
// locks, so a concurrent demotion can commit after the read. A mutation
// that must hold the caller's permissions until it commits uses
// LoadEffectiveForUpdate.
func LoadEffectiveTx(ctx context.Context, q sqlc.Querier, userID, organizationID int64) (*EffectivePermissions, error) {
	rows, err := q.ListEffectivePermissionsForUser(ctx, sqlc.ListEffectivePermissionsForUserParams{
		UserID:         userID,
		OrganizationID: organizationID,
	})
	if err != nil {
		return nil, fmt.Errorf("authz resolver: list effective permissions: %w", err)
	}
	return assignmentsFromRows(rows), nil
}

// LoadEffectiveForUpdate takes FOR NO KEY UPDATE locks on the user, their
// assignments, and their roles before rechecking authority in the transaction.
// A conflicting revocation either commits before the recheck or waits for the
// protected operation to finish.
func LoadEffectiveForUpdate(ctx context.Context, q sqlc.Querier, userID, organizationID int64) (*EffectivePermissions, error) {
	return loadEffectiveWithLocks(ctx, q, userID, organizationID, false)
}

// LoadEffectiveForShare retains authority through the transaction while allowing
// concurrent readers of the same user and roles.
func LoadEffectiveForShare(ctx context.Context, q sqlc.Querier, userID, organizationID int64) (*EffectivePermissions, error) {
	return loadEffectiveWithLocks(ctx, q, userID, organizationID, true)
}

func loadEffectiveWithLocks(ctx context.Context, q sqlc.Querier, userID, organizationID int64, shared bool) (*EffectivePermissions, error) {
	var err error
	if shared {
		_, err = q.LockPermissionUserForShare(ctx, sqlc.LockPermissionUserForShareParams{UserID: userID, OrganizationID: organizationID})
	} else {
		_, err = q.LockPermissionUserForUpdate(ctx, sqlc.LockPermissionUserForUpdateParams{UserID: userID, OrganizationID: organizationID})
	}
	if errors.Is(err, sql.ErrNoRows) {
		return NewEffectivePermissions(nil), nil
	}
	if err != nil {
		return nil, fmt.Errorf("authz resolver: lock permission user: %w", err)
	}

	var assignmentIDs []int64
	if shared {
		assignmentIDs, err = q.LockPermissionAssignmentsForShare(ctx, sqlc.LockPermissionAssignmentsForShareParams{UserID: userID, OrganizationID: organizationID})
	} else {
		assignmentIDs, err = q.LockPermissionAssignmentsForUpdate(ctx, sqlc.LockPermissionAssignmentsForUpdateParams{UserID: userID, OrganizationID: organizationID})
	}
	if err != nil {
		return nil, fmt.Errorf("authz resolver: lock assignments and roles: %w", err)
	}

	// Read in a new statement so READ COMMITTED sees role-permission edits
	// committed while the lock query was waiting.
	rows, err := q.ListEffectivePermissionsForUser(ctx, sqlc.ListEffectivePermissionsForUserParams{UserID: userID, OrganizationID: organizationID})
	if err != nil {
		return nil, fmt.Errorf("authz resolver: list effective permissions: %w", err)
	}
	for _, row := range rows {
		if _, locked := slices.BinarySearch(assignmentIDs, row.AssignmentID); !locked {
			// A newly added assignment could narrow an existing grant.
			return nil, errors.New("authz resolver: permission assignments changed while acquiring locks")
		}
	}
	return assignmentsFromRows(rows), nil
}

// assignmentsFromRows groups the flat (assignment_id, scope,
// permission_key) rows the SQL returns into one Assignment per
// assignment_id, then materializes the resulting slice into an
// EffectivePermissions. The SQL ORDER BY uor.id makes the grouping
// streaming-friendly without needing a map indirection here.
//
// PermissionKey is nullable because the underlying query LEFT JOINs
// role_permission and permission — a site-scope role with zero
// permissions still produces one row so the resolver can record the
// assignment's existence (and trigger narrowing) even though it
// grants no actions. Rows with a NULL permission key contribute no
// keys to the Assignment's Permissions slice.
func assignmentsFromRows(rows []sqlc.ListEffectivePermissionsForUserRow) *EffectivePermissions {
	if len(rows) == 0 {
		return NewEffectivePermissions(nil)
	}

	assignments := []Assignment{newAssignmentFromRow(rows[0])}
	for _, row := range rows {
		current := &assignments[len(assignments)-1]
		if row.AssignmentID != current.AssignmentID {
			assignments = append(assignments, newAssignmentFromRow(row))
			current = &assignments[len(assignments)-1]
		}
		if row.PermissionKey.Valid {
			current.Permissions = append(current.Permissions, row.PermissionKey.String)
		}
	}

	return NewEffectivePermissions(assignments)
}

// newAssignmentFromRow seeds an Assignment from a row's scope columns
// only. The permission column is appended by the caller inside the
// loop so the same code path handles both first-row and same-assignment
// rows uniformly.
func newAssignmentFromRow(row sqlc.ListEffectivePermissionsForUserRow) Assignment {
	a := Assignment{
		AssignmentID: row.AssignmentID,
		ScopeType:    ScopeType(row.ScopeType),
	}
	if row.ScopeID.Valid {
		site := row.ScopeID.Int64
		a.SiteID = &site
	}
	return a
}
