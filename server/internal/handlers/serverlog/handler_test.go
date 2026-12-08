package serverlog

import (
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	pb "github.com/block/proto-fleet/server/generated/grpc/serverlog/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/block/proto-fleet/server/internal/infrastructure/logging"
)

func TestListServerLogs_BuiltinRoles(t *testing.T) {
	for _, role := range authz.BuiltinRoles() {
		t.Run(string(role.Key), func(t *testing.T) {
			buffer := logging.NewBuffer(1, slog.LevelInfo)
			ctx := handlerstest.CtxWithPermissions(t, 1, role.SeedPermissions...)
			response, err := NewHandler(buffer).ListServerLogs(ctx, connect.NewRequest(&pb.ListServerLogsRequest{}))

			if role.Key == authz.BuiltinKeySuperAdmin {
				require.NoError(t, err)
				require.NotNil(t, response)
				return
			}

			var denied fleeterror.FleetError
			require.ErrorAs(t, err, &denied)
			require.Equal(t, connect.CodePermissionDenied, denied.GRPCCode)
			require.Nil(t, response)
		})
	}
}

func TestListServerLogs_ExplicitGrant(t *testing.T) {
	buffer := logging.NewBuffer(1, slog.LevelInfo)
	ctx := handlerstest.CtxWithPermissions(t, 1, authz.PermServerlogRead)
	response, err := NewHandler(buffer).ListServerLogs(ctx, connect.NewRequest(&pb.ListServerLogsRequest{}))
	require.NoError(t, err)
	require.NotNil(t, response)
}
