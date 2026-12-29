package auth

import (
	"context"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/auth/v1"
	"github.com/block/proto-fleet/server/generated/grpc/auth/v1/authv1connect"
	"github.com/block/proto-fleet/server/internal/domain/auth"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
)

// Handler handles authentication requests
type Handler struct {
	authSvc *auth.Service
}

var _ authv1connect.AuthServiceHandler = &Handler{}

// NewHandler initializes AuthService
func NewHandler(authSvc *auth.Service) *Handler {
	return &Handler{authSvc: authSvc}
}

// Authenticate authenticates a user and creates a session.
// The session cookie is set in the response headers.
func (s *Handler) Authenticate(ctx context.Context, req *connect.Request[pb.AuthenticateRequest]) (*connect.Response[pb.AuthenticateResponse], error) {
	userAgent := req.Header().Get("User-Agent")
	ipAddress := middleware.ClientIP(ctx)

	resp, cookie, err := s.authSvc.AuthenticateUser(ctx, req.Msg, userAgent, ipAddress)
	if err != nil {
		return nil, err
	}

	response := connect.NewResponse(resp)
	response.Header().Set("Set-Cookie", cookie.String())

	return response, nil
}

// Logout invalidates the current session.
func (s *Handler) Logout(ctx context.Context, _ *connect.Request[pb.LogoutRequest]) (*connect.Response[pb.LogoutResponse], error) {
	cookie, err := s.authSvc.Logout(ctx)
	if err != nil {
		return nil, err
	}

	response := connect.NewResponse(&pb.LogoutResponse{})
	response.Header().Set("Set-Cookie", cookie.String())

	return response, nil
}

// UpdatePassword updates the password of the currently logged-in user.
// All existing sessions are revoked and a fresh session cookie is returned.
func (s *Handler) UpdatePassword(ctx context.Context, r *connect.Request[pb.UpdatePasswordRequest]) (*connect.Response[pb.UpdatePasswordResponse], error) {
	userAgent := r.Header().Get("User-Agent")
	ipAddress := middleware.ClientIP(ctx)

	resp, cookie, err := s.authSvc.UpdatePassword(ctx, r.Msg, userAgent, ipAddress)
	if err != nil {
		return nil, err
	}

	response := connect.NewResponse(resp)
	response.Header().Set("Set-Cookie", cookie.String())
	return response, nil
}

func (s *Handler) UpdateUsername(ctx context.Context, r *connect.Request[pb.UpdateUsernameRequest]) (*connect.Response[pb.UpdateUsernameResponse], error) {
	err := s.authSvc.UpdateUsername(ctx, r.Msg.Username)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(&pb.UpdateUsernameResponse{}), nil
}

func (s *Handler) GetUserAuditInfo(ctx context.Context, _ *connect.Request[pb.GetUserAuditInfoRequest]) (*connect.Response[pb.GetUserAuditInfoResponse], error) {
	resp, err := s.authSvc.GetUserAuditInfo(ctx)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(resp), nil
}

// CreateUser creates a new user with a temporary password.
func (s *Handler) CreateUser(ctx context.Context, req *connect.Request[pb.CreateUserRequest]) (*connect.Response[pb.CreateUserResponse], error) {
	if _, err := middleware.RequirePermission(ctx, authz.PermUserManage, authz.ResourceContext{}); err != nil {
		return nil, err
	}
	resp, err := s.authSvc.CreateUser(ctx, req.Msg)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(resp), nil
}

// ListUsers returns all users in the organization.
func (s *Handler) ListUsers(ctx context.Context, _ *connect.Request[pb.ListUsersRequest]) (*connect.Response[pb.ListUsersResponse], error) {
	if _, err := middleware.RequirePermission(ctx, authz.PermUserRead, authz.ResourceContext{}); err != nil {
		return nil, err
	}
	resp, err := s.authSvc.ListUsers(ctx)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(resp), nil
}

// ResetUserPassword generates a new temporary password for a user.
func (s *Handler) ResetUserPassword(ctx context.Context, req *connect.Request[pb.ResetUserPasswordRequest]) (*connect.Response[pb.ResetUserPasswordResponse], error) {
	if _, err := middleware.RequirePermission(ctx, authz.PermUserManage, authz.ResourceContext{}); err != nil {
		return nil, err
	}
	resp, err := s.authSvc.ResetUserPassword(ctx, req.Msg)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(resp), nil
}

// DeactivateUser soft-deletes a user.
func (s *Handler) DeactivateUser(ctx context.Context, req *connect.Request[pb.DeactivateUserRequest]) (*connect.Response[pb.DeactivateUserResponse], error) {
	if _, err := middleware.RequirePermission(ctx, authz.PermUserManage, authz.ResourceContext{}); err != nil {
		return nil, err
	}
	resp, err := s.authSvc.DeactivateUser(ctx, req.Msg)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(resp), nil
}

// UpdateUserRole swaps a team member's org-scope role assignment.
func (s *Handler) UpdateUserRole(ctx context.Context, req *connect.Request[pb.UpdateUserRoleRequest]) (*connect.Response[pb.UpdateUserRoleResponse], error) {
	if _, err := middleware.RequirePermission(ctx, authz.PermUserManage, authz.ResourceContext{}); err != nil {
		return nil, err
	}
	resp, err := s.authSvc.UpdateUserRole(ctx, req.Msg)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(resp), nil
}

// VerifyCredentials verifies the current session user's password without creating a new session.
func (s *Handler) VerifyCredentials(ctx context.Context, req *connect.Request[pb.VerifyCredentialsRequest]) (*connect.Response[pb.VerifyCredentialsResponse], error) {
	if err := s.authSvc.VerifySessionCredentials(ctx, req.Msg.Username, req.Msg.Password); err != nil {
		return nil, err
	}

	return connect.NewResponse(&pb.VerifyCredentialsResponse{}), nil
}

func (s *Handler) GetSessionPermissions(ctx context.Context, _ *connect.Request[pb.GetSessionPermissionsRequest]) (*connect.Response[pb.GetSessionPermissionsResponse], error) {
	permissions, err := middleware.SessionClientPermissions(ctx)
	if err != nil {
		return nil, err
	}
	sites := make(map[int64]*pb.SitePermissions)
	for id, keys := range permissions.SiteKeys() {
		sites[id] = &pb.SitePermissions{Permissions: keys}
	}
	return connect.NewResponse(&pb.GetSessionPermissionsResponse{
		Permissions:     permissions.ClientKeys(),
		SitePermissions: sites,
	}), nil
}
