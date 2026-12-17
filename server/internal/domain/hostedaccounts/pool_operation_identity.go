package hostedaccounts

import (
	"context"

	"connectrpc.com/authn"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/domain/session"
)

// WithPoolOperationIdentity restores the credential that authorized durable work.
// The stored key ID is not a grant: every equipment admission rechecks the key.
func WithPoolOperationIdentity(ctx context.Context, q sqlc.Querier, orgID, actorID int64, accountID, operationID string) (context.Context, error) {
	key, err := q.GetPoolOperationKey(ctx, sqlc.GetPoolOperationKeyParams{OrganizationID: orgID, OperationID: operationID})
	if err != nil {
		return ctx, err
	}
	info := &session.Info{UserID: actorID, OrganizationID: orgID, AuthMethod: session.AuthMethodSession}
	if key.Valid {
		info.AuthMethod = session.AuthMethodAPIKey
		info.AccountKey = true
		info.APIKeyDatabaseID = key.Int64
		ctx = poolconfigurations.WithPortalEquipment(ctx)
		ctx, err = WithMachineScope(ctx, accountID, MachineCapabilities)
		if err != nil {
			return ctx, err
		}
	}
	ctx = authn.SetInfo(ctx, info)
	if accountID != "" {
		return WithRequestAccountID(ctx, accountID)
	}
	return ctx, nil
}
