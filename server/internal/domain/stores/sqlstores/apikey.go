package sqlstores

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
)

var _ interfaces.ApiKeyStore = &SQLApiKeyStore{}

// SQLApiKeyStore implements interfaces.ApiKeyStore using SQL database.
type SQLApiKeyStore struct {
	*SQLTransactor
}

// NewSQLApiKeyStore creates a new SQL-backed API key store.
func NewSQLApiKeyStore(conn *sql.DB) *SQLApiKeyStore {
	return &SQLApiKeyStore{
		SQLTransactor: NewSQLTransactor(conn),
	}
}

func (s *SQLApiKeyStore) getQueries(ctx context.Context) sqlc.Querier {
	return s.GetQueries(ctx)
}

func (s *SQLApiKeyStore) CreateApiKey(ctx context.Context, key *interfaces.ApiKey) error {
	if key.UserID == nil {
		return fleeterror.NewInvalidArgumentError("user api key requires user_id")
	}
	return s.getQueries(ctx).CreateApiKey(ctx, sqlc.CreateApiKeyParams{
		KeyID:          key.KeyID,
		Name:           key.Name,
		Prefix:         key.Prefix,
		KeyHash:        key.KeyHash,
		UserID:         sql.NullInt64{Int64: *key.UserID, Valid: true},
		SubjectKind:    string(key.SubjectKind),
		OrganizationID: key.OrganizationID,
		CreatedAt:      key.CreatedAt,
		ExpiresAt:      ptrToNullTime(key.ExpiresAt),
	})
}

func (s *SQLApiKeyStore) CreateFleetNodeApiKey(ctx context.Context, key *interfaces.ApiKey) error {
	if key.FleetNodeID == nil {
		return fleeterror.NewInvalidArgumentError("fleet node api key requires fleet_node_id")
	}
	return s.getQueries(ctx).CreateFleetNodeApiKey(ctx, sqlc.CreateFleetNodeApiKeyParams{
		KeyID:          key.KeyID,
		Name:           key.Name,
		Prefix:         key.Prefix,
		KeyHash:        key.KeyHash,
		FleetNodeID:    sql.NullInt64{Int64: *key.FleetNodeID, Valid: true},
		OrganizationID: key.OrganizationID,
		CreatedAt:      key.CreatedAt,
		ExpiresAt:      ptrToNullTime(key.ExpiresAt),
	})
}

func (s *SQLApiKeyStore) GetApiKeyByHash(ctx context.Context, keyHash string) (*interfaces.ApiKey, error) {
	row, err := s.getQueries(ctx).GetApiKeyByHash(ctx, keyHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fleeterror.NewNotFoundError("api key not found")
		}
		return nil, err
	}

	return &interfaces.ApiKey{
		ID:                row.ID,
		KeyID:             row.KeyID,
		Name:              row.Name,
		Prefix:            row.Prefix,
		KeyHash:           row.KeyHash,
		SubjectKind:       interfaces.ApiKeySubjectKind(row.SubjectKind),
		UserID:            nullInt64ToPtr(row.UserID),
		FleetNodeID:       nullInt64ToPtr(row.FleetNodeID),
		OrganizationID:    row.OrganizationID,
		CreatedAt:         row.CreatedAt,
		ExpiresAt:         nullTimeToPtr(row.ExpiresAt),
		RevokedAt:         nullTimeToPtr(row.RevokedAt),
		LastUsedAt:        nullTimeToPtr(row.LastUsedAt),
		CreatedByUsername: row.CreatedByUsername,
	}, nil
}

// ListApiKeysByOrganization returns non-revoked user-owned keys for the org.
// FleetNode-owned keys are intentionally excluded; fleet nodes are listed via
// the fleet node admin service.
func (s *SQLApiKeyStore) ListApiKeysByOrganization(ctx context.Context, orgID int64) ([]interfaces.ApiKey, error) {
	rows, err := s.getQueries(ctx).ListApiKeysByOrganization(ctx, orgID)
	if err != nil {
		return nil, err
	}

	keys := make([]interfaces.ApiKey, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, interfaces.ApiKey{
			ID:                row.ID,
			KeyID:             row.KeyID,
			Name:              row.Name,
			Prefix:            row.Prefix,
			SubjectKind:       interfaces.ApiKeySubjectKindUser,
			UserID:            nullInt64ToPtr(row.UserID),
			OrganizationID:    row.OrganizationID,
			CreatedAt:         row.CreatedAt,
			ExpiresAt:         nullTimeToPtr(row.ExpiresAt),
			RevokedAt:         nullTimeToPtr(row.RevokedAt),
			LastUsedAt:        nullTimeToPtr(row.LastUsedAt),
			CreatedByUsername: row.CreatedByUsername,
		})
	}
	return keys, nil
}

func (s *SQLApiKeyStore) RevokeApiKey(ctx context.Context, keyID string, orgID int64, revokedAt time.Time) (interfaces.RevokedAPIKey, error) {
	var key interfaces.RevokedAPIKey
	err := s.RunInTx(ctx, func(ctx context.Context) error {
		q := s.getQueries(ctx)
		row, err := q.RevokeApiKey(ctx, sqlc.RevokeApiKeyParams{
			RevokedAt:      sql.NullTime{Time: revokedAt, Valid: true},
			KeyID:          keyID,
			OrganizationID: orgID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return fleeterror.NewNotFoundError("api key not found or already revoked")
		}
		if err != nil {
			return err
		}
		if row.FleetNodeID.Valid {
			// A separate statement sees credential writes that committed while
			// the revocation waited to lock the key.
			if err := q.DeleteFleetNodeCredentialsByAPIKey(ctx, sqlc.DeleteFleetNodeCredentialsByAPIKeyParams{
				FleetNodeID: row.FleetNodeID.Int64,
				ApiKeyID:    row.ID,
			}); err != nil {
				return err
			}
		}
		key = interfaces.RevokedAPIKey{
			ID:             row.ID,
			FleetNodeID:    nullInt64ToPtr(row.FleetNodeID),
			AlreadyRevoked: row.AlreadyRevoked,
		}
		return nil
	})
	return key, err
}

func (s *SQLApiKeyStore) RevokeApiKeysByFleetNodeID(ctx context.Context, fleetNodeID, orgID int64, revokedAt time.Time) ([]string, error) {
	return s.getQueries(ctx).RevokeApiKeysByFleetNodeID(ctx, sqlc.RevokeApiKeysByFleetNodeIDParams{
		RevokedAt:      sql.NullTime{Time: revokedAt, Valid: true},
		FleetNodeID:    sql.NullInt64{Int64: fleetNodeID, Valid: true},
		OrganizationID: orgID,
	})
}

func (s *SQLApiKeyStore) UpdateApiKeyLastUsed(ctx context.Context, id int64, lastUsedAt time.Time) error {
	return s.getQueries(ctx).UpdateApiKeyLastUsed(ctx, sqlc.UpdateApiKeyLastUsedParams{
		LastUsedAt: sql.NullTime{Time: lastUsedAt, Valid: true},
		ID:         id,
	})
}
