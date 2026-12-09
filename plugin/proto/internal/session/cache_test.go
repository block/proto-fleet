package session

import (
	"encoding/binary"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExpiredSessionStaysOpenUntilLastLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cache Cache[int]
		activeKey, idleKey := [32]byte{1}, [32]byte{2}
		opened := 0
		closed := make(map[int]int)
		open := func() (int, func() error, error) {
			opened++
			id := opened
			return id, func() error {
				closed[id]++
				return nil
			}, nil
		}
		first, releaseFirst, err := cache.Acquire(activeKey, open)
		require.NoError(t, err)
		idle, releaseIdle, err := cache.Acquire(idleKey, open)
		require.NoError(t, err)
		require.NoError(t, releaseIdle())

		time.Sleep(lifetime)
		synctest.Wait()
		require.Equal(t, 1, closed[idle], "the timer must close an idle resource without a new acquisition")
		require.Zero(t, closed[first], "expiry must preserve an outstanding lease")

		second, releaseSecond, err := cache.Acquire(activeKey, open)
		require.NoError(t, err)
		require.Equal(t, first, second)
		require.NoError(t, releaseFirst())
		require.NoError(t, releaseFirst(), "duplicate Close must release exactly one lease")
		require.Zero(t, closed[first])
		require.NoError(t, releaseSecond())
		require.Equal(t, 1, closed[first])

		next, releaseNext, err := cache.Acquire(activeKey, open)
		require.NoError(t, err)
		require.NotEqual(t, first, next)
		require.NoError(t, releaseNext())
	})
}

func TestExpiryCloseDoesNotBlockOtherSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cache Cache[int]
		closing := make(chan struct{})
		finish := make(chan struct{})
		_, release, err := cache.Acquire([32]byte{1}, func() (int, func() error, error) {
			return 1, func() error {
				close(closing)
				<-finish
				return nil
			}, nil
		})
		require.NoError(t, err)
		require.NoError(t, release())

		<-closing
		acquired := make(chan struct{})
		go func() {
			_, release, err := cache.Acquire([32]byte{2}, func() (int, func() error, error) {
				return 2, func() error { return nil }, nil
			})
			if err == nil {
				_ = release()
				close(acquired)
			}
		}()
		synctest.Wait()
		completed := false
		select {
		case <-acquired:
			completed = true
		default:
		}
		close(finish)
		require.True(t, completed, "resource teardown blocked access to the cache")
	})
}

func TestFullCacheEvictsOnlyIdleResources(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cache Cache[uint64]
		closed := make(map[uint64]int)
		acquire := func(id uint64) func() error {
			t.Helper()
			var key [32]byte
			binary.LittleEndian.PutUint64(key[:], id)
			_, release, err := cache.Acquire(key, func() (uint64, func() error, error) {
				return id, func() error {
					closed[id]++
					return nil
				}, nil
			})
			require.NoError(t, err)
			return release
		}

		leases := make([]func() error, maxEntries)
		for id := range uint64(maxEntries) {
			leases[id] = acquire(id)
		}

		releaseUncached := acquire(maxEntries)
		require.Empty(t, closed, "acquiring a new resource must preserve every outstanding lease")
		require.NoError(t, releaseUncached())
		require.NoError(t, releaseUncached())
		require.Equal(t, map[uint64]int{maxEntries: 1}, closed)

		require.NoError(t, leases[1]())
		releaseReplacement := acquire(maxEntries + 1)
		require.Equal(t, map[uint64]int{1: 1, maxEntries: 1}, closed, "only the released resource may be evicted")
		require.NoError(t, releaseReplacement())
		require.Equal(t, map[uint64]int{1: 1, maxEntries: 1}, closed, "the replacement must be cached")
		for _, release := range leases {
			require.NoError(t, release())
		}
	})
}
