package auth

import (
	"context"
	"testing"

	"connectrpc.com/authn"
	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/auth/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/stretchr/testify/require"
)

func TestGetSessionPermissions(t *testing.T) {
	ctx := handlerstest.CtxWithPermissions(t, 1, authz.PermDeviceWriteRecover)
	info := &session.Info{UserID: 1, OrganizationID: 1, SessionDatabaseID: 2, AuthMethod: session.AuthMethodSession}
	ctx = authn.SetInfo(ctx, info)
	h := NewHandler(nil)
	response, err := h.GetSessionPermissions(ctx, connect.NewRequest(&pb.GetSessionPermissionsRequest{}))
	require.NoError(t, err)
	require.Equal(t, []string{authz.PermDeviceWriteRecover}, response.Msg.Permissions)
	require.Empty(t, response.Msg.SitePermissions)

	ctx = authn.SetInfo(handlerstest.CtxWithAssignments(t, 1,
		handlerstest.OrgAssignment(authz.PermDeviceWriteRecover, authz.PermMinerRead), handlerstest.SiteAssignment(7)), info)
	response, err = h.GetSessionPermissions(ctx, connect.NewRequest(&pb.GetSessionPermissionsRequest{}))
	require.NoError(t, err)
	require.Equal(t, []string{authz.PermMinerRead}, response.Msg.Permissions)
	require.Contains(t, response.Msg.SitePermissions, int64(7))
	require.Empty(t, response.Msg.SitePermissions[7].Permissions)

	ctx = authn.SetInfo(handlerstest.CtxWithAssignments(t, 1,
		handlerstest.SiteAssignment(7, authz.PermSiteRead, authz.PermFleetRead),
		handlerstest.SiteAssignment(7, authz.PermMinerRename, authz.PermMinerRead),
		handlerstest.SiteAssignment(8, authz.PermSiteRead)), info)
	response, err = h.GetSessionPermissions(ctx, connect.NewRequest(&pb.GetSessionPermissionsRequest{}))
	require.NoError(t, err)
	require.Empty(t, response.Msg.Permissions)
	require.Len(t, response.Msg.SitePermissions, 2)
	require.Equal(t, []string{authz.PermFleetRead, authz.PermMinerRead, authz.PermMinerRename, authz.PermSiteRead}, response.Msg.SitePermissions[7].Permissions)
	require.Equal(t, []string{authz.PermSiteRead}, response.Msg.SitePermissions[8].Permissions)

	for _, denied := range []context.Context{
		context.Background(),
		authn.SetInfo(context.Background(), info), // Missing permission context must fail closed.
		authn.SetInfo(ctx, &session.Info{UserID: 1, AuthMethod: session.AuthMethodAPIKey}),
		authn.SetInfo(ctx, &session.Info{UserID: 1, SessionDatabaseID: 2, AuthMethod: session.AuthMethodSession, Actor: session.ActorScheduler}),
	} {
		_, err = h.GetSessionPermissions(denied, connect.NewRequest(&pb.GetSessionPermissionsRequest{}))
		require.Error(t, err)
	}
}
