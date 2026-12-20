package hostedaccounts_test

import (
	"testing"

	"connectrpc.com/authn"
	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/internal/domain/session"
	handler "github.com/block/proto-fleet/server/internal/handlers/hostedaccounts"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestReplacementHandlerRejectsAccountKeyWithoutInterceptor(t *testing.T) {
	ctx := authn.SetInfo(t.Context(), &session.Info{UserID: 1, OrganizationID: 1, AuthMethod: session.AuthMethodAPIKey, AccountKey: true})
	h := handler.NewHandler(nil, nil, nil, nil, nil, nil)
	_, err := h.ReplaceAccountHashboard(ctx, connect.NewRequest(&pb.ReplaceAccountHashboardRequest{AccountId: uuid.NewString()}))
	require.ErrorContains(t, err, "account administration requires session authentication")
}
