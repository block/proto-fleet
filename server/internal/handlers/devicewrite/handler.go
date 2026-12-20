package devicewrite

import (
	"context"
	"strings"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/devicewrite/v1"
	"github.com/block/proto-fleet/server/generated/grpc/devicewrite/v1/devicewritev1connect"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	domain "github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Handler struct{ service *domain.Service }

var _ devicewritev1connect.DeviceWriteRecoveryServiceHandler = (*Handler)(nil)

func NewHandler(service *domain.Service) *Handler { return &Handler{service: service} }

func requireOperator(ctx context.Context) (*session.Info, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewUnauthenticatedError("sign in to inspect or clear blocking operations")
	}
	if info.AuthMethod != session.AuthMethodSession || info.Actor != "" || info.UserID <= 0 || info.SessionDatabaseID <= 0 {
		return nil, fleeterror.NewForbiddenError("only a signed-in user can inspect or clear blocking operations")
	}
	return middleware.RequireOrgWidePermission(ctx, authz.PermDeviceWriteRecover)
}

func (h *Handler) ListBlockingOperations(ctx context.Context, req *connect.Request[pb.ListBlockingOperationsRequest]) (*connect.Response[pb.ListBlockingOperationsResponse], error) {
	info, err := requireOperator(ctx)
	if err != nil {
		return nil, err
	}
	after := uuid.Nil
	if req.Msg.AfterAttemptId != "" {
		after, err = uuid.Parse(req.Msg.AfterAttemptId)
		if err != nil {
			return nil, fleeterror.NewInvalidArgumentError("invalid page cursor")
		}
	}
	size := req.Msg.PageSize
	if size == 0 {
		size = 50
	}
	if size < 1 || size > 100 {
		return nil, fleeterror.NewInvalidArgumentError("page size must be between 1 and 100")
	}
	rows, err := h.service.ListLiveRecovery(ctx, info.OrganizationID, after, size+1)
	if err != nil {
		return nil, err
	}
	out := &pb.ListBlockingOperationsResponse{}
	if len(rows) > int(size) {
		rows = rows[:size]
		out.NextAfterAttemptId = rows[len(rows)-1].AttemptID.String()
	}
	for _, r := range rows {
		a := sqlc.DeviceWriteAttempt{AttemptID: r.AttemptID, DeviceID: r.DeviceID, CommandType: r.CommandType, OperationKind: r.OperationKind, Status: r.Status, CreatedAt: r.CreatedAt, WriteOutcome: r.WriteOutcome}
		out.Operations = append(out.Operations, operation(a, r.DeviceIdentifier, r.DeviceName))
	}
	return connect.NewResponse(out), nil
}

func (h *Handler) PreviewClear(ctx context.Context, req *connect.Request[pb.PreviewClearRequest]) (*connect.Response[pb.PreviewClearResponse], error) {
	info, err := requireOperator(ctx)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.Msg.AttemptId)
	if err != nil {
		return nil, fleeterror.NewInvalidArgumentError("invalid attempt ID")
	}
	p, err := h.service.PreviewLiveRecovery(ctx, info.OrganizationID, id)
	if err != nil {
		return nil, err
	}
	status := "resolved"
	if p.Attempt.Status == "complete" {
		status = "complete"
	}
	effects := []*pb.RecoveryEffect{{Kind: "physical attempt", RecordId: id.String(), PriorState: p.Attempt.Status, ResultingState: status}}
	for _, e := range p.Effects {
		effects = append(effects, &pb.RecoveryEffect{Kind: e.Kind, RecordId: e.RecordID, PriorState: e.PriorState, ResultingState: e.ResultingState})
	}
	return connect.NewResponse(&pb.PreviewClearResponse{Operation: operation(p.Attempt, p.DeviceIdentifier, p.DeviceName), PreviewToken: p.Token, Effects: effects, FenceEpoch: p.Fence.Epoch, FenceState: p.Fence.State}), nil
}

func (h *Handler) ClearBlockingOperation(ctx context.Context, req *connect.Request[pb.ClearBlockingOperationRequest]) (*connect.Response[pb.ClearBlockingOperationResponse], error) {
	info, err := requireOperator(ctx)
	if err != nil {
		return nil, err
	}
	if !req.Msg.AcceptLateCompletionRisk {
		return nil, fleeterror.NewInvalidArgumentError("confirm the risk of late completion before clearing this operation")
	}
	id, err := uuid.Parse(req.Msg.AttemptId)
	if err != nil {
		return nil, fleeterror.NewInvalidArgumentError("invalid attempt ID")
	}
	result, err := h.service.ClearLiveRecovery(ctx, info.OrganizationID, id, req.Msg.PreviewToken, info.UserID, info.SessionDatabaseID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.ClearBlockingOperationResponse{RecoveryId: result.RecoveryID.String(), FenceEpoch: result.FenceEpoch}), nil
}

func operation(a sqlc.DeviceWriteAttempt, identifier, name string) *pb.BlockingOperation {
	description, risk := domain.DescribeRecovery(a.OperationKind, a.CommandType)
	outcome := strings.TrimSpace(string(a.WriteOutcome))
	if outcome == "" || outcome == "{}" {
		outcome = "No completion receipt"
	}
	return &pb.BlockingOperation{AttemptId: a.AttemptID.String(), DeviceId: a.DeviceID, DeviceIdentifier: identifier, DeviceName: name, CommandType: a.CommandType, Description: description, LateCompletionRisk: risk, Status: a.Status, Outcome: outcome, CreatedAt: timestamppb.New(a.CreatedAt)}
}
