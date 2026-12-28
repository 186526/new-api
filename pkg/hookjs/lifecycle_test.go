package hookjs

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type checkedCloser struct {
	onClose func(context.Context)
}

func (instance *checkedCloser) close(ctx context.Context) error {
	instance.onClose(ctx)
	return nil
}

func TestExpiredInstanceKeepsConstructionReservation(t *testing.T) {
	now := time.Unix(100, 0)
	pool := newInstancePool[*checkedCloser](1, time.Minute, func() time.Time { return now })
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := pool.acquire(ctx)
	require.NoError(t, err)
	pool.constructed()
	closed := make(chan bool, 1)
	pool.put(&checkedCloser{onClose: func(ctx context.Context) {
		_, ok := ctx.Deadline()
		pool.idleCount()
		closed <- ok
	}})
	now = now.Add(time.Minute)
	got, err := pool.acquire(ctx)
	require.NoError(t, err)
	require.Nil(t, got)
	require.Len(t, pool.capacity, 1)
	pool.constructed()
	require.NoError(t, pool.close(ctx))
	pool.put(&checkedCloser{onClose: func(ctx context.Context) {}})
	require.Zero(t, pool.createdCount())
	require.Empty(t, pool.capacity)
	select {
	case hasDeadline := <-closed:
		require.True(t, hasDeadline)
	case <-ctx.Done():
		t.Fatal("expired instance was not closed")
	}
}

func TestConcurrentCloseLimit(t *testing.T) {
	limit := cap(closingInstances)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	entered := make(chan struct{}, limit*2)
	unblock := make(chan struct{})
	var active, excess atomic.Int32
	worker := &checkedCloser{onClose: func(timeout context.Context) {
		defer active.Add(-1)
		if active.Add(1) > int32(limit) {
			excess.Add(1)
		}
		entered <- struct{}{}
		select {
		case <-unblock:
		case <-timeout.Done():
		}
	}}
	var finished sync.WaitGroup
	for range limit * 2 {
		finished.Go(func() {
			pool := newInstancePool[*checkedCloser](1, time.Minute, time.Now)
			if _, err := pool.acquire(ctx); err != nil {
				t.Error(err)
				return
			}
			pool.constructed()
			pool.put(worker)
			if err := pool.close(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	for range limit {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("close workers stalled")
		}
	}
	close(unblock)
	finished.Wait()
	require.Zero(t, excess.Load())
	require.Zero(t, active.Load())
}

func TestCancelledInstallLeavesUserScriptsIntact(t *testing.T) {
	registry := newUserRegistry(1, 1)
	registry.entries[1] = &userEntry{runtime: &Runtime{}}
	registry.order = []int{1}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, registry.Install(ctx, 2, "hook", "function requestHook() {}"), context.Canceled)
	require.Equal(t, []int{1}, registry.SortedUserIDs())
}

func TestHookKVFIFOWithUpdatesExpiryAndDeletes(t *testing.T) {
	store := &hookKVStore{entries: map[string]hookKVEntry{}}
	for index := range HookKVKeyLimit {
		require.True(t, store.Set("sample", strconv.Itoa(index), "a", time.Minute))
	}
	require.True(t, store.Set("sample", "0", "updated", time.Minute))
	require.True(t, store.Set("sample", "extra", "new", time.Minute))
	_, found := store.Get("sample", "0")
	require.False(t, found)
	require.True(t, store.Delete("sample", "1"))
	require.True(t, store.Set("sample", "expiring", "", time.Nanosecond))
	require.Eventually(t, func() bool {
		_, found := store.Get("sample", "expiring")
		return !found
	}, time.Second, time.Millisecond)
	require.True(t, store.Set("sample", "1", "restored", time.Minute))
	require.True(t, store.Set("other", "extra", "new", time.Minute))
	_, found = store.Get("sample", "2")
	require.False(t, found)
	require.Equal(t, HookKVKeyLimit, store.Len())
}

func BenchmarkHookKVDelete(b *testing.B) {
	store := &hookKVStore{entries: map[string]hookKVEntry{}}
	for index := range HookKVKeyLimit - 1 {
		store.Set("sample", strconv.Itoa(index), "a", time.Minute)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		store.Set("sample", "test", "value", time.Minute)
		store.Delete("sample", "test")
	}
}
