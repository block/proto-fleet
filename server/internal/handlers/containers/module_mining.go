package containers

import (
	"context"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
)

func (h *Handler) GetModuleMiningOptions(ctx context.Context, req *connect.Request[pb.GetModuleMiningOptionsRequest]) (*connect.Response[pb.GetModuleMiningOptionsResponse], error) {
	if h.commands == nil {
		return nil, fleeterror.NewUnimplementedError("module commands unavailable")
	}
	result, err := h.commands.GetModuleMiningOptions(ctx, req.Msg.ModuleIds, authorizeScopedMining)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(result), nil
}
func (h *Handler) SetModuleMining(ctx context.Context, req *connect.Request[pb.SetModuleMiningRequest]) (*connect.Response[pb.SetModuleMiningResponse], error) {
	if h.commands == nil {
		return nil, fleeterror.NewUnimplementedError("module commands unavailable")
	}
	result, err := h.commands.SetModuleMining(ctx, req.Msg.ModuleIds, req.Msg.Mining, authorizeScopedMining)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(result), nil
}

// authorizeModuleRename requires the miner rename permission plus the reads
// needed to see the module, all at the module's current site.
func authorizeModuleRename(ctx context.Context) func(*int64) error {
	return func(site *int64) error {
		for _, permission := range []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermMinerRename} {
			if _, err := middleware.RequirePermission(ctx, permission, authz.ResourceContext{SiteID: site}); err != nil {
				return err
			}
		}
		return nil
	}
}

func (h *Handler) RenameModule(ctx context.Context, req *connect.Request[pb.RenameModuleRequest]) (*connect.Response[pb.RenameModuleResponse], error) {
	if err := h.service.RenameModule(ctx, req.Msg.ModuleId, req.Msg.Name, authorizeModuleRename(ctx)); err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.RenameModuleResponse{}), nil
}
