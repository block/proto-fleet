package containers

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/activity"
	activitymodels "github.com/block/proto-fleet/server/internal/domain/activity/models"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
)

// MaxNameLength matches the limit for miner custom names.
const MaxNameLength = 100

// Rename sets the Fleet display name of one container and returns the name
// that Fleet now shows. An empty name clears the custom name, which restores
// the generated name. The name stays in Fleet; the controller does not receive
// it, and hardware identity and pool worker names do not change.
//
// site is the container's site that the caller authorized. The write applies
// only while the container is still at that site, so a concurrent move cannot
// carry the rename to a site the caller did not authorize.
func (s *Service) Rename(ctx context.Context, orgID int64, identifier, name string, site *int64) (string, error) {
	name, err := cleanName("container", name)
	if err != nil {
		return "", err
	}
	params := sqlc.RenameContainerParams{OrgID: orgID, DeviceIdentifier: identifier, Name: name}
	if site != nil {
		params.SiteID = sql.NullInt64{Int64: *site, Valid: true}
	}
	var shown string
	err = s.store.RunInTx(ctx, func(txCtx context.Context) error {
		if site != nil {
			// Match site deletion's site-before-device lock order.
			// A controller write can delay the device lock and site edits.
			// Caller cancellation rolls back this rename and releases its site lock.
			if err := s.store.LockRenameSite(txCtx, orgID, *site); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return fleeterror.NewNotFoundError("container not found")
				}
				return err
			}
		}
		var renameErr error
		shown, renameErr = s.store.RenameContainer(txCtx, params)
		if errors.Is(renameErr, sql.ErrNoRows) {
			return fleeterror.NewNotFoundError("container not found")
		}
		if renameErr != nil {
			return renameErr
		}
		event := activitymodels.Event{
			Category:       activitymodels.CategoryFleetManagement,
			Type:           "container.renamed",
			OrganizationID: &orgID,
			SiteID:         site,
			Description:    "Rename container",
			Metadata:       map[string]any{"container_identifier": identifier, "name": shown, "custom_name_cleared": name == ""},
			UseInsertTime:  true,
		}
		activity.StampActor(txCtx, &event)
		if s.activity == nil {
			return nil
		}
		return s.activity.LogStrict(txCtx, event)
	})
	if err != nil {
		return "", err
	}
	return shown, nil
}

// ModuleSite returns the current site of one module in service. The caller
// authorizes the rename at this site.
func (s *Service) ModuleSite(ctx context.Context, orgID, moduleID int64) (*int64, error) {
	site, err := s.store.GetContainerModuleSite(ctx, sqlc.GetContainerModuleSiteParams{OrgID: orgID, ModuleID: moduleID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fleeterror.NewNotFoundError("module not found")
	}
	if err != nil {
		return nil, err
	}
	if !site.Valid {
		return nil, nil
	}
	return &site.Int64, nil
}

// RenameModule sets the Fleet name on the module record. Only an identified
// module keeps its name when it moves. An empty name restores the default.
// The write locks the device and checks the authorized site before it updates
// the module at that device.
func (s *Service) RenameModule(ctx context.Context, orgID, moduleID int64, name string, site *int64) error {
	name, err := cleanName("module", name)
	if err != nil {
		return err
	}
	params := sqlc.RenameContainerModuleParams{OrgID: orgID, ModuleID: moduleID, Name: name}
	if site != nil {
		params.SiteID = sql.NullInt64{Int64: *site, Valid: true}
	}
	event := activitymodels.Event{
		Category:       activitymodels.CategoryFleetManagement,
		Type:           "module.renamed",
		OrganizationID: &orgID,
		SiteID:         site,
		Description:    "Rename module",
		Metadata:       map[string]any{"module_id": moduleID, "name": name, "custom_name_cleared": name == ""},
		UseInsertTime:  true,
	}
	activity.StampActor(ctx, &event)

	// Commit the name and its activity event together. Cancellation can
	// interrupt the client while PostgreSQL is still running the update.
	return s.store.RunInTx(ctx, func(txCtx context.Context) error {
		if site != nil {
			// Match site deletion's site-before-device lock order.
			// A controller write can delay the device lock and site edits.
			// Caller cancellation rolls back this rename and releases its site lock.
			err := s.store.LockRenameSite(txCtx, orgID, *site)
			if errors.Is(err, sql.ErrNoRows) {
				return fleeterror.NewNotFoundError("module not found")
			}
			if err != nil {
				return err
			}
		}
		renamed, err := s.store.RenameContainerModule(txCtx, params)
		if err != nil {
			return err
		}
		if renamed == 0 {
			return fleeterror.NewNotFoundError("module not found")
		}
		if s.activity == nil {
			return nil
		}
		return s.activity.LogStrict(txCtx, event)
	})
}

// cleanName trims a display name and applies the rules that container and
// module names share.
func cleanName(subject, name string) (string, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > MaxNameLength {
		return "", fleeterror.NewInvalidArgumentErrorf("%s name exceeds %d characters", subject, MaxNameLength)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", fleeterror.NewInvalidArgumentErrorf("%s name contains control characters", subject)
	}
	return name, nil
}
