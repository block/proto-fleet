package authz

// BuiltinKey is the stable identifier code uses for a built-in role.
// Seeded values are stored in role.builtin_key so seed reordering or
// migration replays do not break references.
type BuiltinKey string

const (
	// BuiltinKeySuperAdmin denotes the immutable, fully reconciled
	// built-in. Its permission set is always AllPermissions().
	BuiltinKeySuperAdmin BuiltinKey = "SUPER_ADMIN"

	// BuiltinKeyAdmin denotes the seed-once built-in for org admins.
	// Like every built-in, it cannot be modified through the authz
	// RPCs. Reconciliation writes its seed permissions when it creates
	// the role row and does not change them after that; see
	// BuiltinReconcileMode.
	BuiltinKeyAdmin BuiltinKey = "ADMIN"

	// BuiltinKeyFieldTech denotes the seed-once built-in shipped for
	// field technicians. Not editable through the RPCs; see
	// BuiltinReconcileMode for the reconciliation rule.
	BuiltinKeyFieldTech BuiltinKey = "FIELD_TECH"
)

// BuiltinReconcileMode controls what reconciliation does to a built-in
// role row that already exists. SUPER_ADMIN is the only role with
// mode=ReconcileFull: each boot adds the missing seed keys and removes
// the keys that are not in the seed formula. ADMIN and FIELD_TECH are
// ReconcileAdditive: reconciliation writes the seed keys when it
// creates the role row, and after that it does not add, remove, or
// restore keys. Thus a new catalog key reaches the ADMIN and FIELD_TECH
// roles of an existing organization only through a migration.
type BuiltinReconcileMode int

const (
	ReconcileFull BuiltinReconcileMode = iota
	ReconcileAdditive
)

// BuiltinRoleSpec is the in-code definition of a built-in role. The
// reconciler in reconcile.go applies these specs at every startup,
// according to the Mode of each spec.
type BuiltinRoleSpec struct {
	Key         BuiltinKey
	Name        string
	Description string
	Mode        BuiltinReconcileMode

	// SeedPermissions is the set of keys the reconciler writes when it
	// creates the role row. For ReconcileFull, each boot also adds the
	// missing keys and removes the keys outside this set. For
	// ReconcileAdditive, later boots do not change the role.
	SeedPermissions []string
}

// BuiltinRoles returns the canonical specs in display order. The
// returned slice is a fresh copy on every call.
func BuiltinRoles() []BuiltinRoleSpec {
	return []BuiltinRoleSpec{
		{
			Key:             BuiltinKeySuperAdmin,
			Name:            "SUPER_ADMIN",
			Description:     "Full system access. Cannot be modified.",
			Mode:            ReconcileFull,
			SeedPermissions: AllPermissions(),
		},
		{
			Key:             BuiltinKeyAdmin,
			Name:            "ADMIN",
			Description:     "Org admin. Built-in role; cannot be modified.",
			Mode:            ReconcileAdditive,
			SeedPermissions: adminSeedPermissions(),
		},
		{
			Key:             BuiltinKeyFieldTech,
			Name:            "FIELD_TECH",
			Description:     "Field tech. Read fleet data, blink the locator LED, download logs, manage racks. Built-in role; cannot be modified.",
			Mode:            ReconcileAdditive,
			SeedPermissions: fieldTechSeedPermissions(),
		},
	}
}

// adminSeedPermissions is the formula AllPermissions() − {role:manage,
// instance:update, serverlog:read, controller:software_update, devicewrite:recover}. ADMIN holds user:read for the team roster and
// user:manage to mutate non-elevated users. role:manage is excluded
// for two compounding reasons: it can grant arbitrary permissions (so
// it's the catalog's ultimate authority key), and the privilege-parity
// check in the auth domain layer (see RequireCallerCanManageTarget)
// uses *org-scope role:manage* as the bypass for peer-tier management
// — only callers who hold it can mutate a target whose permissions
// equal their own. Without that gate, ADMIN could create new ADMINs
// (the target's seed equals the caller's) and walk away with the new
// account's temp password. instance:update is excluded because the
// release channel and server upgrades affect the whole instance, not
// just the admin's own org, so it stays reserved for SUPER_ADMIN.
//
// Computed from the catalog so adding a new permission in catalog.go
// automatically grows the seed for *new* orgs; seed-formula changes
// that need to reach existing orgs ship as explicit one-off migrations
// (see migrations/000060_backfill_admin_user_manage.up.sql for the
// user:read/user:manage backfill).
func adminSeedPermissions() []string {
	excluded := map[string]bool{
		PermRoleManage:     true,
		PermInstanceUpdate: true,
		// The server log buffer contains records from all organizations.
		PermServerlogRead: true,
		// Updating controller software stops mining on the container, so it is
		// granted deliberately through a custom role (SUPER_ADMIN holds it).
		PermControllerSoftwareUpdate: true,
		// Clearing waits accepts late device completion risk; grant it explicitly.
		PermDeviceWriteRecover: true,
	}
	all := AllPermissions()
	out := make([]string, 0, len(all))
	for _, key := range all {
		if !excluded[key] {
			out = append(out, key)
		}
	}
	return out
}

// fieldTechSeedPermissions is an explicit set. Unlike ADMIN, catalog
// growth does NOT widen the FIELD_TECH seed. A release that changes
// this list changes the seed for new organizations only. The role
// cannot be edited and reconciliation does not change it, so an
// existing organization gets the change only through a migration.
func fieldTechSeedPermissions() []string {
	return []string{
		PermFleetRead,
		PermMinerRead,
		PermMinerBlinkLED,
		PermMinerDownloadLogs,
		PermRackRead,
		PermRackManage,
		PermMaintenanceRead,
		PermMaintenanceManage,
	}
}
