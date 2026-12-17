package devicewrite

import (
	"context"
	"testing"

	"connectrpc.com/authn"
	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/devicewrite/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/stretchr/testify/require"
)

func TestRecoveryRequiresSuperAdminSession(t *testing.T) {
	for _, tc := range []struct {
		name, role string
		method     session.AuthMethod
	}{
		{"admin", "ADMIN", session.AuthMethodSession},
		{"viewer", "VIEWER", session.AuthMethodSession},
		{"super admin API key", "SUPER_ADMIN", session.AuthMethodAPIKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := authn.SetInfo(context.Background(), &session.Info{Role: tc.role, AuthMethod: tc.method, UserID: 1, SessionDatabaseID: 1, OrganizationID: 1})
			h := NewHandler(nil)
			_, err := h.ListBlockingOperations(ctx, connect.NewRequest(&pb.ListBlockingOperationsRequest{}))
			require.True(t, fleeterror.IsForbiddenError(err))
			_, err = h.PreviewClear(ctx, connect.NewRequest(&pb.PreviewClearRequest{}))
			require.True(t, fleeterror.IsForbiddenError(err))
			_, err = h.ClearBlockingOperation(ctx, connect.NewRequest(&pb.ClearBlockingOperationRequest{}))
			require.True(t, fleeterror.IsForbiddenError(err))
		})
	}
}
func TestClearRequiresExplicitRiskAcceptance(t *testing.T) {
	ctx := authn.SetInfo(context.Background(), &session.Info{Role: "SUPER_ADMIN", AuthMethod: session.AuthMethodSession, UserID: 1, SessionDatabaseID: 1, OrganizationID: 1})
	_, err := NewHandler(nil).ClearBlockingOperation(ctx, connect.NewRequest(&pb.ClearBlockingOperationRequest{}))
	require.True(t, fleeterror.IsInvalidArgumentError(err))
}
