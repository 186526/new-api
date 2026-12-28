package geminicache

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestResourceIndexReplacementAndExpiry(t *testing.T) {
	server := useCacheRedis(t)
	key := KeyFromDigest(24, "gemini-3", "sample")
	record := Resource{Name: "cachedContents/first", ChannelID: 24, Model: "gemini-3"}
	require.NoError(t, StoreRecord(key, record))
	index := "newapi:gemini_cache_name:24:" + record.Name
	require.Equal(t, key, common.RDB.Get(t.Context(), index).Val())
	record.Name = "cachedContents/next"
	require.NoError(t, StoreRecord(key, record))
	require.False(t, server.Exists(index))
	next := "newapi:gemini_cache_name:24:" + record.Name
	server.FastForward(time.Hour)
	require.NoError(t, Touch(key))
	require.Equal(t, server.TTL(key), server.TTL(next))
	server.FastForward(recordTTL)
	require.False(t, server.Exists(next))
	require.False(t, server.Exists(key))
}

func TestResourceIndexLegacyAndChannelIsolation(t *testing.T) {
	server := useCacheRedis(t)
	name := "cachedContents/old"
	record := Resource{Name: name, Model: "gemini-3"}
	encoded, err := json.Marshal(record)
	require.NoError(t, err)
	first := KeyFromDigest(24, record.Model, "first")
	second := KeyFromDigest(25, record.Model, "second")
	require.NoError(t, server.Set(first, string(encoded)))
	require.NoError(t, server.Set(second, string(encoded)))
	require.NoError(t, deleteStoredResource(t.Context(), 24, name))
	require.False(t, server.Exists(first))
	require.True(t, server.Exists(second))
	require.NoError(t, Touch(second))
	require.True(t, server.Exists(namePrefix(25)+name))
	observed := &cacheCommandRecorder{}
	common.RDB.AddHook(observed)
	require.NoError(t, deleteStoredResource(t.Context(), 25, name))
	require.Equal(t, []string{"get", "eval"}, observed.commands)
	require.False(t, server.Exists(second))
	require.False(t, server.Exists(namePrefix(25)+name))
}

func TestResourceIndexRejectsStaleCompletion(t *testing.T) {
	server := useCacheRedis(t)
	first := Resource{Name: "cachedContents/old", Model: "gemini-3"}
	key := KeyFromDigest(24, first.Model, "sample")
	require.NoError(t, StoreRecord(key, first))
	second := Resource{Name: "cachedContents/new", Model: first.Model}
	require.NoError(t, StoreRecord(key, second))
	require.NoError(t, updateResource(t.Context(), key, first, "renew"))
	require.NoError(t, deleteRecordByName(t.Context(), key, first.Name))
	found, ok := Lookup(24, second.Model, "sample")
	require.True(t, ok)
	require.Equal(t, second.Name, found.Name)
	require.True(t, server.Exists(namePrefix(24)+second.Name))
	require.False(t, server.Exists(namePrefix(24)+first.Name))
}

type cacheCommandRecorder struct {
	commands []string
}

func (recorder *cacheCommandRecorder) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	recorder.commands = append(recorder.commands, cmd.Name())
	return ctx, nil
}

func (*cacheCommandRecorder) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (*cacheCommandRecorder) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*cacheCommandRecorder) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }
