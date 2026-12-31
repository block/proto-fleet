package fleetinventory

import (
	"context"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/handlers/containers"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
)

type Handler struct{ service *fleetinventory.Service }

func NewHandler(service *fleetinventory.Service) *Handler { return &Handler{service: service} }

func (h *Handler) ListTankOptions(ctx context.Context, req *connect.Request[pb.ListTankOptionsRequest]) (*connect.Response[pb.ListTankOptionsResponse], error) {
	orgID, scopes, err := readScopes(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.TankOptions(ctx, orgID, req.Msg, scopes)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(result), nil
}

func (h *Handler) GetModuleHashboards(ctx context.Context, req *connect.Request[pb.GetModuleHashboardsRequest]) (*connect.Response[pb.GetModuleHashboardsResponse], error) {
	orgID, scopes, err := readScopes(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.Hashboards(ctx, orgID, req.Msg, scopes)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(result), nil
}

func (h *Handler) ListHashboardHistory(ctx context.Context, req *connect.Request[pb.ListHashboardHistoryRequest]) (*connect.Response[pb.ListHashboardHistoryResponse], error) {
	orgID, scopes, err := readScopes(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.HashboardHistory(ctx, orgID, req.Msg, scopes)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(result), nil
}

func readScopes(ctx context.Context) (int64, []fleetinventory.Scope, error) {
	return readScopesForView(ctx, pb.InventoryView_INVENTORY_VIEW_UNSPECIFIED)
}

func readScopesForView(ctx context.Context, view pb.InventoryView) (int64, []fleetinventory.Scope, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return 0, nil, err
	}
	scopes := make([]fleetinventory.Scope, 0, 3)
	for _, permission := range []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead} {
		orgWide, sites, err := middleware.SiteScopeForPermission(ctx, permission)
		if err != nil {
			return 0, nil, err
		}
		scope := fleetinventory.Scope{OrgWide: orgWide, Sites: sites, TelemetryOnly: permission != authz.PermSiteRead}
		if view == pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS && permission == authz.PermSiteRead && !orgWide {
			if mixed, denied := middleware.LegacyMinerScope(ctx); mixed {
				// Only modules need a positive site grant. A restrictive site
				// assignment still excludes both kinds of mining asset.
				scope.ModuleOnly = true
				scopes = append(scopes, fleetinventory.Scope{OrgWide: true, Sites: denied})
			}
		}
		scopes = append(scopes, scope)
	}
	return info.OrganizationID, scopes, nil
}

func (h *Handler) ListInventory(ctx context.Context, req *connect.Request[pb.ListInventoryRequest]) (*connect.Response[pb.ListInventoryResponse], error) {
	orgID, scopes, err := readScopesForView(ctx, req.Msg.View)
	if err != nil {
		return nil, err
	}
	if len(req.Msg.PoolConfigurationIds) > 0 || req.Msg.Sort == pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION {
		if _, err := middleware.RequirePermission(ctx, authz.PermPoolRead, authz.ResourceContext{}); err != nil {
			return nil, err
		}
	}
	if req.Msg.View == pb.InventoryView_INVENTORY_VIEW_EQUIPMENT_GROUPS {
		orgWide, sites, scopeErr := middleware.SiteScopeForPermission(ctx, authz.PermRackRead)
		if scopeErr != nil {
			return nil, scopeErr
		}
		scopes = append(scopes, fleetinventory.Scope{OrgWide: orgWide, Sites: sites, RackOnly: true})
	}
	result, err := h.service.List(ctx, orgID, req.Msg, scopes)
	if err != nil {
		return nil, err
	}
	for _, item := range result.Items {
		if container := item.GetContainer(); container != nil {
			container.CanAssignSite = containers.CanAssignSite(ctx, container)
			container.CanRename = containers.CanRename(ctx, container)
		}
	}
	return connect.NewResponse(result), nil
}

func (h *Handler) ListModuleHistory(ctx context.Context, req *connect.Request[pb.ListModuleHistoryRequest]) (*connect.Response[pb.ListModuleHistoryResponse], error) {
	orgID, scopes, err := readScopes(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.History(ctx, orgID, req.Msg, scopes)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(result), nil
}

func (h *Handler) GetTankHistory(ctx context.Context, req *connect.Request[pb.GetTankHistoryRequest]) (*connect.Response[pb.GetTankHistoryResponse], error) {
	orgID, scopes, err := readScopes(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.TankHistory(ctx, orgID, req.Msg, scopes)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(result), nil
}
