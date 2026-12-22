package poolapplications

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestReadbackSchedulerRefillsWorkersIndependently(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	user := database.CreateSuperAdminUser()
	const controllers = 64
	var slow int64
	for i := range controllers {
		device := database.CreateDevice(user.OrganizationID, "proto")
		if i == 0 {
			slow = device.DatabaseID
		}
		_, err := database.DB.ExecContext(t.Context(), "INSERT INTO pool_readback_schedule(device_id) VALUES($1)", device.DatabaseID)
		require.NoError(t, err)
	}
	checker := &Checker{conn: database.DB}
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan int64, controllers)
	release := make(chan struct{}, controllers)
	done := make(chan struct{})
	var active, peak atomic.Int32
	go func() {
		defer close(done)
		checker.runReadbacks(ctx, func(ctx context.Context, id int64) error {
			count := active.Add(1)
			defer active.Add(-1)
			for previous := peak.Load(); count > previous; previous = peak.Load() {
				if peak.CompareAndSwap(previous, count) {
					break
				}
			}
			started <- id
			if id == slow {
				<-ctx.Done()
			} else {
				select {
				case <-ctx.Done():
				case <-release:
				}
			}
			return ctx.Err()
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("readback workers did not stop")
		}
	})
	seen := map[int64]bool{}
	next := func() {
		t.Helper()
		select {
		case id := <-started:
			require.False(t, seen[id], "a controller must not run twice during its lease")
			seen[id] = true
		case <-time.After(5 * time.Second):
			t.Fatal("available readback work did not start")
		}
	}
	for range readbackWorkers {
		next()
	}
	require.True(t, seen[slow])
	select {
	case id := <-started:
		t.Fatalf("worker limit exceeded by controller %d", id)
	case <-time.After(100 * time.Millisecond):
	}
	// Keep one controller blocked. Other slots must process the backlog
	// without waiting for it or for one polling tick per batch.
	for range controllers {
		release <- struct{}{}
	}
	deadline := time.After(5 * time.Second)
	for len(seen) < controllers {
		select {
		case id := <-started:
			require.False(t, seen[id])
			seen[id] = true
		case <-deadline:
			t.Fatalf("slow controller blocked backlog: started %d of %d", len(seen), controllers)
		}
	}
	require.EqualValues(t, readbackWorkers, peak.Load())
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("scheduler did not wait for canceled workers")
	}
	require.Zero(t, active.Load())
}
