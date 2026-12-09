package containers

import (
	"context"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
)

// A container name is Fleet display metadata, as a miner name is, so it uses
// the miner rename permission at the container's current site.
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
