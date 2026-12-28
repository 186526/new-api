package relay

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestParamLearningSingleReadIndependentExpiry(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	store := paramLearningCache{client: client}
	ctx := t.Context()
	require.NoError(t, store.write(ctx, upstreamParamLearningKey(8, "gpt", "temperature"), "temperature"))
	server.FastForward(4 * time.Minute)
	require.NoError(t, store.write(ctx, upstreamParamLearningKey(8, "gpt", "top_p"), "top_p"))
	count := server.CommandCount()
	found, err := store.read(ctx, 8, "gpt")
	require.NoError(t, err)
	require.Equal(t, 1, server.CommandCount()-count)
	require.Equal(t, []string{"temperature", "top_p"}, found)
	remaining, err := store.lifetimes(ctx, paramKeys(8, "gpt"))
	require.NoError(t, err)
	require.Contains(t, remaining, 6*time.Minute)
	require.Contains(t, remaining, 10*time.Minute)
	server.FastForward(7 * time.Minute)
	found, err = store.read(ctx, 8, "gpt")
	require.NoError(t, err)
	require.Equal(t, []string{"top_p"}, found)
}
