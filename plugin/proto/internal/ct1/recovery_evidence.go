package ct1

import (
	"context"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// evidenceReadTimeout is a variable only so tests can shorten it.
var evidenceReadTimeout = 10 * time.Second

// readRecoveryEvidence reads one board's snapshots from the controller's shared
// store, so either controller of an HA pair can answer. It returns an outcome
// for each answer the controller gave, and an error when it did not serve the
// read. The controller selects snapshots by MAC address alone, so a board that
// left the container keeps its snapshots.
func readRecoveryEvidence(ctx context.Context, boards mdk.HashboardServiceClient, req sdk.ControllerRecordsRequest) (sdk.RecoveryEvidenceResult, error) {
	ctx, cancel := context.WithTimeout(ctx, evidenceReadTimeout)
	defer cancel()
	read := listRecoveryEvidence
	if req.Kind == sdk.ControllerRecordsKindEvidence {
		read = getRecoveryEvidence
	}
	result, err := read(ctx, boards, *req.Evidence)
	if err != nil {
		return result, err
	}
	if (sdk.ControllerRecordsResult{Evidence: &result}).Validate(req) != nil {
		return sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceInvalid}, nil
	}
	return result, nil
}

func listRecoveryEvidence(ctx context.Context, boards mdk.HashboardServiceClient, q sdk.RecoveryEvidenceQuery) (sdk.RecoveryEvidenceResult, error) {
	response, err := boards.ListRecoveryEvidence(ctx, &mdk.ListRecoveryEvidenceRequest{Identifier: q.MACAddress, Limit: sdk.RecoveryEvidenceListLimit})
	if status.Code(err) == codes.Unimplemented {
		return evidenceOutcome(sdk.RecoveryEvidenceUnsupported, err), nil
	}
	if err != nil {
		return sdk.RecoveryEvidenceResult{}, err
	}
	wire := response.GetEvidence()
	result := sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead, LimitReached: len(wire) >= sdk.RecoveryEvidenceListLimit}
	for _, summary := range wire[:min(len(wire), sdk.RecoveryEvidenceListLimit)] {
		result.Snapshots = append(result.Snapshots, evidenceSummary(summary))
	}
	return result, nil
}

func getRecoveryEvidence(ctx context.Context, boards mdk.HashboardServiceClient, q sdk.RecoveryEvidenceQuery) (sdk.RecoveryEvidenceResult, error) {
	response, err := boards.GetRecoveryEvidence(ctx, &mdk.GetRecoveryEvidenceRequest{EvidenceId: q.EvidenceID})
	if err != nil {
		//nolint:exhaustive // Every other status means that the read was not served.
		switch status.Code(err) {
		case codes.NotFound:
			return evidenceOutcome(sdk.RecoveryEvidenceNotFound, err), nil
		case codes.Unimplemented:
			return evidenceOutcome(sdk.RecoveryEvidenceUnsupported, err), nil
		case codes.ResourceExhausted:
			// The response was over the connection's receive limit.
			return evidenceOutcome(sdk.RecoveryEvidenceTooLarge, err), nil
		}
		return sdk.RecoveryEvidenceResult{}, err
	}
	summary := evidenceSummary(response.GetSummary())
	if summary.EvidenceID == q.EvidenceID && summary.MACAddress != "" && summary.MACAddress != q.MACAddress {
		// The ID is another board's. This board has no such snapshot.
		return sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceNotFound}, nil
	}
	document := []byte(response.GetEvidenceJson())
	if len(document) > sdk.RecoveryEvidenceMaxBytes {
		return sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceTooLarge}, nil
	}
	return sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead, Snapshot: &sdk.RecoveryEvidenceSnapshot{Summary: summary, Document: document}}, nil
}

func evidenceOutcome(outcome sdk.RecoveryEvidenceOutcome, err error) sdk.RecoveryEvidenceResult {
	return sdk.RecoveryEvidenceResult{Outcome: outcome, Code: status.Code(err).String()}
}

// evidenceUnavailable reports a read that no controller served. A rejected
// credential, and a caller that left or ran out of time, stay errors: they do
// not describe the controller's state.
func evidenceUnavailable(ctx context.Context, result sdk.ControllerRecordsResult, err error) (sdk.ControllerRecordsResult, error) {
	if ctx.Err() != nil || status.Code(err) == codes.Unauthenticated {
		return sdk.ControllerRecordsResult{}, err
	}
	evidence := evidenceOutcome(sdk.RecoveryEvidenceUnavailable, err)
	return sdk.ControllerRecordsResult{ControllerIDs: result.ControllerIDs, Evidence: &evidence}, nil
}

func evidenceSummary(e *mdk.RecoveryEvidenceSummary) sdk.RecoveryEvidenceSummary {
	out := sdk.RecoveryEvidenceSummary{
		EvidenceID: e.GetEvidenceId(), EpisodeID: e.GetEpisodeId(), MACAddress: normalizedBoardMAC(e.GetMacAddress()),
		Trigger: e.GetTrigger(), CapturedBy: e.GetCapturedBy(), Truncated: e.GetTruncated(), PayloadBytes: e.GetPayloadBytes(),
	}
	for _, cause := range e.GetCauses() {
		out.Causes = append(out.Causes, cause.String())
	}
	if e.GetCapturedAt().IsValid() {
		out.CapturedAt = e.GetCapturedAt().AsTime().UTC()
	}
	return out
}
