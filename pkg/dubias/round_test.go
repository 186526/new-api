package dubias

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

func TestDubiasPoolAllOrNothing(t *testing.T) {
	var pool Pool
	require.True(t, pool.Acquire(10))
	require.False(t, pool.Acquire(3))
	require.True(t, pool.Acquire(1))
	require.True(t, pool.Acquire(1))
	require.False(t, pool.Acquire(1))
	pool.Release(10, false)
	pool.Release(1, false)
	pool.Release(1, false)
	require.True(t, pool.Acquire(12))
	pool.Release(12, false)
}

func TestDubiasPoolConcurrentAdmission(t *testing.T) {
	var pool Pool
	var callers sync.WaitGroup
	results := make(chan bool, 32)
	for range cap(results) {
		callers.Go(func() { results <- pool.Acquire(3) })
	}
	callers.Wait()
	close(results)
	granted := 0
	for admitted := range results {
		if admitted {
			granted++
			pool.Release(3, false)
		}
	}
	require.Equal(t, 4, granted)
	require.True(t, pool.Acquire(12))
	pool.Release(12, false)
}

func TestDubiasProbesLeaveRoomForOneRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var pool Pool
		for range 9 {
			require.True(t, pool.AcquireProbe(t.Context()))
		}
		admitted := make(chan bool, 1)
		go func() { admitted <- pool.AcquireProbe(t.Context()) }()
		synctest.Wait()
		require.Empty(t, admitted)
		require.True(t, pool.Acquire(3))
		pool.Release(1, true)
		synctest.Wait()
		require.Len(t, admitted, 1)
		require.True(t, <-admitted)
		pool.Release(3, false)
		for range 9 {
			pool.Release(1, true)
		}
		require.True(t, pool.Acquire(12))
		pool.Release(12, false)
	})
}

func TestDubiasProbeCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var pool Pool
		require.True(t, pool.Acquire(12))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		admitted := make(chan bool, 1)
		go func() { admitted <- pool.AcquireProbe(ctx) }()
		synctest.Wait()
		require.Empty(t, admitted)
		cancel()
		synctest.Wait()
		require.Len(t, admitted, 1)
		require.False(t, <-admitted)
		pool.Release(12, false)
		require.False(t, pool.AcquireProbe(ctx))
		require.True(t, pool.Acquire(12))
		pool.Release(12, false)
	})
}
