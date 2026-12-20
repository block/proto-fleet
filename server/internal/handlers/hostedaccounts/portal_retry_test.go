package hostedaccounts_test

import (
	"fmt"
	"testing"

	"connectrpc.com/connect"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	domain "github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/stretchr/testify/require"
)

func portalFailedAssignment(t *testing.T, f rpcFixture, account domain.Account, secret string, board int64) *pb.ReviewRetryRequest {
	t.Helper()
	config := portalConfiguration(t, f, account, secret)
	operation := portalAssign(t, f, account.AccountID, secret, config, []int64{board})
	_, err := f.db.ExecContext(t.Context(), `UPDATE pool_configuration_operation_target SET state='failed',result_code='unavailable',attempts=1 WHERE operation_id=$1`, operation)
	require.NoError(t, err)
	result, err := f.configurations.GetOperation(t.Context(), keyRequest(&pb.GetOperationRequest{AccountId: account.AccountID, OperationId: operation}, secret, account.AccountID))
	require.NoError(t, err)
	require.Len(t, result.Msg.Targets, 1)
	require.Equal(t, "failed", result.Msg.Targets[0].State)
	target := result.Msg.Targets[0]
	require.Equal(t, "hashboard_installation", target.Kind)
	return &pb.ReviewRetryRequest{AccountId: account.AccountID, OperationId: operation, Targets: []*pb.RetryTarget{{Kind: target.Kind, TargetId: target.TargetId}}}
}

func TestPortalRetryWorkflow(t *testing.T) {
	f := newRPCFixture(t)
	account := f.account(t, "Retry", f.host, domain.AllCapabilities)
	board := portalBoard(t, f, account.ID)
	key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Original", Capabilities: 7}, f.cookie, account.AccountID))
	require.NoError(t, err)
	request := portalFailedAssignment(t, f, account, key.Msg.Secret, board)
	// Retry needs View + ChangePools, not library-management authority. It must
	// record the retrying key rather than reuse the original operation's identity.
	retryKey, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Retry", Capabilities: 5}, f.cookie, account.AccountID))
	require.NoError(t, err)
	review, err := f.configurations.ReviewRetry(t.Context(), keyRequest(request, retryKey.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	confirmation := &pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: review.Msg.ReviewId}
	saved, err := f.configurations.ConfirmReview(t.Context(), keyRequest(confirmation, retryKey.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.NotEmpty(t, saved.Msg.OperationId)
	require.NotEqual(t, request.OperationId, saved.Msg.OperationId)
	replay, err := f.configurations.ConfirmReview(t.Context(), keyRequest(confirmation, retryKey.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.Equal(t, saved.Msg.OperationId, replay.Msg.OperationId)
	result, err := f.configurations.GetOperation(t.Context(), keyRequest(&pb.GetOperationRequest{AccountId: account.AccountID, OperationId: saved.Msg.OperationId}, retryKey.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.Len(t, result.Msg.Targets, 1)
	require.Equal(t, request.Targets[0].TargetId, result.Msg.Targets[0].TargetId)
	require.Equal(t, "pending", result.Msg.Targets[0].State)
	var originalKey, savedKey int64
	var keyName string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT api_key_id FROM pool_configuration_operation WHERE operation_id=$1`, request.OperationId).Scan(&originalKey))
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT o.api_key_id,k.name FROM pool_configuration_operation o JOIN api_key k ON k.id=o.api_key_id WHERE o.operation_id=$1`, saved.Msg.OperationId).Scan(&savedKey, &keyName))
	require.NotEqual(t, originalKey, savedKey)
	require.Equal(t, "Retry", keyName)
}

func TestPortalRetryRejectsUnauthorizedChanges(t *testing.T) {
	for _, failure := range []string{"narrowed_before_review", "foreign_target", "reallocated_before_review", "narrowed_before_confirmation", "reallocated_before_confirmation"} {
		t.Run(failure, func(t *testing.T) {
			f := newRPCFixture(t)
			account := f.account(t, "Retry", f.host, domain.AllCapabilities)
			sibling := f.account(t, "Other", f.host, domain.AllCapabilities)
			board, foreign := portalBoard(t, f, account.ID), portalBoard(t, f, sibling.ID)
			key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
			require.NoError(t, err)
			request := portalFailedAssignment(t, f, account, key.Msg.Secret, board)
			restrict := func() {
				switch failure {
				case "narrowed_before_review", "narrowed_before_confirmation":
					_, err = f.db.ExecContext(t.Context(), `UPDATE hosted_account_key SET capabilities=1 WHERE account_id=$1`, account.ID)
				case "reallocated_before_review", "reallocated_before_confirmation":
					_, err = f.db.ExecContext(t.Context(), `UPDATE hosted_account_asset SET client_id=$2,revision=revision+1 WHERE hashboard_id=$1`, board, sibling.ID)
				case "foreign_target":
					err = f.db.QueryRowContext(t.Context(), `SELECT id FROM hashboard_installation WHERE hashboard_id=$1 AND removed_at IS NULL`, foreign).Scan(&request.Targets[0].TargetId)
				}
				require.NoError(t, err)
			}
			confirmFailure := failure == "narrowed_before_confirmation" || failure == "reallocated_before_confirmation"
			if !confirmFailure {
				restrict()
			}
			review, err := f.configurations.ReviewRetry(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
			if confirmFailure {
				require.NoError(t, err)
				restrict()
				_, err = f.configurations.ConfirmReview(t.Context(), keyRequest(&pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: review.Msg.ReviewId}, key.Msg.Secret, account.AccountID))
			}
			require.Error(t, err)
			if failure == "narrowed_before_review" || failure == "narrowed_before_confirmation" {
				require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			}
			var current string
			var count int
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT operation_id FROM pool_configuration_assignment WHERE organization_id=$1 AND target_kind='hashboard_installation'`, f.org).Scan(&current))
			require.Equal(t, request.OperationId, current)
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_configuration_operation WHERE organization_id=$1`, f.org).Scan(&count))
			require.Equal(t, 1, count, "denied retries must not queue work")
		})
	}
}

func TestPortalRetryCannotConfirmRemoval(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("keep=%t", keep), func(t *testing.T) {
			f := newRPCFixture(t)
			account := f.account(t, "Removal retry", f.host, domain.AllCapabilities)
			board := portalBoard(t, f, account.ID)
			key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
			require.NoError(t, err)
			request := portalFailedAssignment(t, f, account, key.Msg.Secret, board)
			// Build a session-owned removal review, then seed a failed operation without
			// contacting hardware. Neither removal kind may be advanced by an account key.
			review, err := f.configurations.ReviewAssignment(t.Context(), rpcRequest(&pb.ReviewAssignmentRequest{AccountId: account.AccountID, RemovalTarget: request.Targets[0]}, f.cookie, account.AccountID))
			require.NoError(t, err)
			queued, err := sqlc.New(f.db).EnqueuePoolRemoval(t.Context(), sqlc.EnqueuePoolRemovalParams{ReviewID: review.Msg.ReviewId, KeepDeviceSettings: keep})
			require.NoError(t, err)
			require.EqualValues(t, 1, queued)
			request.OperationId = review.Msg.ReviewId
			_, err = f.db.ExecContext(t.Context(), `UPDATE pool_configuration_operation_target SET state='failed',result_code='unavailable' WHERE operation_id=$1`, request.OperationId)
			require.NoError(t, err)
			var before, after int
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_configuration_review WHERE organization_id=$1`, f.org).Scan(&before))
			_, err = f.configurations.ReviewRetry(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_configuration_review WHERE organization_id=$1`, f.org).Scan(&after))
			require.Equal(t, before, after, "key retries must not create removal reviews")
			var retired bool
			var state string
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT retired_at IS NOT NULL FROM pool_configuration_assignment WHERE organization_id=$1`, f.org).Scan(&retired))
			require.False(t, retired)
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT state FROM pool_configuration_operation_target WHERE operation_id=$1`, request.OperationId).Scan(&state))
			require.Equal(t, "failed", state)
		})
	}
}
