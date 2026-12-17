package mininggroups

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDefaultReturnContainerReviewExcludesUnassignedBoards(t *testing.T) {
	ctx, f, firmware, ids := newDefaultReturnFixture(t)
	unassigned := addDefaultReturnOfflineTestBoard(t, ctx, f, ids[0])
	firmware.snapshot.Groups[1].MACs = []string{"02:00:00:00:00:01"}
	stalePoolBoard(t, ctx, f, unassigned)
	_, err := f.service.GetState(ctx, f.target.DeviceIdentifier)
	require.NoError(t, err)
	review := reviewDefaultReturn(t, ctx, f, nil)
	require.Len(t, review.Boards, 1)
	require.Equal(t, ids[0], review.Boards[0].HashboardID)
	_, err = f.service.ReturnToDefault(ctx, f.target.DeviceIdentifier, review.Token, uuid.NewString(), []int64{review.Boards[0].HashboardID})
	require.NoError(t, err)
	for range 5 {
		f.reconcile(t, ctx)
	}
	require.Equal(t, statusComplete, f.state(t).Status)
	var transfers int
	for _, call := range firmware.calls {
		if call.Action == "transfer" {
			transfers++
			require.Equal(t, "cleared", call.SourceID)
			require.Equal(t, []string{"02:00:00:00:00:01"}, call.MACs)
		}
	}
	require.Equal(t, 1, transfers)
	require.NotContains(t, firmware.snapshot.Groups[0].MACs, historicalBoardMAC)
	state, err := f.service.GetState(ctx, f.target.DeviceIdentifier)
	require.NoError(t, err)
	require.Empty(t, state.DeactivationBlockedReason)
}

func TestDefaultReturnContainerReviewWithOnlyUnassignedBoardsNeedsNoMove(t *testing.T) {
	ctx, f, firmware, ids := newDefaultReturnFixture(t)
	firmware.snapshot.Groups[1].MACs = nil
	stalePoolBoard(t, ctx, f, ids[0])
	_, err := f.service.GetState(ctx, f.target.DeviceIdentifier)
	require.NoError(t, err)
	reviews, err := f.service.ReviewReturnToDefault(ctx, f.target.DeviceIdentifier, nil)
	require.NoError(t, err)
	require.Empty(t, reviews)
}

func TestDefaultReturnExplicitSelectionCanAdoptUnassignedBoard(t *testing.T) {
	ctx, f, firmware, ids := newDefaultReturnFixture(t)
	unassigned := addDefaultReturnOfflineTestBoard(t, ctx, f, ids[0])
	_, err := f.service.GetState(ctx, f.target.DeviceIdentifier)
	require.NoError(t, err)
	review := reviewDefaultReturn(t, ctx, f, []int64{unassigned})
	require.Len(t, review.Boards, 1)
	_, err = f.service.ReturnToDefault(ctx, f.target.DeviceIdentifier, review.Token, uuid.NewString(), []int64{unassigned})
	require.NoError(t, err)
	for range 5 {
		f.reconcile(t, ctx)
	}
	require.Equal(t, statusComplete, f.state(t).Status)
	require.Contains(t, firmware.snapshot.Groups[0].MACs, historicalBoardMAC)
	require.Contains(t, firmware.snapshot.Groups[1].MACs, "02:00:00:00:00:01")
}

func TestDefaultReturnContainerRefreshesCachedUnassignedMembership(t *testing.T) {
	ctx, f, firmware, ids := newDefaultReturnFixture(t)
	firmware.snapshot.Groups[1].MACs = nil
	_, err := f.service.GetState(ctx, f.target.DeviceIdentifier)
	require.NoError(t, err)
	firmware.snapshot.Groups[1].MACs = []string{"02:00:00:00:00:01"}
	review := reviewDefaultReturn(t, ctx, f, nil)
	require.Equal(t, ids[0], review.Boards[0].HashboardID)
}
