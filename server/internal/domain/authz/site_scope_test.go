package authz

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthorizedSiteScopeAllowsOrgAndSiteResources(t *testing.T) {
	t.Run("org-wide scope excludes narrowed sites but retains unassigned resources", func(t *testing.T) {
		scope := AuthorizedSiteScope{OrgWide: true, SiteIDs: []int64{7, 9}}
		assert.True(t, scope.Allows(nil))
		assert.True(t, scope.Allows(int64Pointer(8)))
		assert.False(t, scope.Allows(int64Pointer(7)))
	})

	t.Run("site allowlist excludes unassigned and other sites", func(t *testing.T) {
		scope := AuthorizedSiteScope{SiteIDs: []int64{7, 9}}
		assert.False(t, scope.Allows(nil))
		assert.True(t, scope.Allows(int64Pointer(9)))
		assert.False(t, scope.Allows(int64Pointer(8)))
	})

	t.Run("context round trip", func(t *testing.T) {
		want := AuthorizedSiteScope{OrgWide: true, SiteIDs: []int64{7}}
		got, ok := AuthorizedSiteScopeFromContext(WithAuthorizedSiteScope(t.Context(), want))
		require.True(t, ok)
		assert.Equal(t, want, got)
	})
}

func TestAuthorizedSiteScopeIntersect(t *testing.T) {
	tests := []struct {
		name string
		a, b AuthorizedSiteScope
		want AuthorizedSiteScope
	}{
		{
			name: "two org-wide scopes deny the sites either narrows away",
			a:    AuthorizedSiteScope{OrgWide: true, SiteIDs: []int64{9, 7}},
			b:    AuthorizedSiteScope{OrgWide: true, SiteIDs: []int64{7, 3}},
			want: AuthorizedSiteScope{OrgWide: true, SiteIDs: []int64{3, 7, 9}},
		},
		{
			name: "an allowlist keeps only the sites the org-wide scope still covers",
			a:    AuthorizedSiteScope{OrgWide: true, SiteIDs: []int64{7}},
			b:    AuthorizedSiteScope{SiteIDs: []int64{7, 9}},
			want: AuthorizedSiteScope{SiteIDs: []int64{9}},
		},
		{
			name: "two allowlists keep the shared sites",
			a:    AuthorizedSiteScope{SiteIDs: []int64{7, 9}},
			b:    AuthorizedSiteScope{SiteIDs: []int64{9, 11}},
			want: AuthorizedSiteScope{SiteIDs: []int64{9}},
		},
		{
			name: "disjoint allowlists cover nothing",
			a:    AuthorizedSiteScope{SiteIDs: []int64{7}},
			b:    AuthorizedSiteScope{SiteIDs: []int64{9}},
			want: AuthorizedSiteScope{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.a.Intersect(tt.b))
			assert.Equal(t, tt.want, tt.b.Intersect(tt.a))
		})
	}
}

func int64Pointer(value int64) *int64 { return &value }
