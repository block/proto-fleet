package ct1

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const evidenceBoard = "02:c1:00:00:00:01"

// evidenceController is a controller with scripted evidence reads. A nil script
// answers Unimplemented, as controller software without these reads does.
type evidenceController struct {
	mdk.UnimplementedSystemServiceServer
	mdk.UnimplementedHashboardServiceServer
	serverID string
	list     func(context.Context, *mdk.ListRecoveryEvidenceRequest) (*mdk.ListRecoveryEvidenceResponse, error)
	get      func(context.Context, *mdk.GetRecoveryEvidenceRequest) (*mdk.GetRecoveryEvidenceResponse, error)
}

func (c *evidenceController) GetSystemStatus(context.Context, *mdk.GetSystemStatusRequest) (*mdk.GetSystemStatusResponse, error) {
	return &mdk.GetSystemStatusResponse{Status: &mdk.SystemStatus{ServerId: c.serverID}}, nil
}

func (c *evidenceController) ListRecoveryEvidence(ctx context.Context, req *mdk.ListRecoveryEvidenceRequest) (*mdk.ListRecoveryEvidenceResponse, error) {
	if c.list == nil {
		return c.UnimplementedHashboardServiceServer.ListRecoveryEvidence(ctx, req)
	}
	return c.list(ctx, req)
}

func (c *evidenceController) GetRecoveryEvidence(ctx context.Context, req *mdk.GetRecoveryEvidenceRequest) (*mdk.GetRecoveryEvidenceResponse, error) {
	if c.get == nil {
		return c.UnimplementedHashboardServiceServer.GetRecoveryEvidence(ctx, req)
	}
	return c.get(ctx, req)
}

func newEvidenceDevice(t *testing.T, controller *evidenceController) *Device {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	mdk.RegisterSystemServiceServer(server, controller)
	mdk.RegisterHashboardServiceServer(server, controller)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxReceiveBytes)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return &Device{id: "ct1", clients: []*Client{{conn: conn, memberID: "ct1-a", system: mdk.NewSystemServiceClient(conn), boards: mdk.NewHashboardServiceClient(conn)}}}
}

func wireEvidence(id string) *mdk.RecoveryEvidenceSummary {
	return &mdk.RecoveryEvidenceSummary{
		EvidenceId: id, EpisodeId: "cycle-7", MacAddress: strings.ToUpper(evidenceBoard), Trigger: "power_recovery",
		Causes:     []mdk.HashboardErrorCause{mdk.HashboardErrorCause_HASHBOARD_ERROR_CAUSE_BOARD_UNDER_VOLTAGE, 9001},
		CapturedAt: timestamppb.New(logEpoch), CapturedBy: "ct1-b", Truncated: true, PayloadBytes: 12,
	}
}

func listEvidence(t *testing.T, d *Device) (sdk.ControllerRecordsResult, error) {
	t.Helper()
	req := sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindEvidenceList, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: evidenceBoard}}
	result, err := d.ControllerRecords(t.Context(), req)
	if err == nil {
		require.NoError(t, result.Validate(req))
	}
	return result, err
}

func getEvidence(t *testing.T, d *Device, id string) (sdk.ControllerRecordsResult, error) {
	t.Helper()
	req := sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindEvidence, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: evidenceBoard, EvidenceID: id}}
	result, err := d.ControllerRecords(t.Context(), req)
	if err == nil {
		require.NoError(t, result.Validate(req))
	}
	return result, err
}

func TestRecoveryEvidenceMapsSummariesAndKeepsTheDocument(t *testing.T) {
	const document = "{ \"b\": 1,\n \"a\": \"\\u003c<\u2028\" }\n"
	var listed *mdk.ListRecoveryEvidenceRequest
	d := newEvidenceDevice(t, &evidenceController{
		serverID: "ct1-a",
		list: func(_ context.Context, req *mdk.ListRecoveryEvidenceRequest) (*mdk.ListRecoveryEvidenceResponse, error) {
			listed = req
			return &mdk.ListRecoveryEvidenceResponse{Evidence: []*mdk.RecoveryEvidenceSummary{wireEvidence("newer"), wireEvidence("older")}}, nil
		},
		get: func(_ context.Context, req *mdk.GetRecoveryEvidenceRequest) (*mdk.GetRecoveryEvidenceResponse, error) {
			return &mdk.GetRecoveryEvidenceResponse{Summary: wireEvidence(req.GetEvidenceId()), EvidenceJson: document}, nil
		},
	})
	summary := func(id string) sdk.RecoveryEvidenceSummary {
		return sdk.RecoveryEvidenceSummary{
			EvidenceID: id, EpisodeID: "cycle-7", MACAddress: evidenceBoard, Trigger: "power_recovery",
			// A cause newer than this build keeps its number.
			Causes:     []string{"HASHBOARD_ERROR_CAUSE_BOARD_UNDER_VOLTAGE", "9001"},
			CapturedAt: logEpoch, CapturedBy: "ct1-b", Truncated: true, PayloadBytes: 12,
		}
	}

	result, err := listEvidence(t, d)
	require.NoError(t, err)
	require.Equal(t, evidenceBoard, listed.GetIdentifier())
	require.EqualValues(t, sdk.RecoveryEvidenceListLimit, listed.GetLimit())
	require.Equal(t, "ct1-a", result.ControllerID)
	require.Equal(t, sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead, Snapshots: []sdk.RecoveryEvidenceSummary{summary("newer"), summary("older")}}, *result.Evidence)

	result, err = getEvidence(t, d, "newer")
	require.NoError(t, err)
	require.Equal(t, sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead, Snapshot: &sdk.RecoveryEvidenceSnapshot{Summary: summary("newer"), Document: []byte(document)}}, *result.Evidence)
}

func TestRecoveryEvidenceListReportsAnEmptyAndAFullPage(t *testing.T) {
	rows := 0
	d := newEvidenceDevice(t, &evidenceController{serverID: "ct1-a", list: func(context.Context, *mdk.ListRecoveryEvidenceRequest) (*mdk.ListRecoveryEvidenceResponse, error) {
		response := &mdk.ListRecoveryEvidenceResponse{}
		for i := range rows {
			response.Evidence = append(response.Evidence, wireEvidence(fmt.Sprintf("snapshot-%d", i)))
		}
		return response, nil
	}})
	result, err := listEvidence(t, d)
	require.NoError(t, err)
	require.Equal(t, sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead}, *result.Evidence)

	rows = sdk.RecoveryEvidenceListLimit - 1
	result, err = listEvidence(t, d)
	require.NoError(t, err)
	require.False(t, result.Evidence.LimitReached)
	require.Len(t, result.Evidence.Snapshots, rows)

	// A controller stops at the limit. Fleet also bounds one that does not.
	for _, rows = range []int{sdk.RecoveryEvidenceListLimit, sdk.RecoveryEvidenceListLimit + 5} {
		result, err = listEvidence(t, d)
		require.NoError(t, err)
		require.True(t, result.Evidence.LimitReached, "%d rows", rows)
		require.Len(t, result.Evidence.Snapshots, sdk.RecoveryEvidenceListLimit)
		require.Equal(t, "snapshot-0", result.Evidence.Snapshots[0].EvidenceID, "the newest snapshots are kept")
	}
}

func TestRecoveryEvidenceOutcomes(t *testing.T) {
	otherBoard := wireEvidence("a")
	otherBoard.MacAddress = "02:C1:00:00:00:02"
	undated := wireEvidence("a")
	undated.CapturedAt = nil
	type outcome struct {
		result sdk.RecoveryEvidenceOutcome
		code   string
	}
	for name, tc := range map[string]struct {
		row      *mdk.RecoveryEvidenceSummary
		response *mdk.GetRecoveryEvidenceResponse
		err      error
		hang     bool
		list     outcome
		get      outcome
	}{
		"no such snapshot": {err: status.Error(codes.NotFound, "not found"),
			list: outcome{sdk.RecoveryEvidenceUnavailable, "NotFound"}, get: outcome{sdk.RecoveryEvidenceNotFound, "NotFound"}},
		"older controller software": {err: status.Error(codes.Unimplemented, "unknown method"),
			list: outcome{sdk.RecoveryEvidenceUnsupported, "Unimplemented"}, get: outcome{sdk.RecoveryEvidenceUnsupported, "Unimplemented"}},
		"no snapshot store": {err: status.Error(codes.Unavailable, "recovery evidence store is not configured"),
			list: outcome{sdk.RecoveryEvidenceUnavailable, "Unavailable"}, get: outcome{sdk.RecoveryEvidenceUnavailable, "Unavailable"}},
		"snapshot store failure": {err: status.Error(codes.Internal, "reading recovery evidence: connection reset"),
			list: outcome{sdk.RecoveryEvidenceUnavailable, "Internal"}, get: outcome{sdk.RecoveryEvidenceUnavailable, "Internal"}},
		"no answer in time": {hang: true,
			list: outcome{sdk.RecoveryEvidenceUnavailable, "DeadlineExceeded"}, get: outcome{sdk.RecoveryEvidenceUnavailable, "DeadlineExceeded"}},
		"another board": {row: otherBoard, response: &mdk.GetRecoveryEvidenceResponse{Summary: otherBoard, EvidenceJson: "{}"},
			list: outcome{sdk.RecoveryEvidenceInvalid, ""}, get: outcome{sdk.RecoveryEvidenceNotFound, ""}},
		"another evidence ID": {row: wireEvidence("a"), response: &mdk.GetRecoveryEvidenceResponse{Summary: wireEvidence("b"), EvidenceJson: "{}"},
			list: outcome{sdk.RecoveryEvidenceRead, ""}, get: outcome{sdk.RecoveryEvidenceInvalid, ""}},
		"no capture time": {row: undated, response: &mdk.GetRecoveryEvidenceResponse{Summary: undated, EvidenceJson: "{}"},
			list: outcome{sdk.RecoveryEvidenceInvalid, ""}, get: outcome{sdk.RecoveryEvidenceInvalid, ""}},
		"no summary": {row: &mdk.RecoveryEvidenceSummary{}, response: &mdk.GetRecoveryEvidenceResponse{EvidenceJson: "{}"},
			list: outcome{sdk.RecoveryEvidenceInvalid, ""}, get: outcome{sdk.RecoveryEvidenceInvalid, ""}},
		"no document": {row: wireEvidence("a"), response: &mdk.GetRecoveryEvidenceResponse{Summary: wireEvidence("a")},
			list: outcome{sdk.RecoveryEvidenceRead, ""}, get: outcome{sdk.RecoveryEvidenceInvalid, ""}},
		"document over Fleet's limit": {row: wireEvidence("a"), response: &mdk.GetRecoveryEvidenceResponse{Summary: wireEvidence("a"), EvidenceJson: strings.Repeat("1", sdk.RecoveryEvidenceMaxBytes+1)},
			list: outcome{sdk.RecoveryEvidenceRead, ""}, get: outcome{sdk.RecoveryEvidenceTooLarge, ""}},
		"document over the connection's limit": {row: wireEvidence("a"), response: &mdk.GetRecoveryEvidenceResponse{Summary: wireEvidence("a"), EvidenceJson: strings.Repeat("1", maxReceiveBytes)},
			list: outcome{sdk.RecoveryEvidenceRead, ""}, get: outcome{sdk.RecoveryEvidenceTooLarge, "ResourceExhausted"}},
		"largest document": {row: wireEvidence("a"), response: &mdk.GetRecoveryEvidenceResponse{Summary: wireEvidence("a"), EvidenceJson: strings.Repeat("1", sdk.RecoveryEvidenceMaxBytes)},
			list: outcome{sdk.RecoveryEvidenceRead, ""}, get: outcome{sdk.RecoveryEvidenceRead, ""}},
	} {
		t.Run(name, func(t *testing.T) {
			wait := func(context.Context) {}
			if tc.hang {
				timeout := evidenceReadTimeout
				evidenceReadTimeout = 300 * time.Millisecond
				t.Cleanup(func() { evidenceReadTimeout = timeout })
				wait = func(ctx context.Context) { <-ctx.Done() }
			}
			d := newEvidenceDevice(t, &evidenceController{
				serverID: "ct1-a",
				list: func(ctx context.Context, _ *mdk.ListRecoveryEvidenceRequest) (*mdk.ListRecoveryEvidenceResponse, error) {
					wait(ctx)
					return &mdk.ListRecoveryEvidenceResponse{Evidence: []*mdk.RecoveryEvidenceSummary{tc.row}}, tc.err
				},
				get: func(ctx context.Context, _ *mdk.GetRecoveryEvidenceRequest) (*mdk.GetRecoveryEvidenceResponse, error) {
					wait(ctx)
					return tc.response, tc.err
				},
			})
			result, err := listEvidence(t, d)
			require.NoError(t, err)
			require.Equal(t, tc.list, outcome{result.Evidence.Outcome, result.Evidence.Code}, "list")
			result, err = getEvidence(t, d, "a")
			require.NoError(t, err)
			require.Equal(t, tc.get, outcome{result.Evidence.Outcome, result.Evidence.Code}, "get")
			require.Equal(t, []string{"ct1-a"}, result.ControllerIDs)
		})
	}
}

func TestRecoveryEvidenceNeedsThePairedController(t *testing.T) {
	controller := &evidenceController{serverID: "ct1-a", list: func(context.Context, *mdk.ListRecoveryEvidenceRequest) (*mdk.ListRecoveryEvidenceResponse, error) {
		return &mdk.ListRecoveryEvidenceResponse{Evidence: []*mdk.RecoveryEvidenceSummary{wireEvidence("a")}}, nil
	}}
	d := newEvidenceDevice(t, controller)
	controller.serverID = "ct1-replacement"
	result, err := listEvidence(t, d)
	require.NoError(t, err)
	require.Equal(t, sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceUnavailable, Code: "FailedPrecondition"}, *result.Evidence, "another controller's snapshots are not attributed")

	// Nothing listens at the saved address.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	offline := &Device{id: "ct1", clients: []*Client{{conn: conn, memberID: "ct1-a", system: mdk.NewSystemServiceClient(conn), boards: mdk.NewHashboardServiceClient(conn)}}}
	result, err = listEvidence(t, offline)
	require.NoError(t, err)
	require.Equal(t, sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceUnavailable, Code: "Unavailable"}, *result.Evidence)
}

// These do not describe the controller's state, so they stay errors.
func TestRecoveryEvidenceKeepsCredentialAndCallerErrors(t *testing.T) {
	d := newEvidenceDevice(t, &evidenceController{serverID: "ct1-a", list: func(context.Context, *mdk.ListRecoveryEvidenceRequest) (*mdk.ListRecoveryEvidenceResponse, error) {
		return nil, status.Error(codes.Unauthenticated, "bearer token required")
	}})
	_, err := listEvidence(t, d)
	require.Equal(t, codes.Unauthenticated, status.Code(err))

	ctx, cancel := context.WithCancel(t.Context())
	waiting := newEvidenceDevice(t, &evidenceController{serverID: "ct1-a", list: func(ctx context.Context, _ *mdk.ListRecoveryEvidenceRequest) (*mdk.ListRecoveryEvidenceResponse, error) {
		cancel()
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	_, err = waiting.ControllerRecords(ctx, sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindEvidenceList, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: evidenceBoard}})
	require.Error(t, err)

	_, err = d.ControllerRecords(t.Context(), sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindEvidenceList, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: "CT1-0001"}})
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
}

func TestCT1AdvertisesRecoveryEvidence(t *testing.T) {
	require.True(t, Capabilities()[sdk.CapabilityRecoveryEvidence])
}
