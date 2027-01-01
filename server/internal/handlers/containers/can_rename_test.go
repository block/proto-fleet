package containers_test

import (
	"testing"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/handlers/containers"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/stretchr/testify/require"
)

func TestCanRename(t *testing.T) {
	const (
		orgID   = int64(1)
		siteID  = int64(10)
		otherID = int64(20)
	)
	read := []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead}
	rename := append(append([]string{}, read...), authz.PermMinerRename)
	atSite := &pb.Container{Site: &commonpb.ResourceRef{Id: siteID}}
	unassigned := &pb.Container{}

	for _, tc := range []struct {
		name        string
		container   *pb.Container
		assignments []authz.Assignment
		want        bool
	}{
		{
			name:      "no assignments",
			container: atSite,
		},
		{
			name:        "site-only rename grant",
			container:   atSite,
			assignments: []authz.Assignment{handlerstest.OrgAssignment(read...), handlerstest.SiteAssignment(siteID, rename...)},
			want:        true,
		},
		{
			name:        "org rename denied by site read-only override",
			container:   atSite,
			assignments: []authz.Assignment{handlerstest.OrgAssignment(rename...), handlerstest.SiteAssignment(siteID, read...)},
			want:        false,
		},
		{
			name:        "other site rename grant does not apply",
			container:   atSite,
			assignments: []authz.Assignment{handlerstest.OrgAssignment(read...), handlerstest.SiteAssignment(otherID, rename...)},
			want:        false,
		},
		{
			name:        "org rename grant applies when no site override",
			container:   atSite,
			assignments: []authz.Assignment{handlerstest.OrgAssignment(rename...)},
			want:        true,
		},
		{
			name:        "site rename without read permissions is denied",
			container:   atSite,
			assignments: []authz.Assignment{handlerstest.SiteAssignment(siteID, authz.PermMinerRename)},
			want:        false,
		},
		{
			name:        "unassigned container requires org grant",
			container:   unassigned,
			assignments: []authz.Assignment{handlerstest.OrgAssignment(read...), handlerstest.SiteAssignment(siteID, rename...)},
			want:        false,
		},
		{
			name:        "unassigned container allows org rename grant",
			container:   unassigned,
			assignments: []authz.Assignment{handlerstest.OrgAssignment(rename...)},
			want:        true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := handlerstest.CtxWithAssignments(t, orgID, tc.assignments...)
			require.Equal(t, tc.want, containers.CanRename(ctx, tc.container))
		})
	}
}
