package sqlstores_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/testutil"
)

func TestSQLCurtailmentStore_ListCandidatesReportsContainers(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database integration test in short mode")
	}

	fixture := testutil.NewDatabaseService(t, nil)
	user := fixture.CreateSuperAdminUser()
	miner := fixture.CreateDevice(user.OrganizationID, "proto").ID
	container := fixture.CreateDevice(user.OrganizationID, "proto").ID
	_, err := fixture.DB.ExecContext(t.Context(), `
		UPDATE discovered_device SET device_class = 2
		WHERE id = (SELECT discovered_device_id FROM device WHERE device_identifier = $1)`, container)
	require.NoError(t, err)

	candidates, err := sqlstores.NewSQLCurtailmentStore(fixture.DB).ListCandidates(
		t.Context(), interfaces.ListCandidatesParams{OrgID: user.OrganizationID})
	require.NoError(t, err)

	isContainer := map[string]bool{}
	for _, candidate := range candidates {
		isContainer[candidate.DeviceIdentifier] = candidate.IsContainer
	}
	assert.Equal(t, map[string]bool{miner: false, container: true}, isContainer)
}
