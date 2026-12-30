package mininggroups

import (
	"context"
	"testing"

	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDefaultReturnSkipsOfflineBoardsAlreadyInDefault(t *testing.T) {
	ctx, f, firmware, ids := newDefaultReturnFixture(t)
	offline := addDefaultReturnOfflineTestBoard(t, ctx, f, ids[0])
	firmware.snapshot.Groups[0].MACs = []string{historicalBoardMAC}
	firmware.snapshot.Groups[1].MACs = []string{"02:00:00:00:00:01"}
	stalePoolBoard(t, ctx, f, offline)
	_, err := f.service.GetState(ctx, f.target.DeviceIdentifier)
	require.NoError(t, err)
	review := reviewDefaultReturn(t, ctx, f, nil)
	require.Len(t, review.Boards, 1)
	require.Equal(t, ids[0], review.Boards[0].HashboardID)
	_, err = f.service.ReturnToDefault(ctx, f.target.DeviceIdentifier, review.Token, uuid.NewString(), ids)
	require.NoError(t, err)
	for range 5 {
		f.reconcile(t, ctx)
	}
	require.Equal(t, statusComplete, f.state(t).Status)
	for _, call := range firmware.calls {
		if call.Action == "transfer" {
			require.Equal(t, []string{"02:00:00:00:00:01"}, call.MACs)
		}
	}
}

func TestDefaultReturnContinuesAfterReturnedBoardGoesOffline(t *testing.T) {
	ctx, f, firmware, ids := newDefaultReturnFixture(t)
	second := addDefaultReturnOfflineTestBoard(t, ctx, f, ids[0])
	ids = append(ids, second)
	firmware.snapshot.Groups[1].MACs = []string{"02:00:00:00:00:01"}
	firmware.snapshot.Groups = append(firmware.snapshot.Groups, sdk.MiningGroup{ID: "second", Revision: 1, MACs: []string{historicalBoardMAC}})
	_, err := f.service.GetState(ctx, f.target.DeviceIdentifier)
	require.NoError(t, err)
	review := reviewDefaultReturn(t, ctx, f, nil)
	require.Len(t, review.Boards, 2)
	_, err = f.service.ReturnToDefault(ctx, f.target.DeviceIdentifier, review.Token, uuid.NewString(), ids)
	require.NoError(t, err)
	for range 3 {
		f.reconcile(t, ctx)
	}
	require.Contains(t, firmware.snapshot.Groups[0].MACs, "02:00:00:00:00:01")
	stalePoolBoard(t, ctx, f, ids[0])
	for range 5 {
		f.reconcile(t, ctx)
	}
	require.Equal(t, statusComplete, f.state(t).Status)
	require.ElementsMatch(t, []string{"02:00:00:00:00:01", historicalBoardMAC}, firmware.snapshot.Groups[0].MACs)
	var transfers [][]string
	for _, call := range firmware.calls {
		if call.Action == "transfer" {
			transfers = append(transfers, call.MACs)
		}
	}
	require.Equal(t, [][]string{{"02:00:00:00:00:01"}, {historicalBoardMAC}}, transfers)
}

func TestDefaultReturnDoesNotSkipOfflineBoardsThatStillNeedTransfer(t *testing.T) {
	ctx, f, _, ids := newDefaultReturnFixture(t)
	stalePoolBoard(t, ctx, f, ids[0])
	reviews, err := f.service.ReviewReturnToDefault(ctx, f.target.DeviceIdentifier, ids)
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	require.Contains(t, reviews[0].BlockedReason, "inventory")
	require.Empty(t, reviews[0].Token)
}

func addDefaultReturnOfflineTestBoard(t *testing.T, ctx context.Context, f retryFixture, first int64) int64 {
	t.Helper()
	_, err := f.conn.ExecContext(ctx, `DELETE FROM hashboard_slot WHERE module_id=(SELECT module_id FROM hashboard_installation WHERE hashboard_id=$1 AND removed_at IS NULL) AND position=2 AND hashboard_id IS NULL`, first)
	require.NoError(t, err)
	return addHistoricalPoolBoard(t, ctx, f, first)
}

func TestDefaultReturnKeepsOfflineBoardInUnresolvedTransfer(t *testing.T) {
	ctx, f, firmware, ids := newDefaultReturnFixture(t)
	review := reviewDefaultReturn(t, ctx, f, ids)
	_, err := f.service.ReturnToDefault(ctx, f.target.DeviceIdentifier, review.Token, uuid.NewString(), ids)
	require.NoError(t, err)
	f.reconcile(t, ctx)
	prepared := f.state(t)
	firmware.loseReply = true
	f.reconcile(t, ctx)
	// The controller completes the move, but Fleet still lacks its receipt.
	_, err = firmware.MiningGroups(ctx, sdk.MiningGroupRequest{Action: "operation", GroupID: "transfer-1"})
	require.NoError(t, err)
	require.Contains(t, firmware.snapshot.Groups[0].MACs, "02:00:00:00:00:01")
	stalePoolBoard(t, ctx, f, ids[0])
	firmware.calls = nil
	f.reconcile(t, ctx)
	require.Equal(t, "blocked", f.state(t).Status)
	require.Equal(t, prepared.StepKey, f.state(t).StepKey)
	require.Empty(t, firmware.calls, "the unresolved transfer still requires its affected board")
}
