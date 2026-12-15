package model

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func resetQuotaDataCache(t *testing.T) {
	t.Helper()
	truncateTables(t)
	CacheQuotaDataLock.Lock()
	CacheQuotaData = make(map[string]*QuotaData)
	CacheQuotaDataLock.Unlock()
}

// quotaDataParams builds a log entry for one request of the given user and model in
// the hour starting at createdAt.
func quotaDataParams(userID int, modelName string, createdAt int64, quota int) QuotaDataLogParams {
	return QuotaDataLogParams{
		UserID:    userID,
		Username:  "alice",
		ModelName: modelName,
		Quota:     quota,
		CreatedAt: createdAt,
		UseGroup:  "default",
		TokenID:   11,
		ChannelID: 12,
		NodeName:  "node-a",
		TokenUsed: 10,
	}
}

func quotaDataRows(t *testing.T, modelName string) []QuotaData {
	t.Helper()
	var rows []QuotaData
	require.NoError(t, DB.Where("model_name = ?", modelName).Order("id ASC").Find(&rows).Error)
	return rows
}

func TestSaveQuotaDataCacheInsertsThenIncreasesTheSameRow(t *testing.T) {
	resetQuotaDataCache(t)

	LogQuotaData(quotaDataParams(1, "gpt-a", 3600, 30))
	SaveQuotaDataCache()
	rows := quotaDataRows(t, "gpt-a")
	require.Len(t, rows, 1)
	assert.Equal(t, 1, rows[0].Count)
	assert.Equal(t, 30, rows[0].Quota)
	assert.Equal(t, 10, rows[0].TokenUsed)

	LogQuotaData(quotaDataParams(1, "gpt-a", 3700, 20))
	LogQuotaData(quotaDataParams(1, "gpt-a", 3800, 5))
	SaveQuotaDataCache()
	rows = quotaDataRows(t, "gpt-a")
	require.Len(t, rows, 1, "the second flush must increase the row instead of inserting another")
	assert.Equal(t, 3, rows[0].Count)
	assert.Equal(t, 55, rows[0].Quota)
	assert.Equal(t, 30, rows[0].TokenUsed)

	CacheQuotaDataLock.Lock()
	remaining := len(CacheQuotaData)
	CacheQuotaDataLock.Unlock()
	assert.Zero(t, remaining, "a successful flush leaves nothing in the cache")
}

func TestSaveQuotaDataCacheKeepsTheRowWhoseWriteFailed(t *testing.T) {
	resetQuotaDataCache(t)

	LogQuotaData(quotaDataParams(1, "gpt-a", 3600, 30))
	LogQuotaData(quotaDataParams(2, "gpt-b", 3600, 70))

	const callbackName = "usedata_test_create_failure"
	var failing atomic.Bool
	failing.Store(true)
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
		row, ok := tx.Statement.Dest.(*QuotaData)
		if !ok || row.ModelName != "gpt-a" || !failing.Load() {
			return
		}
		tx.AddError(errors.New("database is unavailable"))
	}))
	t.Cleanup(func() {
		assert.NoError(t, DB.Callback().Create().Remove(callbackName))
	})

	SaveQuotaDataCache()

	assert.Empty(t, quotaDataRows(t, "gpt-a"), "the failed row was not written")
	rows := quotaDataRows(t, "gpt-b")
	require.Len(t, rows, 1, "the row whose write succeeded is written")
	assert.Equal(t, 70, rows[0].Quota)

	CacheQuotaDataLock.Lock()
	kept := CacheQuotaData[quotaDataCacheKey(&QuotaData{UserID: 1, Username: "alice", ModelName: "gpt-a", CreatedAt: 3600, UseGroup: "default", TokenID: 11, ChannelID: 12, NodeName: "node-a"})]
	written := CacheQuotaData[quotaDataCacheKey(&QuotaData{UserID: 2, Username: "alice", ModelName: "gpt-b", CreatedAt: 3600, UseGroup: "default", TokenID: 11, ChannelID: 12, NodeName: "node-a"})]
	CacheQuotaDataLock.Unlock()
	require.NotNil(t, kept, "the failed row must go back into the cache")
	assert.Equal(t, 30, kept.Quota)
	assert.Equal(t, 1, kept.Count)
	assert.Nil(t, written, "the row that was written must not stay in the cache")

	failing.Store(false)
	SaveQuotaDataCache()

	rows = quotaDataRows(t, "gpt-a")
	require.Len(t, rows, 1, "the retried row is inserted exactly once")
	assert.Equal(t, 30, rows[0].Quota)
	assert.Equal(t, 1, rows[0].Count)
	assert.Len(t, quotaDataRows(t, "gpt-b"), 1, "the retry must not write the successful row again")
}

func TestSaveQuotaDataCacheMergesAFailedRowIntoTheConcurrentlyLoggedAmount(t *testing.T) {
	resetQuotaDataCache(t)

	params := quotaDataParams(1, "gpt-a", 3600, 30)
	LogQuotaData(params)

	// The flush reaches the insert while a request logs the same hour again, so the
	// entry being written and the entry the cache accumulates describe one row.
	const callbackName = "usedata_test_insert_gate"
	insertReached := make(chan struct{})
	releaseInsert := make(chan struct{})
	var once sync.Once
	var failing atomic.Bool
	failing.Store(true)
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table != "quota_data" || !failing.Load() {
			return
		}
		once.Do(func() { close(insertReached) })
		<-releaseInsert
		tx.AddError(errors.New("database is unavailable"))
	}))
	t.Cleanup(func() {
		assert.NoError(t, DB.Callback().Create().Remove(callbackName))
	})

	flushed := make(chan struct{})
	go func() {
		SaveQuotaDataCache()
		close(flushed)
	}()
	<-insertReached

	logged := make(chan struct{})
	go func() {
		defer close(logged)
		LogQuotaData(params)
	}()
	<-logged

	close(releaseInsert)
	<-flushed

	CacheQuotaDataLock.Lock()
	entry := CacheQuotaData[quotaDataCacheKey(&QuotaData{UserID: 1, Username: "alice", ModelName: "gpt-a", CreatedAt: 3600, UseGroup: "default", TokenID: 11, ChannelID: 12, NodeName: "node-a"})]
	CacheQuotaDataLock.Unlock()
	require.NotNil(t, entry, "the failed row must be back in the cache")
	assert.Equal(t, 2, entry.Count, "the failed row and the concurrent log are both still owed")
	assert.Equal(t, 60, entry.Quota)

	failing.Store(false)
	SaveQuotaDataCache()

	rows := quotaDataRows(t, "gpt-a")
	require.Len(t, rows, 1)
	assert.Equal(t, 2, rows[0].Count)
	assert.Equal(t, 60, rows[0].Quota)
}

// TestSaveQuotaDataCacheDoesNotBlockLogQuotaDataWhileWriting drives the flush and the
// accumulation together: the flush holds its database write open while a request
// logs an entry, and that log must complete without waiting for the write.
func TestSaveQuotaDataCacheDoesNotBlockLogQuotaDataWhileWriting(t *testing.T) {
	resetQuotaDataCache(t)

	LogQuotaData(quotaDataParams(1, "gpt-a", 3600, 30))

	const callbackName = "usedata_test_query_gate"
	queryReached := make(chan struct{})
	releaseQuery := make(chan struct{})
	var once sync.Once
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table != "quota_data" {
			return
		}
		once.Do(func() { close(queryReached) })
		<-releaseQuery
	}))
	t.Cleanup(func() {
		assert.NoError(t, DB.Callback().Query().Remove(callbackName))
	})

	flushed := make(chan struct{})
	go func() {
		SaveQuotaDataCache()
		close(flushed)
	}()
	<-queryReached

	logged := make(chan struct{})
	go func() {
		LogQuotaData(quotaDataParams(2, "gpt-b", 3600, 70))
		close(logged)
	}()
	select {
	case <-logged:
	case <-time.After(5 * time.Second):
		close(releaseQuery)
		<-flushed
		t.Fatal("LogQuotaData waited for the database write the flush was holding")
	}

	close(releaseQuery)
	<-flushed

	CacheQuotaDataLock.Lock()
	cachedDuringFlush := CacheQuotaData[quotaDataCacheKey(&QuotaData{UserID: 2, Username: "alice", ModelName: "gpt-b", CreatedAt: 3600, UseGroup: "default", TokenID: 11, ChannelID: 12, NodeName: "node-a"})]
	CacheQuotaDataLock.Unlock()
	require.NotNil(t, cachedDuringFlush, "the entry logged during the flush must survive the swap the flush already did")
	assert.Equal(t, 70, cachedDuringFlush.Quota)

	assert.NoError(t, DB.Callback().Query().Remove(callbackName))
	SaveQuotaDataCache()

	rows := quotaDataRows(t, "gpt-b")
	require.Len(t, rows, 1, "the entry logged during the flush is written by the next flush")
	assert.Equal(t, 70, rows[0].Quota)

	rows = quotaDataRows(t, "gpt-a")
	require.Len(t, rows, 1, "the row the flush held is written once the write returns")
	assert.Equal(t, 30, rows[0].Quota)
}

// TestSaveQuotaDataCacheDoesNotDropConcurrentlyLoggedDataWithRealWriters logs from
// several goroutines while flushes run, and checks that every entry reaches the
// database and that the cache is empty once logging stops.
func TestSaveQuotaDataCacheDoesNotDropConcurrentlyLoggedDataWithRealWriters(t *testing.T) {
	resetQuotaDataCache(t)

	const (
		writers        = 4
		perWriter      = 200
		flushRuns      = 40
		expectedCount  = writers * perWriter
		expectedQuota  = writers * perWriter * 7
		expectedTokens = writers * perWriter * 3
	)
	var flushWait sync.WaitGroup
	flushWait.Add(1)
	go func() {
		defer flushWait.Done()
		for i := 0; i < flushRuns; i++ {
			SaveQuotaDataCache()
		}
	}()

	var logWait sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		logWait.Add(1)
		go func() {
			defer logWait.Done()
			for i := 0; i < perWriter; i++ {
				LogQuotaData(QuotaDataLogParams{
					UserID:    1,
					Username:  "alice",
					ModelName: "concurrent",
					Quota:     7,
					CreatedAt: 3600,
					UseGroup:  "default",
					TokenID:   11,
					ChannelID: 12,
					NodeName:  "node-a",
					TokenUsed: 3,
				})
			}
		}()
	}
	logWait.Wait()
	flushWait.Wait()

	SaveQuotaDataCache()

	rows := quotaDataRows(t, "concurrent")
	require.Len(t, rows, 1, "the concurrent logs and flushes must converge on one row")
	assert.Equal(t, expectedCount, rows[0].Count)
	assert.Equal(t, expectedQuota, rows[0].Quota)
	assert.Equal(t, expectedTokens, rows[0].TokenUsed)

	CacheQuotaDataLock.Lock()
	remaining := len(CacheQuotaData)
	CacheQuotaDataLock.Unlock()
	assert.Zero(t, remaining, "no entry may be left behind once the last flush ran")
}

func TestSaveQuotaDataCacheWithAnEmptyCacheWritesNothing(t *testing.T) {
	resetQuotaDataCache(t)

	SaveQuotaDataCache()
	assert.Empty(t, quotaDataRows(t, "gpt-a"))
}

// TestIncreaseQuotaDataIncrementsOneOfTwoDuplicateRows reproduces the defect the
// review found in the write that conditions on the eight dimensions: it matched every
// duplicate row, so one request was applied once per duplicate and the error
// compounded with every later write.
func TestIncreaseQuotaDataIncrementsOneOfTwoDuplicateRows(t *testing.T) {
	resetQuotaDataCache(t)

	const (
		userID    = 1
		username  = "alice"
		modelName = "gpt-a"
		createdAt = 3600
		useGroup  = "default"
		tokenID   = 11
		channelID = 12
		nodeName  = "node-a"
	)
	for range 2 {
		require.NoError(t, DB.Create(&QuotaData{
			UserID: userID, Username: username, ModelName: modelName, CreatedAt: createdAt,
			UseGroup: useGroup, TokenID: tokenID, ChannelID: channelID, NodeName: nodeName,
			Count: 1, Quota: 10, TokenUsed: 3,
		}).Error)
	}
	require.Len(t, quotaDataRows(t, modelName), 2, "the fixture holds two rows for one bucket")

	LogQuotaData(QuotaDataLogParams{
		UserID: userID, Username: username, ModelName: modelName, Quota: 10, CreatedAt: createdAt,
		UseGroup: useGroup, TokenID: tokenID, ChannelID: channelID, NodeName: nodeName, TokenUsed: 3,
	})
	SaveQuotaDataCache()

	rows := quotaDataRows(t, modelName)
	require.Len(t, rows, 2, "the flush must not create a third row")
	assert.Equal(t, 2, rows[0].Count, "only the row the write named was increased")
	assert.Equal(t, 20, rows[0].Quota, "only the row the write named was increased")
	assert.Equal(t, 1, rows[1].Count, "the duplicate row must not be increased")
	assert.Equal(t, 10, rows[1].Quota, "the duplicate row must not be increased")

	// A second write must not increase the duplicate either, so the error cannot compound.
	LogQuotaData(QuotaDataLogParams{
		UserID: userID, Username: username, ModelName: modelName, Quota: 10, CreatedAt: createdAt,
		UseGroup: useGroup, TokenID: tokenID, ChannelID: channelID, NodeName: nodeName, TokenUsed: 3,
	})
	SaveQuotaDataCache()

	rows = quotaDataRows(t, modelName)
	require.Len(t, rows, 2)
	assert.Equal(t, 3, rows[0].Count)
	assert.Equal(t, 1, rows[1].Count, "the duplicate stayed at its original amount across two writes")

	var total struct {
		Count int
		Quota int
	}
	require.NoError(t, DB.Table("quota_data").
		Select("sum(count) as count, sum(quota) as quota").
		Where("model_name = ?", modelName).
		Scan(&total).Error)
	assert.Equal(t, 4, total.Count, "the bucket reads as its two rows plus the two writes, not nine")
	assert.Equal(t, 40, total.Quota)
}

func TestMergeQuotaDataCacheSumsIntoTheAmountTheFlushSkipped(t *testing.T) {
	resetQuotaDataCache(t)

	entry := &QuotaData{UserID: 1, Username: "alice", ModelName: "gpt-a", CreatedAt: 3600, UseGroup: "default", TokenID: 11, ChannelID: 12, NodeName: "node-a", Count: 2, Quota: 40, TokenUsed: 20}
	LogQuotaData(quotaDataParams(1, "gpt-a", 3600, 10))

	mergeQuotaDataCache(map[string]*QuotaData{quotaDataCacheKey(entry): entry})

	CacheQuotaDataLock.Lock()
	merged := CacheQuotaData[quotaDataCacheKey(entry)]
	CacheQuotaDataLock.Unlock()
	require.NotNil(t, merged)
	assert.Equal(t, 3, merged.Count)
	assert.Equal(t, 50, merged.Quota)
	assert.Equal(t, 30, merged.TokenUsed)

	newEntry := &QuotaData{UserID: 9, Username: "bob", ModelName: "gpt-z", CreatedAt: 7200, Count: 1, Quota: 5}
	mergeQuotaDataCache(map[string]*QuotaData{quotaDataCacheKey(newEntry): newEntry})
	CacheQuotaDataLock.Lock()
	inserted := CacheQuotaData[quotaDataCacheKey(newEntry)]
	CacheQuotaDataLock.Unlock()
	assert.Same(t, newEntry, inserted, "an entry with no concurrent amount is kept as it is")
}
