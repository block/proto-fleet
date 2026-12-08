package poolconfigurations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
)

// SetDefault changes future lifecycle policy without modifying equipment.
func (r *Repository) SetDefault(ctx context.Context, q sqlc.Querier, scope Scope, id string, expectedVersion int64) error {
	if err := scope.validate(); err != nil {
		return err
	}
	if _, err := q.LockPoolConfigurationImportOrganization(ctx, scope.OrganizationID); err != nil {
		return storageError(err)
	}
	c, err := q.LockPoolConfiguration(ctx, sqlc.LockPoolConfigurationParams{OrganizationID: scope.OrganizationID, AccountID: scope.account(), ConfigurationID: id})
	if err != nil {
		return storageError(err)
	}
	if c.Archived || c.Version != expectedVersion {
		return fleeterror.NewFailedPreconditionError("configuration changed; refresh and try again")
	}
	if c.IsDefault {
		return nil
	}
	if err := q.ClearPoolConfigurationDefault(ctx, sqlc.ClearPoolConfigurationDefaultParams{OrganizationID: scope.OrganizationID, AccountID: scope.account()}); err != nil {
		return storageError(err)
	}
	return q.SetPoolConfigurationDefault(ctx, sqlc.SetPoolConfigurationDefaultParams{OrganizationID: scope.OrganizationID, AccountID: scope.account(), ConfigurationID: id})
}

func (s *Service) SetDefault(ctx context.Context, accountID, id string, version int64) error {
	_, err := withAuthority(ctx, s, accountID, Manage, func(q sqlc.Querier, p Principal) (struct{}, error) {
		if isAccountKey(ctx) {
			return struct{}{}, accountKeyDefaultError()
		}
		if err := s.repository.SetDefault(ctx, q, p.Scope, id, version); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, configurationAudit(ctx, q, p, EventSetDefault, id, "")
	})
	return err
}

// HasDefault reports whether the account has a default configuration. Fleet
// applies that configuration to equipment that the account receives.
func (s *Service) HasDefault(ctx context.Context, accountID string) (bool, error) {
	return withAuthority(ctx, s, accountID, Read, func(q sqlc.Querier, p Principal) (bool, error) {
		id, err := defaultConfigurationID(ctx, q, p.Scope)
		return id != "", err
	})
}

// The default pool receives work from newly admitted equipment, so account keys
// cannot select, move, clear or edit it, even with pool-management capability.
func accountKeyDefaultError() error {
	return fleeterror.NewForbiddenError("only an interactive user session can change the default pool configuration")
}

func requireInteractiveDefaultEdit(ctx context.Context, q sqlc.Querier, p Principal, reviewID string) error {
	if !isAccountKey(ctx) {
		return nil
	}
	if _, err := q.LockPoolConfigurationImportOrganization(ctx, p.Scope.OrganizationID); err != nil {
		return storageError(err)
	}
	review, err := q.LockPoolConfigurationReview(ctx, sqlc.LockPoolConfigurationReviewParams{OrganizationID: p.Scope.OrganizationID, AccountID: p.Scope.account(), ActorID: p.ActorID, ReviewID: reviewID})
	if err != nil {
		return storageError(err)
	}
	if review.SavedVersion.Valid || !review.SettingsChanged {
		return nil
	}
	defaultID, err := defaultConfigurationID(ctx, q, p.Scope)
	if err != nil {
		return err
	}
	if review.ConfigurationID == defaultID {
		return accountKeyDefaultError()
	}
	return nil
}

// The organization lock orders this read with concurrent default changes.
func lockedDefaultConfigurationID(ctx context.Context, q sqlc.Querier, scope Scope) (string, error) {
	if _, err := q.LockPoolConfigurationImportOrganization(ctx, scope.OrganizationID); err != nil {
		return "", storageError(err)
	}
	return defaultConfigurationID(ctx, q, scope)
}

func defaultConfigurationID(ctx context.Context, q sqlc.Querier, scope Scope) (string, error) {
	current, err := q.GetDefaultPoolConfiguration(ctx, sqlc.GetDefaultPoolConfigurationParams{OrganizationID: scope.OrganizationID, AccountID: scope.account()})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", storageError(err)
	}
	return current.ConfigurationID, nil
}

func isAccountKey(ctx context.Context) bool {
	info, err := session.GetInfo(ctx)
	return err == nil && info.AccountKey
}
