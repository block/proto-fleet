package foremanimport

import (
	"context"
	"strconv"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1"
	"github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1/foremanimportv1connect"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	domain "github.com/block/proto-fleet/server/internal/domain/foremanimport"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
)

type Handler struct {
	svc *domain.Service
}

var _ foremanimportv1connect.ForemanImportServiceHandler = &Handler{}

func NewHandler(svc *domain.Service) *Handler {
	return &Handler{svc: svc}
}

// validateCredentials accepts credentials that name no Foreman client. The
// service then reads each Foreman client that the API key can read.
func validateCredentials(creds *pb.ForemanCredentials) error {
	if creds == nil || creds.ApiKey == "" {
		return fleeterror.NewInvalidArgumentError("credentials with api_key are required")
	}
	// The client ID becomes a part of the Foreman request path.
	if id := creds.ClientId; id != "" {
		if n, err := strconv.Atoi(id); err != nil || n <= 0 || strconv.Itoa(n) != id {
			return fleeterror.NewInvalidArgumentError("client_id must be a Foreman client number")
		}
	}
	return nil
}

func (h *Handler) ImportFromForeman(ctx context.Context, r *connect.Request[pb.ImportFromForemanRequest]) (*connect.Response[pb.ImportFromForemanResponse], error) {
	if _, err := middleware.RequirePermission(ctx, authz.PermMinerPair, authz.ResourceContext{}); err != nil {
		return nil, err
	}
	if err := validateCredentials(r.Msg.Credentials); err != nil {
		return nil, err
	}

	resp, err := h.svc.ImportFromForeman(ctx, r.Msg)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(resp), nil
}

func (h *Handler) CompleteImport(ctx context.Context, r *connect.Request[pb.CompleteImportRequest]) (*connect.Response[pb.CompleteImportResponse], error) {
	if _, err := middleware.RequirePermission(ctx, authz.PermMinerPair, authz.ResourceContext{}); err != nil {
		return nil, err
	}
	// ImportGroups/ImportRacks/ImportTags branches create rack/group
	// collections, so they need the same authority as direct rack mutations.
	if r.Msg.GetImportGroups() || r.Msg.GetImportRacks() || r.Msg.GetImportTags() {
		if _, err := middleware.RequirePermission(ctx, authz.PermRackManage, authz.ResourceContext{}); err != nil {
			return nil, err
		}
	}
	if err := validateCredentials(r.Msg.Credentials); err != nil {
		return nil, err
	}

	resp, err := h.svc.CompleteImport(ctx, r.Msg)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(resp), nil
}

func (h *Handler) ListForemanClients(ctx context.Context, r *connect.Request[pb.ListForemanClientsRequest]) (*connect.Response[pb.ListForemanClientsResponse], error) {
	if _, err := middleware.RequirePermission(ctx, authz.PermAccountManage, authz.ResourceContext{}); err != nil {
		return nil, err
	}

	resp, err := h.svc.ListForemanClients(ctx, r.Msg)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(resp), nil
}

func (h *Handler) PreviewCustomerImport(ctx context.Context, r *connect.Request[pb.PreviewCustomerImportRequest]) (*connect.Response[pb.PreviewCustomerImportResponse], error) {
	if err := requireCustomerImportPermissions(ctx, r.Msg.GetPlan()); err != nil {
		return nil, err
	}

	result, err := h.svc.PreviewCustomerImport(ctx, r.Msg.GetPlan())
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(&pb.PreviewCustomerImportResponse{Result: result}), nil
}

func (h *Handler) ImportCustomers(ctx context.Context, r *connect.Request[pb.ImportCustomersRequest]) (*connect.Response[pb.ImportCustomersResponse], error) {
	if err := requireCustomerImportPermissions(ctx, r.Msg.GetPlan()); err != nil {
		return nil, err
	}

	result, err := h.svc.ImportCustomers(ctx, r.Msg.GetPlan())
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(&pb.ImportCustomersResponse{Result: result}), nil
}

// requireCustomerImportPermissions checks the permissions for a customer
// import plan. The hosted accounts service does the account authorization.
func requireCustomerImportPermissions(ctx context.Context, plan *pb.CustomerImportPlan) error {
	if _, err := middleware.RequirePermission(ctx, authz.PermAccountManage, authz.ResourceContext{}); err != nil {
		return err
	}
	// The import of tags creates groups, thus it needs the same authority as
	// direct group mutations.
	if plan.GetImportTags() {
		if _, err := middleware.RequirePermission(ctx, authz.PermRackManage, authz.ResourceContext{}); err != nil {
			return err
		}
	}
	return nil
}
