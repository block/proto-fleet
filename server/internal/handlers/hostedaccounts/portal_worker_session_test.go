package hostedaccounts_test

import (
	"testing"

	"connectrpc.com/connect"
	fleetpb "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	domain "github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPortalWorkerNameSessionPermissions(t *testing.T) {
	f := newRPCFixture(t)
	// This client administrator has no host role or miner worker-name permission.
	username := "client-" + uuid.NewString()
	user := f.addUser(t, username, false)
	account := f.account(t, "Session names", user, domain.AllCapabilities)
	cookie := f.login(t, username).Header().Get("Set-Cookie")
	board := portalBoard(t, f, account.ID)
	created, err := f.configurations.CreateConfiguration(t.Context(), rpcRequest(&pb.CreateConfigurationRequest{AccountId: account.AccountID, Configuration: &pb.ConfigurationInput{Name: "Default", Pools: []*pb.PoolInput{{Url: "stratum+tcp://pool.example", Username: "payout", WorkerTemplate: "{miner_name}"}}}}, cookie, account.AccountID))
	require.NoError(t, err)
	config := created.Msg.Configuration
	assignment, err := f.configurations.ReviewAssignment(t.Context(), rpcRequest(&pb.ReviewAssignmentRequest{AccountId: account.AccountID, ConfigurationId: config.ConfigurationId, ExpectedVersion: config.Version, Boards: &pb.BoardSelection{HashboardIds: []int64{board}}}, cookie, account.AccountID))
	require.NoError(t, err)
	_, err = f.configurations.ConfirmReview(t.Context(), rpcRequest(&pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: assignment.Msg.ReviewId, Password: rpcPassword}, cookie, account.AccountID))
	require.NoError(t, err)
	request := &fleetpb.ReviewWorkerNamesRequest{AccountId: account.AccountID, HashboardIds: []int64{board}, WorkerName: &fleetpb.WorkerNameOptions{Mode: fleetpb.WorkerNameMode_WORKER_NAME_MODE_MAC_ADDRESS}}
	review, err := f.fleet.ReviewWorkerNames(t.Context(), rpcRequest(request, cookie, account.AccountID))
	require.NoError(t, err, "account capability permits naming without host worker-name permission")
	require.Len(t, review.Msg.Reviews, 1)
	_, err = f.configurations.ConfirmReview(t.Context(), rpcRequest(&pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: review.Msg.Reviews[0].ReviewId}, cookie, account.AccountID))
	require.Error(t, err, "sessions still require password approval")
	_, err = f.configurations.ConfirmReview(t.Context(), rpcRequest(&pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: review.Msg.Reviews[0].ReviewId, Password: rpcPassword}, cookie, account.AccountID))
	require.NoError(t, err)
	require.NoError(t, f.accounts.ConfigureChild(t.Context(), f.host, f.org, account.AccountID, domain.AllCapabilities&^domain.ChangePools, false))
	_, err = f.fleet.ReviewWorkerNames(t.Context(), rpcRequest(request, cookie, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "account sessions require ChangePools")
	request.AccountId = ""
	_, err = f.fleet.ReviewWorkerNames(t.Context(), rpcRequest(request, cookie, ""))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "operator requests still require host worker-name permission")
}
