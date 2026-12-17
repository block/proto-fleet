package hostedaccounts_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	domain "github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPortalWorkerNames(t *testing.T) {
	for _, tc := range []struct {
		name   string
		choice *pb.HashboardWorkerName
		want   string
		mode   string
	}{
		{"preserve", nil, "existing", "custom"},
		{"custom", &pb.HashboardWorkerName{Mode: "custom", Name: "customer-rig"}, "customer-rig", "custom"},
		{"mac", &pb.HashboardWorkerName{Mode: "mac_address"}, "02:00:00:00:00:01", "mac_address"},
		{"none", &pb.HashboardWorkerName{Mode: "none"}, "", "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRPCFixture(t)
			account := f.account(t, "Portal names", f.host, domain.AllCapabilities)
			boards := []int64{portalBoard(t, f, account.ID), portalBoard(t, f, account.ID)}
			_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata='{"macAddress":"02:00:00:00:00:02"}' WHERE hashboard_id=$1`, boards[1])
			require.NoError(t, err)
			_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard SET worker_name='existing',worker_name_mode='custom' WHERE org_id=$1`, f.org)
			require.NoError(t, err)
			key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
			require.NoError(t, err)
			request := &pb.SetHashboardPoolsRequest{AccountId: account.AccountID, RequestId: uuid.NewString(), HashboardIds: boards, Pools: []*pb.HashboardPoolInput{{Url: "stratum+tcp://pool.example", Username: "customer"}}, WorkerName: tc.choice}
			result, err := f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
			require.NoError(t, err)
			status, err := f.configurations.GetHashboardPoolStatus(t.Context(), keyRequest(&pb.GetHashboardPoolStatusRequest{AccountId: account.AccountID, HashboardIds: boards}, key.Msg.Secret, account.AccountID))
			require.NoError(t, err)
			require.Len(t, status.Msg.Boards, 2)
			for _, board := range status.Msg.Boards {
				want := tc.want
				if tc.mode == "mac_address" && board.HashboardId == boards[1] {
					want = "02:00:00:00:00:02"
				}
				var name, mode string
				require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT worker_name,worker_name_mode FROM hashboard WHERE id=$1`, board.HashboardId).Scan(&name, &mode))
				require.Equal(t, want, name)
				require.Equal(t, tc.mode, mode)
				require.NotNil(t, board.WorkerName)
				require.Equal(t, tc.mode, board.WorkerName.Mode)
				require.NotNil(t, board.EffectiveWorkerName)
				require.Equal(t, want, *board.EffectiveWorkerName)
				expected := "customer"
				if want != "" {
					expected += "." + want
				}
				require.Len(t, board.Expected, 1)
				require.Equal(t, expected, board.Expected[0].Username)
			}
			again, err := f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
			require.NoError(t, err)
			require.Equal(t, result.Msg.OperationId, again.Msg.OperationId)
			request.WorkerName = &pb.HashboardWorkerName{Mode: "custom", Name: "different"}
			_, err = f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
			require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
		})
	}
}

func TestPortalWorkerNameFailureRollsBackSubmission(t *testing.T) {
	for _, failure := range []string{"invalid_mode", "empty_custom", "invalid_custom", "ignored_name", "invalid_mac", "render_too_long", "work_insert", "worker_update", "foreign_board", "read_key", "manage_only_key", "change_only_key"} {
		t.Run(failure, func(t *testing.T) {
			f := newRPCFixture(t)
			account := f.account(t, "Portal rollback", f.host, domain.AllCapabilities)
			board := portalBoard(t, f, account.ID)
			_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard SET worker_name='before',worker_name_mode='custom' WHERE id=$1`, board)
			require.NoError(t, err)
			capabilities := uint64(7)
			switch failure {
			case "read_key":
				capabilities = 1
			case "manage_only_key":
				capabilities = 3
			case "change_only_key":
				capabilities = 5
			}
			key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: capabilities}, f.cookie, account.AccountID))
			require.NoError(t, err)
			request := &pb.SetHashboardPoolsRequest{AccountId: account.AccountID, RequestId: uuid.NewString(), HashboardIds: []int64{board}, Pools: []*pb.HashboardPoolInput{{Url: "stratum+tcp://pool.example", Username: "customer"}}, WorkerName: &pb.HashboardWorkerName{Mode: "custom", Name: "after"}}
			switch failure {
			case "invalid_mode":
				request.WorkerName.Mode = "invalid"
			case "empty_custom":
				request.WorkerName.Name = ""
			case "invalid_custom":
				request.WorkerName.Name = "not valid"
			case "ignored_name":
				request.WorkerName.Mode = "none"
			case "invalid_mac":
				request.WorkerName = &pb.HashboardWorkerName{Mode: "mac_address"}
				_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata='{"macAddress":"invalid"}' WHERE hashboard_id=$1`, board)
				require.NoError(t, err)
			case "render_too_long":
				request.Pools[0].Username = strings.Repeat("x", 252)
			case "work_insert":
				_, err = f.db.ExecContext(t.Context(), `CREATE FUNCTION reject_portal_work() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test work insertion failure'; END $$; CREATE TRIGGER reject_portal_work BEFORE INSERT ON pool_configuration_operation_target FOR EACH ROW EXECUTE FUNCTION reject_portal_work()`)
				require.NoError(t, err)
			case "worker_update":
				_, err = f.db.ExecContext(t.Context(), `CREATE FUNCTION reject_portal_name() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test worker name failure'; END $$; CREATE TRIGGER reject_portal_name BEFORE UPDATE OF worker_name ON hashboard FOR EACH ROW EXECUTE FUNCTION reject_portal_name()`)
				require.NoError(t, err)
			case "foreign_board":
				sibling := f.account(t, "Sibling", f.host, domain.AllCapabilities)
				request.HashboardIds = append(request.HashboardIds, portalBoard(t, f, sibling.ID))
			}
			_, err = f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
			require.Error(t, err)
			var name string
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT worker_name FROM hashboard WHERE id=$1`, board).Scan(&name))
			require.Equal(t, "before", name)
			for _, table := range []string{"pool_configuration", "pool_configuration_assignment", "pool_configuration_operation", "pool_portal_request"} {
				var count int
				require.NoError(t, f.db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&count))
				require.Zero(t, count, table)
			}
		})
	}
}

func TestPortalPreservesUnsetWorkerName(t *testing.T) {
	f := newRPCFixture(t)
	account := f.account(t, "Portal defaults", f.host, domain.AllCapabilities)
	board := portalBoard(t, f, account.ID)
	key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
	require.NoError(t, err)
	statusRequest := &pb.GetHashboardPoolStatusRequest{AccountId: account.AccountID, HashboardIds: []int64{board}}
	before, err := f.configurations.GetHashboardPoolStatus(t.Context(), keyRequest(statusRequest, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.Nil(t, before.Msg.Boards[0].WorkerName)
	require.NotNil(t, before.Msg.Boards[0].EffectiveWorkerName)
	_, err = f.configurations.SetHashboardPools(t.Context(), keyRequest(&pb.SetHashboardPoolsRequest{AccountId: account.AccountID, RequestId: uuid.NewString(), HashboardIds: []int64{board}, Pools: []*pb.HashboardPoolInput{{Url: "stratum+tcp://pool.example", Username: "customer"}}}, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	after, err := f.configurations.GetHashboardPoolStatus(t.Context(), keyRequest(statusRequest, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.Nil(t, after.Msg.Boards[0].WorkerName)
	require.Equal(t, before.Msg.Boards[0].EffectiveWorkerName, after.Msg.Boards[0].EffectiveWorkerName)
	var unset bool
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT worker_name IS NULL FROM hashboard WHERE id=$1`, board).Scan(&unset))
	require.True(t, unset)
}

func TestPortalValidatesFinalCombinedUsername(t *testing.T) {
	f := newRPCFixture(t)
	account := f.account(t, "Portal combined", f.host, domain.AllCapabilities)
	board := portalBoard(t, f, account.ID)
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard SET worker_name=$2,worker_name_mode='custom' WHERE id=$1`, board, strings.Repeat("x", 100))
	require.NoError(t, err)
	key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
	require.NoError(t, err)
	_, err = f.configurations.SetHashboardPools(t.Context(), keyRequest(&pb.SetHashboardPoolsRequest{AccountId: account.AccountID, RequestId: uuid.NewString(), HashboardIds: []int64{board}, Pools: []*pb.HashboardPoolInput{{Url: "stratum+tcp://pool.example", Username: strings.Repeat("p", 250)}}, WorkerName: &pb.HashboardWorkerName{Mode: "none"}}, key.Msg.Secret, account.AccountID))
	require.NoError(t, err, "the removed suffix must not count against the final username length")
}
