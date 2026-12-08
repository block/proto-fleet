package session

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExpiredSessionStaysOpenUntilLastLease(t *testing.T) {
	var cache Cache[int]
	key := [32]byte{1}
	opened, closed := 0, 0
	open := func() (int, func() error, error) {
		opened++
		return opened, func() error {
			closed++
			return nil
		}, nil
	}
	first, releaseFirst, err := cache.Acquire(key, open)
	require.NoError(t, err)
	cache.mu.Lock()
	listEntry[int](cache.entries[key]).expiresAt = time.Now().Add(-time.Second)
	cache.mu.Unlock()

	second, releaseSecond, err := cache.Acquire(key, open)
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.NoError(t, releaseFirst())
	require.NoError(t, releaseFirst(), "duplicate Close must release exactly one lease")
	require.Zero(t, closed)
	require.NoError(t, releaseSecond())
	require.Equal(t, 1, closed)

	next, releaseNext, err := cache.Acquire(key, open)
	require.NoError(t, err)
	require.NotEqual(t, first, next)
	require.NoError(t, releaseNext())
}
