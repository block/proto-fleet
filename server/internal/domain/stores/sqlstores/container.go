package sqlstores

import (
	"context"
	"database/sql"

	"github.com/block/proto-fleet/server/generated/sqlc"
)

type SQLContainerStore struct{ SQLConnectionManager }

func NewSQLContainerStore(db *sql.DB) *SQLContainerStore {
	return &SQLContainerStore{NewSQLConnectionManager(db)}
}
func (s *SQLContainerStore) ListContainerPlacements(ctx context.Context, orgID int64) ([]sqlc.ListContainerPlacementsRow, error) {
	return s.GetQueries(ctx).ListContainerPlacements(ctx, orgID)
}
func (s *SQLContainerStore) ListContainers(ctx context.Context, params sqlc.ListContainersParams) ([]sqlc.ListContainersRow, error) {
	return s.GetQueries(ctx).ListContainers(ctx, params)
}
func (s *SQLContainerStore) RenameContainer(ctx context.Context, params sqlc.RenameContainerParams) (string, error) {
	return s.GetQueries(ctx).RenameContainer(ctx, params)
}
func (s *SQLContainerStore) GetContainerModuleSite(ctx context.Context, params sqlc.GetContainerModuleSiteParams) (sql.NullInt64, error) {
	return s.GetQueries(ctx).GetContainerModuleSite(ctx, params)
}
func (s *SQLContainerStore) RenameContainerModule(ctx context.Context, params sqlc.RenameContainerModuleParams) (int64, error) {
	return s.GetQueries(ctx).RenameContainerModule(ctx, params)
}
