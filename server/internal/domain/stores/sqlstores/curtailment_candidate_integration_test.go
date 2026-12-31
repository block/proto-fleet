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
	stopped := fixture.CreateDevice(user.OrganizationID, "proto").ID
	offline := fixture.CreateDevice(user.OrganizationID, "proto").ID
	unknown := fixture.CreateDevice(user.OrganizationID, "proto").ID
	_, err := fixture.DB.ExecContext(t.Context(), `
		UPDATE discovered_device SET device_class = 2
		WHERE id IN (SELECT discovered_device_id FROM device WHERE device_identifier IN ($1, $2, $3, $4))`, container, stopped, offline, unknown)
	require.NoError(t, err)
	// Fleet stores the status separately, so here each status is out of date.
	for _, device := range []struct{ id, status, before, now string }{
		{miner, "ACTIVE", "health_healthy_active", "health_healthy_inactive"},
		{container, "INACTIVE", "health_healthy_inactive", "health_healthy_active"},
		{stopped, "ACTIVE", "health_healthy_active", "health_healthy_inactive"},
		{offline, "OFFLINE", "health_healthy_active", "health_healthy_inactive"},
		{unknown, "UNKNOWN", "health_healthy_active", "health_healthy_inactive"},
	} {
		_, err = fixture.DB.ExecContext(t.Context(), `
			INSERT INTO device_metrics(time, device_identifier, power_w, health)
			VALUES (now() - interval '1 minute', $1, 27000, $2), (now(), $1, 27000, $3)`, device.id, device.before, device.now)
		require.NoError(t, err)
		_, err = fixture.DB.ExecContext(t.Context(), `
			INSERT INTO device_status(device_id, status, status_timestamp)
			SELECT id, $2::device_status_enum, now() FROM device WHERE device_identifier = $1
			ON CONFLICT (device_id) DO UPDATE SET status = EXCLUDED.status`, device.id, device.status)
		require.NoError(t, err)
	}

	candidates, err := sqlstores.NewSQLCurtailmentStore(fixture.DB).ListCandidates(
		t.Context(), interfaces.ListCandidatesParams{OrgID: user.OrganizationID})
	require.NoError(t, err)

	isContainer, containerStopped, status := map[string]bool{}, map[string]bool{}, map[string]string{}
	for _, candidate := range candidates {
		isContainer[candidate.DeviceIdentifier] = candidate.IsContainer
		containerStopped[candidate.DeviceIdentifier] = candidate.ContainerStopped
		status[candidate.DeviceIdentifier] = candidate.DeviceStatus
	}
	assert.Equal(t, map[string]bool{miner: false, container: true, stopped: true, offline: true, unknown: true}, isContainer)
	assert.Equal(t, map[string]bool{miner: false, container: false, stopped: true, offline: true, unknown: true}, containerStopped)
	assert.Equal(t, map[string]string{miner: "ACTIVE", container: "INACTIVE", stopped: "INACTIVE", offline: "OFFLINE", unknown: "INACTIVE"}, status, "an event must not select a container that has just stopped")
}
