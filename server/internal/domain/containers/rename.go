package containers

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/block/proto-fleet/server/generated/sqlc"
	activitymodels "github.com/block/proto-fleet/server/internal/domain/activity/models"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
)

// maxModuleNameLength matches the miner custom-name limit.
const maxModuleNameLength = 100

// ActivityLogger records operator actions. Logging is best effort.
type ActivityLogger interface {
	Log(ctx context.Context, event activitymodels.Event)
}

// WithActivity records module renames in the activity log.
func (s *Service) WithActivity(activity ActivityLogger) *Service {
	s.activity = activity
	return s
}

// RenameModule stores an operator name on the module record, which follows the
// physical module between positions. An empty name restores the computed
// position name. authorize receives the module's current site.
func (s *Service) RenameModule(ctx context.Context, moduleID int64, name string, authorize func(*int64) error) error {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxModuleNameLength {
		return fleeterror.NewInvalidArgumentErrorf("module name must be at most %d characters", maxModuleNameLength)
	}
	scope, err := s.store.GetContainerModuleScope(ctx, sqlc.GetContainerModuleScopeParams{ModuleID: moduleID, OrgID: info.OrganizationID})
	if errors.Is(err, sql.ErrNoRows) {
		return fleeterror.NewNotFoundError("module not found")
	}
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to read module scope: %w", err)
	}
	var siteID *int64
	if scope.SiteID.Valid {
		siteID = &scope.SiteID.Int64
	}
	if err := authorize(siteID); err != nil {
		return err
	}
	renamed, err := s.store.RenameContainerModule(ctx, sqlc.RenameContainerModuleParams{
		CustomName: name, ModuleID: moduleID, OrgID: info.OrganizationID, SiteID: scope.SiteID,
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to rename module: %w", err)
	}
	if renamed == 0 {
		// The module retired or changed site after the scope read.
		return fleeterror.NewNotFoundError("module not found")
	}
	if s.activity != nil {
		count := 1
		s.activity.Log(ctx, activitymodels.Event{
			Category:       activitymodels.CategoryFleetManagement,
			Type:           "rename_module",
			Description:    "Rename module",
			ScopeCount:     &count,
			UserID:         &info.ExternalUserID,
			Username:       &info.Username,
			OrganizationID: &info.OrganizationID,
			SiteID:         siteID,
		})
	}
	return nil
}
