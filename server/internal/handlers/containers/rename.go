package containers

import (
	"context"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
)

// Container and module names are Fleet display metadata, as a miner name is,
// so they use the miner rename permission at the equipment's current site.
var authorizeRename = authorizeAt([]string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermMinerRename})

func (h *Handler) RenameContainer(ctx context.Context, req *connect.Request[pb.RenameContainerRequest]) (*connect.Response[pb.RenameContainerResponse], error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewUnauthenticatedError("authentication required")
	}
	// A container the caller cannot read is indistinguishable from a missing one.
	container, err := h.service.Get(ctx, info.OrganizationID, req.Msg.DeviceIdentifier, canReadContainer(ctx))
	if err != nil {
		return nil, err
	}
	var site *int64
	if container.Site != nil {
		site = &container.Site.Id
	}
	if err := authorizeRename(ctx, site); err != nil {
		return nil, err
	}
	name, err := h.service.Rename(ctx, info.OrganizationID, req.Msg.DeviceIdentifier, req.Msg.Name, site)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.RenameContainerResponse{Name: name}), nil
}

func (h *Handler) RenameModule(ctx context.Context, req *connect.Request[pb.RenameModuleRequest]) (*connect.Response[pb.RenameModuleResponse], error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewUnauthenticatedError("authentication required")
	}
	site, err := h.service.ModuleSite(ctx, info.OrganizationID, req.Msg.ModuleId)
	if err != nil {
		return nil, err
	}
	// A module the caller cannot read is indistinguishable from a missing one.
	if readable, err := canReadContainer(ctx)(site); err != nil {
		return nil, err
	} else if !readable {
		return nil, fleeterror.NewNotFoundError("module not found")
	}
	if err := authorizeRename(ctx, site); err != nil {
		return nil, err
	}
	if err := h.service.RenameModule(ctx, info.OrganizationID, req.Msg.ModuleId, req.Msg.Name, site); err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.RenameModuleResponse{}), nil
}
