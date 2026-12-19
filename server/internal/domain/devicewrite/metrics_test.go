package devicewrite_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/runtimemetrics"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
)

type recordedMetrics struct {
	mu       sync.Mutex
	denials  []string
	finished []string
}

func (m *recordedMetrics) AdmissionDenied(_ context.Context, layer, blocker string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.denials = append(m.denials, layer+"/"+blocker)
}

func (m *recordedMetrics) AttemptFinished(_ context.Context, command, status, outcome string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.finished = append(m.finished, command+"/"+status+"/"+outcome)
}

func (m *recordedMetrics) Recovered(context.Context, string, string, string) {}

func TestDeviceWriteMetricsRecordFencingWithoutChangingIt(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	user := database.CreateSuperAdminUser()
	device := database.CreateDevice(user.OrganizationID, "proto")
	recorded := &recordedMetrics{}
	devicewrite.SetMetrics(recorded)
	t.Cleanup(func() { devicewrite.SetMetrics(nil) })
	service := devicewrite.NewService(database.DB)

	require.NoError(t, service.WithHostAttempt(t.Context(), user.OrganizationID, device.DatabaseID, 0, commandtype.SetPowerTarget, func(ctx context.Context) error {
		return devicewrite.Dispatch(ctx, func(context.Context) error { return nil })
	}))
	require.Error(t, service.WithHostAttempt(t.Context(), user.OrganizationID, device.DatabaseID, 0, commandtype.Reboot, func(ctx context.Context) error {
		return devicewrite.Dispatch(ctx, func(context.Context) error { return errors.New("lost response") })
	}))
	require.Equal(t, []string{"SetPowerTarget/complete/no_receipt", "Reboot/unknown/DEVICE_WRITE_UNKNOWN"}, recorded.finished)

	err = db.WithTransactionNoResult(t.Context(), database.DB, func(q sqlc.Querier) error {
		if _, err := q.LockDeviceWriteFences(t.Context(), []int64{device.DatabaseID}); err != nil {
			return err
		}
		return devicewrite.RequireNoConflictingPoolWrites(t.Context(), q, user.OrganizationID, device.DatabaseID)
	})
	require.True(t, devicewrite.IsMutationConflict(err))
	require.Equal(t, []string{"unresolved_attempt/Reboot"}, recorded.denials)

	// An ownership reservation refuses host writes at the fence.
	reserved := database.CreateDevice(user.OrganizationID, "proto")
	_, err = service.Reserve(t.Context(), user.OrganizationID, reserved.DatabaseID)
	require.NoError(t, err)
	require.Error(t, service.WithHostAttempt(t.Context(), user.OrganizationID, reserved.DatabaseID, 0, commandtype.SetPowerTarget, func(ctx context.Context) error {
		return devicewrite.Dispatch(ctx, func(context.Context) error { return nil })
	}))
	require.Equal(t, "fence/reserved", recorded.denials[len(recorded.denials)-1])

	// The unknown Reboot attempt refuses a new ownership reservation.
	_, err = service.Reserve(t.Context(), user.OrganizationID, device.DatabaseID)
	require.Error(t, err)
	require.Equal(t, "reservation/none", recorded.denials[len(recorded.denials)-1])

	sampler := devicewrite.NewBlockingSampler(sqlc.New(database.DB))
	require.NoError(t, sampler.Refresh(t.Context()))
	require.Contains(t, layerStates(sampler.Snapshot()), "attempt/unknown/Reboot")
}

func layerStates(records []runtimemetrics.DeviceWriteBlockingRecord) []string {
	out := make([]string, 0, len(records))
	for _, r := range records {
		out = append(out, r.Layer+"/"+r.State+"/"+r.Command)
	}
	return out
}
