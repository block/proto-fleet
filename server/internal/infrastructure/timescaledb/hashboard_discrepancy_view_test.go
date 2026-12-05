package timescaledb

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// discrepancy returns the classified condition and suggested candidate for an
// allocated board, or ok=false when the board is not a current discrepancy.
func discrepancy(t *testing.T, r *modulePSUIdentityRig, board int64) (condition string, candidate int64, ok bool) {
	t.Helper()
	err := r.db.QueryRowContext(t.Context(),
		`SELECT condition, candidate_board_id FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`,
		r.orgID, board).Scan(&condition, &candidate)
	if err == sql.ErrNoRows {
		return "", 0, false
	}
	require.NoError(t, err)
	return condition, candidate, true
}

func TestHashboardAllocationDiscrepancyClassification(t *testing.T) {
	t.Run("replacement suggested", func(t *testing.T) {
		r := newModulePSUIdentityRig(t)
		require.NoError(t, r.store(t, replacementSnapshot(r.base, "old", "other", "spare")))
		old := r.boardID(t, "old")
		client := replacementAccount(t, r, 0)
		assignReplacementBoard(t, r, old, client, 0, r.base.Add(time.Millisecond))
		require.NoError(t, r.store(t, replacementSnapshot(r.base.Add(time.Second), "new", "other", "spare")))
		condition, candidate, ok := discrepancy(t, r, old)
		require.True(t, ok)
		require.Equal(t, "replacement_suggested", condition)
		require.Equal(t, r.boardID(t, "new"), candidate)
	})

	t.Run("suggestion survives an intermediate unallocated board", func(t *testing.T) {
		r := newModulePSUIdentityRig(t)
		require.NoError(t, r.store(t, replacementSnapshot(r.base, "old", "other", "spare")))
		old := r.boardID(t, "old")
		client := replacementAccount(t, r, 0)
		assignReplacementBoard(t, r, old, client, 0, r.base.Add(time.Millisecond))
		require.NoError(t, r.store(t, replacementSnapshot(r.base.Add(time.Second), "mid", "other", "spare")))
		require.NoError(t, r.store(t, replacementSnapshot(r.base.Add(2*time.Second), "new", "other", "spare")))
		condition, candidate, ok := discrepancy(t, r, old)
		require.True(t, ok)
		require.Equal(t, "replacement_suggested", condition)
		require.Equal(t, r.boardID(t, "new"), candidate)
	})

	t.Run("missing with an empty slot", func(t *testing.T) {
		r := newModulePSUIdentityRig(t)
		require.NoError(t, r.store(t, replacementSnapshot(r.base, "old", "other", "spare")))
		old := r.boardID(t, "old")
		client := replacementAccount(t, r, 0)
		assignReplacementBoard(t, r, old, client, 0, r.base.Add(time.Millisecond))
		require.NoError(t, r.store(t, replacementSnapshot(r.base.Add(time.Second), "", "other", "spare")))
		condition, candidate, ok := discrepancy(t, r, old)
		require.True(t, ok)
		require.Equal(t, "missing", condition)
		require.Zero(t, candidate)
	})

	t.Run("candidate already allocated needs review", func(t *testing.T) {
		r := newModulePSUIdentityRig(t)
		require.NoError(t, r.store(t, replacementSnapshot(r.base, "old", "other", "spare")))
		old := r.boardID(t, "old")
		client := replacementAccount(t, r, 0)
		otherClient := replacementAccount(t, r, 0)
		assignReplacementBoard(t, r, old, client, 0, r.base.Add(time.Millisecond))
		require.NoError(t, r.store(t, replacementSnapshot(r.base.Add(time.Second), "new", "other", "spare")))
		assignReplacementBoard(t, r, r.boardID(t, "new"), otherClient, 0, r.base.Add(2*time.Second))
		condition, _, ok := discrepancy(t, r, old)
		require.True(t, ok)
		require.Equal(t, "needs_review", condition)
	})

	t.Run("inventory unavailable when controller is stale", func(t *testing.T) {
		r := newModulePSUIdentityRig(t)
		require.NoError(t, r.store(t, replacementSnapshot(r.base, "old", "other", "spare")))
		old := r.boardID(t, "old")
		client := replacementAccount(t, r, 0)
		assignReplacementBoard(t, r, old, client, 0, r.base.Add(time.Millisecond))
		require.NoError(t, r.store(t, replacementSnapshot(r.base.Add(time.Second), "new", "other", "spare")))
		_, err := r.db.ExecContext(t.Context(), `UPDATE container_inventory SET observed_at=now()-interval '30 minutes' WHERE device_id=$1`, r.deviceID)
		require.NoError(t, err)
		condition, _, ok := discrepancy(t, r, old)
		require.True(t, ok)
		require.Equal(t, "inventory_unavailable", condition)
	})

	t.Run("moved board is not a discrepancy", func(t *testing.T) {
		r := newModulePSUIdentityRig(t)
		require.NoError(t, r.store(t, replacementSnapshot(r.base, "old", "other", "spare")))
		old := r.boardID(t, "old")
		client := replacementAccount(t, r, 0)
		assignReplacementBoard(t, r, old, client, 0, r.base.Add(time.Millisecond))
		// The same board moves from slot 1 to slot 3; it is located, not gone.
		require.NoError(t, r.store(t, replacementSnapshot(r.base.Add(time.Second), "spare", "other", "old")))
		_, _, ok := discrepancy(t, r, old)
		require.False(t, ok, "a located board that merely moved slots is not a discrepancy")
	})

	t.Run("present allocation is not a discrepancy", func(t *testing.T) {
		r := newModulePSUIdentityRig(t)
		require.NoError(t, r.store(t, replacementSnapshot(r.base, "old", "other", "spare")))
		old := r.boardID(t, "old")
		client := replacementAccount(t, r, 0)
		assignReplacementBoard(t, r, old, client, 0, r.base.Add(time.Millisecond))
		_, _, ok := discrepancy(t, r, old)
		require.False(t, ok)
	})
}
