package middleware

import (
	"context"
	"encoding/json"

	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
)

// effectivePermissionsCtxKey is a private context key for stashing the
// per-request EffectivePermissions value produced by the auth
// interceptor. Using an unexported type avoids collisions with any
// other package that uses context.WithValue.
type effectivePermissionsCtxKey struct{}

// WithEffectivePermissions returns a derived context carrying the
// per-request EffectivePermissions. The auth interceptor calls this
// once after session.Info is populated; handlers (and the
// RequirePermission middleware below) read the value back via the
// private accessor.
//
// Passing nil is a programming error — the interceptor must always
// produce a non-nil value, even when the user has no live assignments
// (in that case the resolver returns an empty *EffectivePermissions
// that denies everything). RequirePermission treats a nil context
// value as a fail-closed Internal error so a misconfigured
// interceptor cannot accidentally grant access.
func WithEffectivePermissions(ctx context.Context, eff *authz.EffectivePermissions) context.Context {
	return context.WithValue(ctx, effectivePermissionsCtxKey{}, eff)
}

// effectivePermissionsFromContext returns the stashed value or nil.
func effectivePermissionsFromContext(ctx context.Context) *authz.EffectivePermissions {
	eff, _ := ctx.Value(effectivePermissionsCtxKey{}).(*authz.EffectivePermissions)
	return eff
}

// RequirePermission gates a handler on the named permission key
// against the caller-supplied resource context. It is the runtime
// counterpart of the existing RequireAdmin gate, which it replaces
// handler-by-handler as call sites migrate to the permission model.
//
// Returns the session.Info for handlers that need the caller's
// identity, or one of:
//   - Connect Unauthenticated  — no session.Info on context.
//   - Connect Internal         — fail-closed; EffectivePermissions is
//     missing on context, which means the interceptor wiring is broken
//     for this request path. ALLOW is never the fail-closed default.
//   - Connect PermissionDenied — the caller is authenticated but the
//     resolver says they cannot perform this action against this
//     resource scope. The error carries a structured payload echoing
//     the caller's request: {"required": key, "scope": {site_id: N}}.
//     The scope field is the caller's input only — it never includes
//     server-side assignment IDs, role names, or the caller's
//     effective permission list.
//
// Internal actors on the allowlist (session.ActorScheduler,
// session.ActorCurtailment, session.ActorRolloutEnforcement)
// short-circuit to ALLOW without consulting EffectivePermissions.
// These orchestrators run in-process and synthesize their own
// session.Info; they're trusted by virtue of running in-process, and
// no EffectivePermissions value is on their context. A non-empty Actor
// that is not on the allowlist fails closed with Connect Internal.
//
// Revocation latency: the resolver runs once per request and caches
// the result on the context. A request acts under the permission set
// loaded at its start, and a revocation applies to the next request.
// For a unary RPC the window is sub-second. A second call to
// RequirePermission in the same request reads the same cached value,
// so it does not see a revocation. A long-running RPC (firmware
// update, log download, streaming response) that must see one has to
// load the permissions again through the resolver and check the new
// value; this is the handler's responsibility, not the middleware's.
//
// Callers supply the resource context resolved for the requested operation;
// use RequireOrgWidePermission when authority must have no site narrowing.
func RequirePermission(ctx context.Context, key string, rc authz.ResourceContext) (*session.Info, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewUnauthenticatedError("authentication required")
	}

	// Synthesized actor short-circuit. Internal orchestrators trust
	// themselves by virtue of running in-process; LoadEffective is
	// never called for them and EffectivePermissions is absent from
	// their context.
	//
	// Allowlist explicitly rather than "any non-empty Actor" — a
	// future mistyped or user-influenced value must NOT be a bypass.
	// An unknown non-empty Actor fails closed with Internal so the
	// problem surfaces immediately rather than silently granting
	// access.
	if info.Actor != "" {
		switch info.Actor {
		case session.ActorScheduler, session.ActorCurtailment, session.ActorRolloutEnforcement:
			return info, nil
		default:
			return nil, fleeterror.NewInternalErrorf(
				"authz: unknown internal actor %q; refusing to short-circuit RBAC",
				info.Actor,
			)
		}
	}

	eff := effectivePermissionsFromContext(ctx)
	if eff == nil {
		// Fail-closed: an authenticated request reached a permission
		// check without the resolver running. This is a wiring bug —
		// surface it loudly rather than silently allowing.
		return nil, fleeterror.NewInternalError(
			"authz: effective permissions missing from request context; auth interceptor wiring is broken",
		)
	}

	if !eff.Has(key, rc) {
		return nil, permissionDeniedError(key, rc)
	}
	return info, nil
}

// RequirePermissionAtAnySite gates operations whose resource set is resolved
// later (for example, scoped list queries and writes that lock their target).
// A caller passes when key is effective organization-wide or at one or more
// sites; downstream filtering or locked-resource validation must still enforce
// the projected scope.
func RequirePermissionAtAnySite(ctx context.Context, key string) (*session.Info, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewUnauthenticatedError("authentication required")
	}
	orgWide, siteIDs, err := SiteScopeForPermission(ctx, key)
	if err != nil {
		return nil, err
	}
	if !orgWide && len(siteIDs) == 0 {
		return nil, permissionDeniedError(key, authz.ResourceContext{})
	}
	return info, nil
}

func RequireOrgWidePermission(ctx context.Context, key string) (*session.Info, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewUnauthenticatedError("authentication required")
	}

	if info.Actor != "" {
		switch info.Actor {
		case session.ActorScheduler, session.ActorCurtailment, session.ActorRolloutEnforcement:
			return info, nil
		default:
			return nil, fleeterror.NewInternalErrorf(
				"authz: unknown internal actor %q; refusing to short-circuit RBAC",
				info.Actor,
			)
		}
	}

	eff := effectivePermissionsFromContext(ctx)
	if eff == nil {
		return nil, fleeterror.NewInternalError(
			"authz: effective permissions missing from request context; auth interceptor wiring is broken",
		)
	}
	if !eff.HasOrgWide(key) {
		return nil, permissionDeniedError(key, authz.ResourceContext{})
	}
	return info, nil
}

// HasPermission reports whether the caller holds key against rc WITHOUT
// erroring on a plain denial — use it to conditionally widen a response
// (e.g. include extra fields) rather than to gate a whole RPC. It still
// returns an error for genuine auth/wiring failures (unauthenticated,
// unknown internal actor, missing effective permissions) so callers don't
// mistake a real failure for a denial. Internal actors that
// RequirePermission would allow report true. Auth, internal-actor, and
// fail-closed handling match RequirePermission exactly.
func HasPermission(ctx context.Context, key string, rc authz.ResourceContext) (bool, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return false, fleeterror.NewUnauthenticatedError("authentication required")
	}

	if info.Actor != "" {
		switch info.Actor {
		case session.ActorScheduler, session.ActorCurtailment, session.ActorRolloutEnforcement:
			return true, nil
		default:
			return false, fleeterror.NewInternalErrorf(
				"authz: unknown internal actor %q; refusing to short-circuit RBAC",
				info.Actor,
			)
		}
	}

	eff := effectivePermissionsFromContext(ctx)
	if eff == nil {
		return false, fleeterror.NewInternalError(
			"authz: effective permissions missing from request context; auth interceptor wiring is broken",
		)
	}
	return eff.Has(key, rc), nil
}

func HasOrgWidePermission(ctx context.Context, key string) (bool, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return false, fleeterror.NewUnauthenticatedError("authentication required")
	}

	if info.Actor != "" {
		switch info.Actor {
		case session.ActorScheduler, session.ActorCurtailment, session.ActorRolloutEnforcement:
			return true, nil
		default:
			return false, fleeterror.NewInternalErrorf(
				"authz: unknown internal actor %q; refusing to short-circuit RBAC",
				info.Actor,
			)
		}
	}

	eff := effectivePermissionsFromContext(ctx)
	if eff == nil {
		return false, fleeterror.NewInternalError(
			"authz: effective permissions missing from request context; auth interceptor wiring is broken",
		)
	}
	return eff.HasOrgWide(key), nil
}

// LegacyMinerScope returns the conventional miner exception for mixed inventory.
func LegacyMinerScope(ctx context.Context) (bool, []int64) {
	return effectivePermissionsFromContext(ctx).LegacyMinerScope()
}

// BindAuthorizedSiteScope projects key's current site coverage into the
// request context so domain services can revalidate locked resources before a
// write. Callers must perform their normal permission gate before binding.
func BindAuthorizedSiteScope(ctx context.Context, key string) (context.Context, error) {
	orgWide, sites, err := SiteScopeForPermission(ctx, key)
	if err != nil {
		return nil, err
	}
	return authz.WithAuthorizedSiteScope(ctx, authz.AuthorizedSiteScope{
		OrgWide: orgWide,
		SiteIDs: sites,
	}), nil
}

// SiteScopeForPermission projects the caller's site-level authority for
// key into a store-consumable filter shape — see
// authz.EffectivePermissions.SiteScopeFor for the orgWide/denylist vs
// allowlist contract. List handlers use it to push the caller's
// readable-site set into the SQL query instead of fetching every row
// and dropping unreadable ones per-item.
//
// Allowlisted internal actors report (true, nil, nil) — org-wide, no
// exclusions — matching the RequirePermission short-circuit. Auth and
// fail-closed handling match RequirePermission exactly.
func SiteScopeForPermission(ctx context.Context, key string) (orgWide bool, sites []int64, err error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return false, nil, fleeterror.NewUnauthenticatedError("authentication required")
	}

	if info.Actor != "" {
		switch info.Actor {
		case session.ActorScheduler, session.ActorCurtailment, session.ActorRolloutEnforcement:
			return true, nil, nil
		default:
			return false, nil, fleeterror.NewInternalErrorf(
				"authz: unknown internal actor %q; refusing to short-circuit RBAC",
				info.Actor,
			)
		}
	}

	eff := effectivePermissionsFromContext(ctx)
	if eff == nil {
		return false, nil, fleeterror.NewInternalError(
			"authz: effective permissions missing from request context; auth interceptor wiring is broken",
		)
	}
	orgWide, sites = eff.SiteScopeFor(key)
	return orgWide, sites, nil
}

// RequireAnyPermission gates a handler on the caller holding at least
// one of the named permission keys against the supplied resource
// context. Use it sparingly — for read-only RPCs whose information is
// legitimately useful to multiple permission holders (e.g.
// AuthzService.ListRoles, needed by both role:manage holders for
// editing and user:manage holders for picking an assignment role when
// creating a team member).
//
// keys must be non-empty. The first key is treated as the "primary"
// gate for error messaging — a denial reports the primary key so the
// existing structured-payload contract stays stable for clients that
// already key off the original permission. Authentication, fail-closed,
// and internal-actor handling match RequirePermission exactly.
func RequireAnyPermission(ctx context.Context, keys []string, rc authz.ResourceContext) (*session.Info, error) {
	if len(keys) == 0 {
		// Programming error — surface as Internal so a misuse fails
		// closed rather than silently allowing.
		return nil, fleeterror.NewInternalError(
			"authz: RequireAnyPermission called with no keys; refusing to short-circuit RBAC",
		)
	}

	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewUnauthenticatedError("authentication required")
	}

	// Same allowlisted internal-actor short-circuit as RequirePermission.
	if info.Actor != "" {
		switch info.Actor {
		case session.ActorScheduler, session.ActorCurtailment, session.ActorRolloutEnforcement:
			return info, nil
		default:
			return nil, fleeterror.NewInternalErrorf(
				"authz: unknown internal actor %q; refusing to short-circuit RBAC",
				info.Actor,
			)
		}
	}

	eff := effectivePermissionsFromContext(ctx)
	if eff == nil {
		return nil, fleeterror.NewInternalError(
			"authz: effective permissions missing from request context; auth interceptor wiring is broken",
		)
	}

	for _, key := range keys {
		if eff.Has(key, rc) {
			return info, nil
		}
	}
	return nil, permissionDeniedError(keys[0], rc)
}

// permissionDeniedError builds a Connect PermissionDenied error whose
// body is this structured payload:
//
//	{"required": "<permission_key>", "scope": {"site_id": <N>}}
//
// The scope sub-object reflects the caller's ResourceContext: a nil
// SiteID produces an empty object so the response shape is consistent
// for both org-scoped and site-scoped requests.
func permissionDeniedError(key string, rc authz.ResourceContext) error {
	payload := struct {
		Required string         `json:"required"`
		Scope    map[string]any `json:"scope"`
	}{
		Required: key,
		Scope:    scopeMap(rc),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		// json.Marshal on this concrete shape can't fail in practice
		// (no unsupported types). Fall back to a plain message rather
		// than panic so a future refactor doesn't crash the gate.
		return fleeterror.NewForbiddenError("permission denied")
	}
	return fleeterror.NewForbiddenError(string(body))
}

func scopeMap(rc authz.ResourceContext) map[string]any {
	out := map[string]any{}
	if rc.SiteID != nil {
		out["site_id"] = *rc.SiteID
	}
	return out
}

// SessionClientPermissions returns the current browser caller's UI permissions.
func SessionClientPermissions(ctx context.Context) (*authz.EffectivePermissions, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewUnauthenticatedError("authentication required")
	}
	if info.AuthMethod != session.AuthMethodSession || info.Actor != "" || info.UserID <= 0 || info.SessionDatabaseID <= 0 {
		return nil, fleeterror.NewForbiddenError("browser session required")
	}
	eff := effectivePermissionsFromContext(ctx)
	if eff == nil {
		return nil, fleeterror.NewInternalError("effective permissions missing from request context")
	}
	return eff, nil
}
