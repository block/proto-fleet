package devicewrite

import (
	"context"
	"testing"

	"connectrpc.com/authn"
	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/devicewrite/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/stretchr/testify/require"
)

func recoverySession() *session.Info {
	return &session.Info{Role: "Super Admin", AuthMethod: session.AuthMethodSession, UserID: 1, SessionDatabaseID: 1, OrganizationID: 1}
}

func TestRecoveryRequiresPermissionAndSession(t *testing.T) {
	for _, tc := range []struct {
		name        string
		info        func() *session.Info
		permissions bool
		siteOnly    bool
		narrowed    bool
	}{
		{name: "custom role without permission", info: recoverySession},
		{name: "built-in name without permission", info: func() *session.Info { i := recoverySession(); i.Role = "SUPER_ADMIN"; return i }},
		{name: "API key with permission", permissions: true, info: func() *session.Info { i := recoverySession(); i.AuthMethod = session.AuthMethodAPIKey; return i }},
		{name: "internal actor with permission", permissions: true, info: func() *session.Info { i := recoverySession(); i.Actor = session.ActorScheduler; return i }},
		{name: "missing user", permissions: true, info: func() *session.Info { i := recoverySession(); i.UserID = 0; return i }},
		{name: "missing session", permissions: true, info: func() *session.Info { i := recoverySession(); i.SessionDatabaseID = 0; return i }},
		{name: "site-only permission", siteOnly: true, info: recoverySession},
		{name: "org permission narrowed at a site", narrowed: true, info: recoverySession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := handlerstest.CtxWithPermissions(t, 1)
			if tc.permissions {
				ctx = handlerstest.CtxWithPermissions(t, 1, "devicewrite:recover")
			}
			if tc.siteOnly {
				ctx = handlerstest.CtxWithAssignments(t, 1, handlerstest.SiteAssignment(7, "devicewrite:recover"))
			}
			if tc.narrowed {
				ctx = handlerstest.CtxWithAssignments(t, 1, handlerstest.OrgAssignment("devicewrite:recover"), handlerstest.SiteAssignment(7))
			}
			ctx = authn.SetInfo(ctx, tc.info())
			h := NewHandler(nil)
			_, err := h.ListBlockingOperations(ctx, connect.NewRequest(&pb.ListBlockingOperationsRequest{}))
			require.True(t, fleeterror.IsForbiddenError(err), "%v", err)
			_, err = h.PreviewClear(ctx, connect.NewRequest(&pb.PreviewClearRequest{}))
			require.True(t, fleeterror.IsForbiddenError(err), "%v", err)
			_, err = h.ClearBlockingOperation(ctx, connect.NewRequest(&pb.ClearBlockingOperationRequest{}))
			require.True(t, fleeterror.IsForbiddenError(err), "%v", err)
		})
	}
}

func TestRecoveryAllowsCustomRoleWithPermission(t *testing.T) {
	ctx := authn.SetInfo(handlerstest.CtxWithPermissions(t, 1, "devicewrite:recover"), recoverySession())
	_, err := requireOperator(ctx)
	require.NoError(t, err)
	h := NewHandler(nil)
	_, err = h.ListBlockingOperations(ctx, connect.NewRequest(&pb.ListBlockingOperationsRequest{PageSize: -1}))
	require.True(t, fleeterror.IsInvalidArgumentError(err))
	_, err = h.PreviewClear(ctx, connect.NewRequest(&pb.PreviewClearRequest{}))
	require.True(t, fleeterror.IsInvalidArgumentError(err))
	// Valid input isolates the explicit risk-acceptance check.
	_, err = h.ClearBlockingOperation(ctx, connect.NewRequest(&pb.ClearBlockingOperationRequest{
		AttemptId:                "11111111-1111-4111-8111-111111111111",
		PreviewToken:             "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		AcceptLateCompletionRisk: false,
	}))
	require.True(t, fleeterror.IsInvalidArgumentError(err))
	require.ErrorContains(t, err, "confirm the risk of late completion")
}

func TestRecoveryRequiresAuthentication(t *testing.T) {
	_, err := requireOperator(context.Background())
	require.True(t, fleeterror.IsAuthenticationError(err))
}
