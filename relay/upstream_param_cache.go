package relay

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/samber/hot"
)

var sortedParams = sync.OnceValue(func() []string { return slices.Sorted(maps.Keys(learnableParams)) })

var localParamCache = sync.OnceValue(func() *hot.HotCache[string, time.Time] {
	return hot.NewHotCache[string, time.Time](hot.LRU, upstreamParamLearningEntries).
		WithTTL(upstreamParamLearningTTL).WithJanitor().Build()
})

type paramLearningCache struct {
	client *redis.Client
}

func paramCache() paramLearningCache {
	if common.RedisEnabled {
		return paramLearningCache{client: common.RDB}
	}
	return paramLearningCache{}
}

func paramKeys(channelID int, modelName string) []string {
	keys := make([]string, len(sortedParams()))
	for index, param := range sortedParams() {
		keys[index] = upstreamParamLearningKey(channelID, modelName, param)
	}
	return keys
}

func (store paramLearningCache) write(ctx context.Context, key, name string) error {
	if store.client != nil {
		return store.client.Set(ctx, key, name, upstreamParamLearningTTL).Err()
	}
	localParamCache().SetWithTTL(key, time.Now().Add(upstreamParamLearningTTL), upstreamParamLearningTTL)
	return nil
}

func (store paramLearningCache) read(ctx context.Context, channelID int, modelName string) ([]string, error) {
	keys := paramKeys(channelID, modelName)
	var found []string
	if store.client != nil {
		values, err := store.client.MGet(ctx, keys...).Result()
		if err != nil {
			return nil, err
		}
		for index, value := range values {
			if value != nil && value != "" {
				found = append(found, sortedParams()[index])
			}
		}
		return found, nil
	}
	values, _, err := localParamCache().GetMany(keys)
	for index, key := range keys {
		if _, ok := values[key]; ok {
			found = append(found, sortedParams()[index])
		}
	}
	return found, err
}

type learnedParameter struct {
	Model      string `json:"model"`
	Parameter  string `json:"parameter"`
	TTLSeconds int64  `json:"ttl_seconds"`
}

func (store paramLearningCache) lifetimes(ctx context.Context, keys []string) ([]time.Duration, error) {
	remaining := make([]time.Duration, len(keys))
	if store.client == nil {
		values, _, err := localParamCache().GetMany(keys)
		for index, key := range keys {
			remaining[index] = time.Until(values[key])
		}
		return remaining, err
	}
	commands := make([]*redis.DurationCmd, len(keys))
	_, err := store.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for index, key := range keys {
			commands[index] = pipe.PTTL(ctx, key)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for index, command := range commands {
		remaining[index] = command.Val()
	}
	return remaining, nil
}

func ChannelParamLearning(ctx context.Context, channelID int, modelName string) ([]learnedParameter, error) {
	remaining, err := paramCache().lifetimes(ctx, paramKeys(channelID, modelName))
	if err != nil {
		return nil, err
	}
	rows := make([]learnedParameter, 0, len(remaining))
	for index, ttl := range remaining {
		if ttl > 0 {
			rows = append(rows, learnedParameter{
				Model: modelName, Parameter: sortedParams()[index], TTLSeconds: int64((ttl + time.Second - 1) / time.Second),
			})
		}
	}
	return rows, nil
}

func ClearChannelParamLearning(ctx context.Context, channelID int, modelName string) (int64, error) {
	keys := paramKeys(channelID, modelName)
	if store := paramCache(); store.client != nil {
		return store.client.Del(ctx, keys...).Result()
	}
	var removed int64
	for _, deleted := range localParamCache().DeleteMany(keys) {
		if deleted {
			removed++
		}
	}
	return removed, nil
}
