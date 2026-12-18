package hostedaccounts_test

import (
	"testing"

	"github.com/block/proto-fleet/server/migrations"

	"google.golang.org/protobuf/proto"

	"connectrpc.com/connect"
	fleetpb "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	domain "github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/stretchr/testify/require"
)

func portalConfiguration(t *testing.T, f rpcFixture, account domain.Account, secret string) *pb.Configuration {
	t.Helper()
	// The first configuration becomes the default and requires an interactive user.
	_, err := f.configurations.CreateConfiguration(t.Context(), rpcRequest(&pb.CreateConfigurationRequest{AccountId: account.AccountID, Configuration: &pb.ConfigurationInput{Name: "Default", Pools: []*pb.PoolInput{{Url: "stratum+tcp://default.example", Username: "default"}}}}, f.cookie, account.AccountID))
	require.NoError(t, err)
	password := "private-pool-secret"
	result, err := f.configurations.CreateConfiguration(t.Context(), keyRequest(&pb.CreateConfigurationRequest{AccountId: account.AccountID, Configuration: &pb.ConfigurationInput{Name: "Customer", Pools: []*pb.PoolInput{{Url: "stratum+tcp://pool.example", Username: "payout", Password: &password, WorkerTemplate: "{miner_name}"}}}}, secret, account.AccountID))
	require.NoError(t, err)
	return result.Msg.Configuration
}

func portalAssign(t *testing.T, f rpcFixture, accountID, secret string, config *pb.Configuration, boards []int64) string {
	t.Helper()
	review, err := f.configurations.ReviewAssignment(t.Context(), keyRequest(&pb.ReviewAssignmentRequest{AccountId: accountID, ConfigurationId: config.ConfigurationId, ExpectedVersion: config.Version, Boards: &pb.BoardSelection{HashboardIds: boards}}, secret, accountID))
	require.NoError(t, err)
	request := &pb.ConfirmReviewRequest{AccountId: accountID, ReviewId: review.Msg.ReviewId}
	saved, err := f.configurations.ConfirmReview(t.Context(), keyRequest(request, secret, accountID))
	require.NoError(t, err)
	require.NotEmpty(t, saved.Msg.OperationId)
	replay, err := f.configurations.ConfirmReview(t.Context(), keyRequest(request, secret, accountID))
	require.NoError(t, err)
	require.Equal(t, saved.Msg.OperationId, replay.Msg.OperationId)
	return saved.Msg.OperationId
}

func TestPortalExistingConfigurationWorkflow(t *testing.T) {
	f := newRPCFixture(t)
	account := f.account(t, "Portal", f.host, domain.AllCapabilities)
	boards := []int64{portalBoard(t, f, account.ID), portalBoard(t, f, account.ID)}
	key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
	require.NoError(t, err)
	config := portalConfiguration(t, f, account, key.Msg.Secret)
	first := portalAssign(t, f, account.AccountID, key.Msg.Secret, config, boards[:1])
	second := portalAssign(t, f, account.AccountID, key.Msg.Secret, config, boards[1:])
	require.NotEqual(t, first, second)
	status, err := f.configurations.GetHashboardPoolStatus(t.Context(), keyRequest(&pb.GetHashboardPoolStatusRequest{AccountId: account.AccountID, HashboardIds: boards}, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.Len(t, status.Msg.Boards, 2)
	for _, board := range status.Msg.Boards {
		require.Equal(t, config.ConfigurationId, board.ConfigurationId)
		require.Equal(t, "pending", board.State)
		require.Nil(t, board.WorkerName)
	}
	require.NotContains(t, string(mustProtoJSON(t, status.Msg)), "private-pool-secret")
	var count int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_configuration WHERE account_id=$1`, account.ID).Scan(&count))
	require.Equal(t, 2, count, "one default and one reused customer configuration")
	_, err = f.configurations.GetOperation(t.Context(), keyRequest(&pb.GetOperationRequest{AccountId: account.AccountID, OperationId: first}, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	down, err := migrations.Current.ReadFile("current/001127_shared_portal_hashboard_pools.down.sql")
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), string(down))
	require.ErrorContains(t, err, "portal pool history")
}

func TestPortalExistingWorkerNameWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name       string
		option     *fleetpb.WorkerNameOptions
		want, mode string
	}{
		{"custom", &fleetpb.WorkerNameOptions{Mode: fleetpb.WorkerNameMode_WORKER_NAME_MODE_CUSTOM, Name: proto.String("customer-rig")}, "customer-rig", "custom"},
		{"mac", &fleetpb.WorkerNameOptions{Mode: fleetpb.WorkerNameMode_WORKER_NAME_MODE_MAC_ADDRESS}, "02:00:00:00:00:01", "mac_address"},
		{"none", &fleetpb.WorkerNameOptions{Mode: fleetpb.WorkerNameMode_WORKER_NAME_MODE_NONE}, "", "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRPCFixture(t)
			account := f.account(t, "Names", f.host, domain.AllCapabilities)
			boards := []int64{portalBoard(t, f, account.ID), portalBoard(t, f, account.ID)}
			_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata='{"macAddress":"02:00:00:00:00:02"}' WHERE hashboard_id=$1`, boards[1])
			require.NoError(t, err)
			key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
			require.NoError(t, err)
			config := portalConfiguration(t, f, account, key.Msg.Secret)
			portalAssign(t, f, account.AccountID, key.Msg.Secret, config, boards)
			review, err := f.fleet.ReviewWorkerNames(t.Context(), keyRequest(&fleetpb.ReviewWorkerNamesRequest{AccountId: account.AccountID, HashboardIds: boards, WorkerName: tc.option}, key.Msg.Secret, account.AccountID))
			require.NoError(t, err)
			require.Len(t, review.Msg.Reviews, 1)
			var unset bool
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT worker_name IS NULL FROM hashboard WHERE id=$1`, boards[0]).Scan(&unset))
			require.True(t, unset, "review does not save names")
			saved, err := f.configurations.ConfirmReview(t.Context(), keyRequest(&pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: review.Msg.Reviews[0].ReviewId}, key.Msg.Secret, account.AccountID))
			require.NoError(t, err)
			require.NotEmpty(t, saved.Msg.OperationId)
			status, err := f.configurations.GetHashboardPoolStatus(t.Context(), keyRequest(&pb.GetHashboardPoolStatusRequest{AccountId: account.AccountID, HashboardIds: boards}, key.Msg.Secret, account.AccountID))
			require.NoError(t, err)
			for _, board := range status.Msg.Boards {
				want := tc.want
				if tc.mode == "mac_address" && board.HashboardId == boards[1] {
					want = "02:00:00:00:00:02"
				}
				require.NotNil(t, board.WorkerName)
				require.Equal(t, tc.mode, board.WorkerName.Mode)
				require.NotNil(t, board.EffectiveWorkerName)
				require.Equal(t, want, *board.EffectiveWorkerName)
				expected := "payout"
				if want != "" {
					expected += "." + want
				}
				require.Equal(t, expected, board.Expected[0].Username)
			}
		})
	}
}

func TestPortalExistingWorkflowRejectsUnauthorizedChanges(t *testing.T) {
	f := newRPCFixture(t)
	account := f.account(t, "Portal", f.host, domain.AllCapabilities)
	sibling := f.account(t, "Sibling", f.host, domain.AllCapabilities)
	board, foreign := portalBoard(t, f, account.ID), portalBoard(t, f, sibling.ID)
	key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
	require.NoError(t, err)
	config := portalConfiguration(t, f, account, key.Msg.Secret)
	portalAssign(t, f, account.AccountID, key.Msg.Secret, config, []int64{board})
	for _, capabilities := range []uint64{1, 3, 5, 7} {
		limited, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Limited", Capabilities: capabilities}, f.cookie, account.AccountID))
		require.NoError(t, err)
		_, err = f.fleet.ReviewWorkerNames(t.Context(), keyRequest(&fleetpb.ReviewWorkerNamesRequest{AccountId: account.AccountID, HashboardIds: []int64{board}, WorkerName: &fleetpb.WorkerNameOptions{Mode: fleetpb.WorkerNameMode_WORKER_NAME_MODE_CUSTOM, Name: proto.String("new")}}, limited.Msg.Secret, account.AccountID))
		if capabilities&4 == 0 {
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		} else {
			require.NoError(t, err)
		}
		_, err = f.configurations.ReviewAssignment(t.Context(), keyRequest(&pb.ReviewAssignmentRequest{AccountId: account.AccountID, ConfigurationId: config.ConfigurationId, ExpectedVersion: config.Version, Boards: &pb.BoardSelection{HashboardIds: []int64{board, foreign}}}, limited.Msg.Secret, account.AccountID))
		require.Error(t, err)
	}
	_, err = f.fleet.ReviewWorkerNames(t.Context(), keyRequest(&fleetpb.ReviewWorkerNamesRequest{AccountId: sibling.AccountID, HashboardIds: []int64{foreign}, WorkerName: &fleetpb.WorkerNameOptions{Mode: fleetpb.WorkerNameMode_WORKER_NAME_MODE_NONE}}, key.Msg.Secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = f.configurations.GetHashboardPoolStatus(t.Context(), keyRequest(&pb.GetHashboardPoolStatusRequest{AccountId: account.AccountID, HashboardIds: []int64{foreign}}, key.Msg.Secret, account.AccountID))
	require.Error(t, err)
	review, err := f.configurations.ReviewAssignment(t.Context(), keyRequest(&pb.ReviewAssignmentRequest{AccountId: account.AccountID, ConfigurationId: config.ConfigurationId, ExpectedVersion: config.Version, Boards: &pb.BoardSelection{HashboardIds: []int64{board}}}, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hosted_account_key SET capabilities=1 WHERE account_id=$1`, account.ID)
	require.NoError(t, err)
	_, err = f.configurations.ConfirmReview(t.Context(), keyRequest(&pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: review.Msg.ReviewId}, key.Msg.Secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}

func TestPortalWorkerNameConfirmationRechecksOwnershipAndRollsBack(t *testing.T) {
	for _, failure := range []string{"foreign_board", "reallocated", "work_insert"} {
		t.Run(failure, func(t *testing.T) {
			f := newRPCFixture(t)
			account := f.account(t, "Names", f.host, domain.AllCapabilities)
			sibling := f.account(t, "Other", f.host, domain.AllCapabilities)
			board, foreign := portalBoard(t, f, account.ID), portalBoard(t, f, sibling.ID)
			key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
			require.NoError(t, err)
			config := portalConfiguration(t, f, account, key.Msg.Secret)
			operation := portalAssign(t, f, account.AccountID, key.Msg.Secret, config, []int64{board})
			boards := []int64{board}
			if failure == "foreign_board" {
				boards = append(boards, foreign)
			}
			review, err := f.fleet.ReviewWorkerNames(t.Context(), keyRequest(&fleetpb.ReviewWorkerNamesRequest{AccountId: account.AccountID, HashboardIds: boards, WorkerName: &fleetpb.WorkerNameOptions{Mode: fleetpb.WorkerNameMode_WORKER_NAME_MODE_CUSTOM, Name: proto.String("new-worker")}}, key.Msg.Secret, account.AccountID))
			if failure == "foreign_board" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			switch failure {
			case "reallocated":
				_, err = f.db.ExecContext(t.Context(), `UPDATE hosted_account_asset SET client_id=$2,revision=revision+1 WHERE hashboard_id=$1`, board, sibling.ID)
			case "work_insert":
				_, err = f.db.ExecContext(t.Context(), `CREATE FUNCTION reject_portal_work() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test work insertion failure'; END $$; CREATE TRIGGER reject_portal_work BEFORE INSERT ON pool_configuration_operation_target FOR EACH ROW EXECUTE FUNCTION reject_portal_work()`)
			}
			require.NoError(t, err)
			_, err = f.configurations.ConfirmReview(t.Context(), keyRequest(&pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: review.Msg.Reviews[0].ReviewId}, key.Msg.Secret, account.AccountID))
			require.Error(t, err)
			var unset bool
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT worker_name IS NULL FROM hashboard WHERE id=$1`, board).Scan(&unset))
			require.True(t, unset)
			var current string
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT a.operation_id FROM pool_configuration_assignment a JOIN hashboard_installation i ON i.id=a.target_id WHERE a.target_kind='hashboard_installation' AND i.hashboard_id=$1`, board).Scan(&current))
			require.Equal(t, operation, current)
		})
	}
}
