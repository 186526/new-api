package model

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// channelCacheSnapshot is a copy of the published routing tables, taken so that a
// later refresh cannot change what the assertion compares against.
type channelCacheSnapshot struct {
	channels map[int]string
	routes   map[string]string
	advanced map[int]string
}

func readChannelCacheSnapshot() channelCacheSnapshot {
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()
	snapshot := channelCacheSnapshot{
		channels: make(map[int]string, len(channelsIDM)),
		routes:   make(map[string]string),
		advanced: make(map[int]string, len(channel2advancedCustomConfig)),
	}
	for id, channel := range channelsIDM {
		snapshot.channels[id] = fmt.Sprintf("%s|%s|%s|%d", channel.Name, channel.Key, channel.Models, channel.Status)
	}
	for group, model2channels := range group2model2channels {
		for model, channelIds := range model2channels {
			snapshot.routes[group+"|"+model] = fmt.Sprint(channelIds)
		}
	}
	for id, config := range channel2advancedCustomConfig {
		snapshot.advanced[id] = fmt.Sprint(config)
	}
	return snapshot
}

// A published snapshot must survive a failed refresh: one database flicker
// otherwise replaces the routing tables with empty ones, and the replica answers
// "no available channel" until the next sync.
func TestInitChannelCacheKeepsTheSnapshotWhenAQueryFails(t *testing.T) {
	previousMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	previousChannels, previousRoutes, previousAdvanced := channelsIDM, group2model2channels, channel2advancedCustomConfig
	t.Cleanup(func() {
		common.MemoryCacheEnabled = previousMemoryCache
		channelSyncLock.Lock()
		channelsIDM, group2model2channels, channel2advancedCustomConfig = previousChannels, previousRoutes, previousAdvanced
		channelSyncLock.Unlock()
	})

	previousWriter := gin.DefaultErrorWriter
	var logged bytes.Buffer
	gin.DefaultErrorWriter = &logged
	t.Cleanup(func() { gin.DefaultErrorWriter = previousWriter })

	channel := Channel{
		Name:   "channel-cache-failure",
		Key:    "key",
		Status: common.ChannelStatusEnabled,
		Models: "cached-model",
		Group:  "default",
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { DB.Exec("DELETE FROM channels WHERE id = ?", channel.Id) })

	InitChannelCache()
	before := readChannelCacheSnapshot()
	require.Contains(t, before.channels, channel.Id, "the successful refresh publishes the channel")
	require.NotEmpty(t, before.routes["default|cached-model"])

	for _, table := range []string{"channels", "abilities"} {
		t.Run(table+" query fails", func(t *testing.T) {
			logged.Reset()
			const callbackName = "channel_cache_query_failure"
			require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
				if tx.Statement.Table == table {
					tx.AddError(errors.New("forced " + table + " query failure"))
				}
			}))

			InitChannelCache()
			require.NoError(t, DB.Callback().Query().Remove(callbackName))

			assert.Equal(t, before, readChannelCacheSnapshot(), "a failed refresh leaves the published snapshot untouched")
			routed, err := GetRandomSatisfiedChannel("default", "cached-model", 0, nil)
			require.NoError(t, err)
			require.NotNil(t, routed, "the previous snapshot still routes cached-model")
			assert.Equal(t, channel.Id, routed.Id)
			cached, err := CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, channel.Id, cached.Id)

			assert.Contains(t, logged.String(), table+" table", "the log names the query that failed")
			assert.Contains(t, logged.String(), "forced "+table+" query failure", "the log carries the database error")
		})
	}
}
