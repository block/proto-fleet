package containers

import (
	"context"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Recovery snapshots carry the controller's own log lines, so they need the
// same permissions as its logs, at the site where each one was captured. A
// smaller role at any site removes access to those from an unknown site.
var authorizeRecoveryEvidence = command.RecoveryEvidenceAuthorization{
	AtSite: authorizeControllerLogs,
	AtEverySite: func(ctx context.Context) error {
		for _, permission := range controllerLogsPermissions {
			if _, err := middleware.RequireOrgWidePermission(ctx, permission); err != nil {
				return err
			}
		}
		return nil
	},
}

func (h *Handler) ListBoardRecoveryEvidence(ctx context.Context, req *connect.Request[pb.ListBoardRecoveryEvidenceRequest]) (*connect.Response[pb.ListBoardRecoveryEvidenceResponse], error) {
	if h.commands == nil {
		return nil, fleeterror.NewUnimplementedError("container commands unavailable")
	}
	list, err := h.commands.ListBoardRecoveryEvidence(ctx, req.Msg.DeviceIdentifier, req.Msg.HashboardId, authorizeRecoveryEvidence)
	if err != nil {
		return nil, err
	}
	response := &pb.ListBoardRecoveryEvidenceResponse{
		Snapshots:        make([]*pb.BoardRecoveryEvidence, 0, len(list.Snapshots)),
		LimitReached:     list.LimitReached,
		UnknownSiteCount: int32(list.UnknownSite), //nolint:gosec // At most sdk.RecoveryEvidenceListLimit.
		ReadAt:           timestamppb.Now(),
	}
	for _, snapshot := range list.Snapshots {
		response.Snapshots = append(response.Snapshots, boardRecoveryEvidence(snapshot))
	}
	return connect.NewResponse(response), nil
}

func (h *Handler) GetBoardRecoveryEvidence(ctx context.Context, req *connect.Request[pb.GetBoardRecoveryEvidenceRequest]) (*connect.Response[pb.GetBoardRecoveryEvidenceResponse], error) {
	if h.commands == nil {
		return nil, fleeterror.NewUnimplementedError("container commands unavailable")
	}
	snapshot, document, err := h.commands.GetBoardRecoveryEvidence(ctx, req.Msg.DeviceIdentifier, req.Msg.HashboardId, req.Msg.EvidenceId, authorizeRecoveryEvidence)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.GetBoardRecoveryEvidenceResponse{Snapshot: boardRecoveryEvidence(snapshot), EvidenceJson: string(document)}), nil
}

func boardRecoveryEvidence(snapshot command.BoardRecoveryEvidence) *pb.BoardRecoveryEvidence {
	summary := snapshot.Summary
	return &pb.BoardRecoveryEvidence{
		EvidenceId: summary.EvidenceID, EpisodeId: summary.EpisodeID, InstallationId: snapshot.InstallationID,
		CapturedAt: timestamppb.New(summary.CapturedAt), CapturedBy: summary.CapturedBy, Trigger: summary.Trigger,
		Causes: summary.Causes, Truncated: summary.Truncated, PayloadBytes: summary.PayloadBytes,
	}
}
