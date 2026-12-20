package migrations_test

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

// dropLaterDiscrepancyView removes the hashboard reconciliation view before a
// test rolls an older schema down. The view reads columns that these archived
// down migrations drop, so it must go first; it is unrelated to what each
// round-trip test verifies.
func dropLaterDiscrepancyView(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), "DROP VIEW IF EXISTS hosted_hashboard_allocation_discrepancy")
	require.NoError(t, err)
}
