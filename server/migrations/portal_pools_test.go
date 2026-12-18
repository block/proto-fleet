package migrations_test

import (
	"testing"

	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/migrations"
	"github.com/stretchr/testify/require"
)

func TestPortalPoolSchemaRoundTrip(t *testing.T) {
	database := testutil.GetTestDB(t)
	down, err := migrations.Current.ReadFile("current/001127_shared_portal_hashboard_pools.down.sql")
	require.NoError(t, err)
	up, err := migrations.Current.ReadFile("current/001127_shared_portal_hashboard_pools.up.sql")
	require.NoError(t, err)
	_, err = database.ExecContext(t.Context(), string(down))
	require.NoError(t, err)
	_, err = database.ExecContext(t.Context(), string(up))
	require.NoError(t, err)
	var count int
	require.NoError(t, database.QueryRowContext(t.Context(), "SELECT count(*) FROM pool_hashboard_readback").Scan(&count))
	require.Zero(t, count)
}
