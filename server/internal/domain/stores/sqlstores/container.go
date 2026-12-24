package sqlstores

import (
	"context"
	"database/sql"

	"github.com/block/proto-fleet/server/generated/sqlc"
)

type SQLContainerStore struct{ SQLTransactor }

func NewSQLContainerStore(db *sql.DB) *SQLContainerStore {
	return &SQLContainerStore{SQLTransactor: *NewSQLTransactor(db)}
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
func (s *SQLContainerStore) LockModuleRenameSite(ctx context.Context, orgID, siteID int64) error {
	_, err := s.GetQueries(ctx).LockModuleRenameSite(ctx, sqlc.LockModuleRenameSiteParams{OrgID: orgID, SiteID: siteID})
	return err
}
func (s *SQLContainerStore) RenameContainerModule(ctx context.Context, params sqlc.RenameContainerModuleParams) (int64, error) {
	return s.GetQueries(ctx).RenameContainerModule(ctx, params)
}
