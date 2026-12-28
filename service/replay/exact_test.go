package replay

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExactCacheTwoRedis(t *testing.T) {
	primary := usePrimary(t, isolatedRedis(t))
	t.Setenv("REPLAY_REDIS_CONN_STRING", "unix://"+isolatedRedis(t))
	t.Setenv("EXACT_CACHE_MAX_BYTES", "100")
	t.Cleanup(StartStorage())
	require.True(t, StorageAvailable())
	ctx := t.Context()
	sample := ExactAnswer{Body: json.RawMessage(`{"text":"private"}`), Quota: 9}
	type attempt struct {
		id  string
		err error
	}
	writes := make(chan attempt, 4)
	for i := range cap(writes) {
		id := strconv.Itoa(i)
		go func() { writes <- attempt{id, StoreExact(ctx, id, sample)} }()
	}
	var saved []string
	for range cap(writes) {
		result := <-writes
		if result.err != nil {
			require.ErrorIs(t, result.err, ErrCapacity)
			continue
		}
		saved = append(saved, result.id)
	}
	require.Len(t, saved, 1)
	answer, err := LoadExact(ctx, saved[0])
	require.NoError(t, err)
	require.Equal(t, sample, answer)
	stats, err := ExactStats(ctx)
	require.NoError(t, err)
	require.LessOrEqual(t, stats.Bytes, stats.MaxBytes)
	require.EqualValues(t, 1, stats.Count)
	require.NoError(t, Save(ctx, replayFixture()))
	require.NoError(t, ClearExact(ctx))
	items, err := List(ctx, 1)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Zero(t, primary.DBSize(ctx).Val())
}

func TestExactCacheStorage(t *testing.T) {
	primary, instance := useStorage(t)
	now := time.Now()
	instance.SetTime(now)
	ctx := t.Context()
	sample := ExactAnswer{Body: json.RawMessage(`{"text":"private"}`), Quota: 31}
	require.NoError(t, StoreExact(ctx, "first", sample))
	raw, err := instance.Get(exactPrefix + "first")
	require.NoError(t, err)
	require.NotContains(t, raw, "private")
	require.NoError(t, StoreExact(ctx, "first", sample))
	answer, err := LoadExact(ctx, "first")
	require.NoError(t, err)
	require.Equal(t, sample, answer)
	require.NoError(t, RecordExactHit(ctx, answer.Quota))
	require.NoError(t, instance.Set(exactPrefix+"wrong", raw))
	_, err = LoadExact(ctx, "wrong")
	require.Error(t, err)
	_, err = LoadExact(ctx, "missing")
	require.ErrorIs(t, err, ErrNotFound)
	stats, err := ExactStats(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, stats.Count)
	require.EqualValues(t, 1, stats.Hits)
	require.EqualValues(t, 1, stats.Misses)
	require.EqualValues(t, 31, stats.SavedQuota)
	require.EqualValues(t, len(raw), stats.Bytes)
	instance.FastForward(301 * time.Second)
	instance.SetTime(now.Add(301 * time.Second))
	_, err = LoadExact(ctx, "first")
	require.ErrorIs(t, err, ErrNotFound)
	stats, err = ExactStats(ctx)
	require.NoError(t, err)
	require.Zero(t, stats.Count)
	require.Zero(t, stats.Bytes)
	require.Zero(t, primary.DBSize(ctx).Val())
}

func TestExactCacheCapacityAndClear(t *testing.T) {
	primary, instance := useStorage(t)
	t.Setenv("EXACT_CACHE_MAX_BYTES", "100")
	ctx := t.Context()
	sample := ExactAnswer{Body: json.RawMessage(`{"text":"hello"}`), Quota: 5}
	require.NoError(t, StoreExact(ctx, "first", sample))
	require.ErrorIs(t, StoreExact(ctx, "second", sample), ErrCapacity)
	require.NoError(t, Save(ctx, replayFixture()))
	require.NoError(t, ClearExact(ctx))
	_, err := LoadExact(ctx, "first")
	require.ErrorIs(t, err, ErrNotFound)
	items, err := List(ctx, 1)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NoError(t, StoreExact(ctx, "second", sample))
	instance.Close()
	require.Error(t, StoreExact(ctx, "third", sample))
	require.Zero(t, primary.DBSize(ctx).Val())
}
