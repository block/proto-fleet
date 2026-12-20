package authz_test

import (
	"testing"

	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/stretchr/testify/require"
)

func TestClientKeysRecoveryRequiresOrgWideAuthority(t *testing.T) {
	siteID := int64(7)
	for _, tc := range []struct {
		name        string
		assignments []authz.Assignment
		want        []string
	}{
		{"org recovery", []authz.Assignment{{ScopeType: authz.ScopeOrg, Permissions: []string{authz.PermDeviceWriteRecover}}}, []string{authz.PermDeviceWriteRecover}},
		{"site recovery", []authz.Assignment{{ScopeType: authz.ScopeSite, SiteID: &siteID, Permissions: []string{authz.PermDeviceWriteRecover}}}, nil},
		{"narrowed recovery preserves other default permissions", []authz.Assignment{
			{ScopeType: authz.ScopeOrg, Permissions: []string{authz.PermDeviceWriteRecover, authz.PermMinerRead}},
			{ScopeType: authz.ScopeSite, SiteID: &siteID},
		}, []string{authz.PermMinerRead}},
		{"site retains recovery", []authz.Assignment{
			{ScopeType: authz.ScopeOrg, Permissions: []string{authz.PermDeviceWriteRecover}},
			{ScopeType: authz.ScopeSite, SiteID: &siteID, Permissions: []string{authz.PermDeviceWriteRecover}},
		}, []string{authz.PermDeviceWriteRecover}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eff := authz.NewEffectivePermissions(tc.assignments)
			before := eff.Keys()
			require.ElementsMatch(t, tc.want, eff.ClientKeys())
			require.Equal(t, before, eff.Keys(), "UI projection must not change authorization")
		})
	}
}
