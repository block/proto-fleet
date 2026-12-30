package containers_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/containers"
	"github.com/stretchr/testify/require"
)

func TestMiningGroupDisplayObservation(t *testing.T) {
	for _, data := range []string{"", "null", "{}", `{"supported":null,"enabled":null,"observed_at":null}`, `{"supported":true,"enabled":false}`} {
		require.Nil(t, containers.ProjectMiningGroupObservation(json.RawMessage(data)), "missing evidence must not become disabled mode")
	}
	// Last-known mode does not expire when readiness expires or a refresh fails.
	result := containers.ProjectMiningGroupObservation(json.RawMessage(`{"supported":true,"enabled":false,"observed_at":"2025-01-01T00:00:00Z","status":"blocked","can_resume_deactivation":true}`))
	require.NotNil(t, result)
	require.True(t, result.Supported)
	require.False(t, result.Enabled)
	require.True(t, result.CanResumeDeactivation)
	require.Equal(t, "blocked", result.Status)
	require.False(t, result.Suspended)
	require.Equal(t, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), result.ObservedAt.AsTime())
	suspended := containers.ProjectMiningGroupObservation(json.RawMessage(`{"supported":true,"enabled":true,"suspended":true,"observed_at":"2025-01-01T00:00:00Z"}`))
	require.True(t, suspended.Suspended)
}
