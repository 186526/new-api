package model

import (
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QuotaData 柱状图数据
type QuotaData struct {
	Id                  int    `json:"id"`
	UserID              int    `json:"user_id" gorm:"index"`
	Username            string `json:"username" gorm:"index:idx_qdt_model_user_name,priority:2;size:64;default:''"`
	ModelName           string `json:"model_name" gorm:"index:idx_qdt_model_user_name,priority:1;size:64;default:''"`
	CreatedAt           int64  `json:"created_at" gorm:"bigint;index:idx_qdt_created_at,priority:2"`
	UseGroup            string `json:"use_group" gorm:"index;size:64;default:''"`
	TokenID             int    `json:"token_id" gorm:"index;default:0"`
	ChannelID           int    `json:"channel_id" gorm:"index;default:0"`
	NodeName            string `json:"node_name" gorm:"index;size:64;default:''"`
	TokenUsed           int    `json:"token_used" gorm:"default:0"`
	Count               int    `json:"count" gorm:"default:0"`
	Quota               int    `json:"quota" gorm:"default:0"`
	CacheReadTokens     int64  `json:"cache_read_tokens" gorm:"default:0"`
	CacheCreationTokens int64  `json:"cache_creation_tokens" gorm:"default:0"`
}

type QuotaDataLogParams struct {
	UserID              int
	Username            string
	ModelName           string
	Quota               int
	CreatedAt           int64
	TokenUsed           int
	CacheReadTokens     int64
	CacheCreationTokens int64
	UseGroup            string
	TokenID             int
	ChannelID           int
	NodeName            string
}

func UpdateQuotaData() {
	for {
		if common.DataExportEnabled {
			common.SysLog(common.LogText("updating dashboard data..."))
			SaveQuotaDataCache()
		}
		time.Sleep(time.Duration(common.DataExportInterval) * time.Minute)
	}
}

var CacheQuotaData = make(map[string]*QuotaData)
var CacheQuotaDataLock = sync.Mutex{}

// quotaDataFlushLock serialises the flushes: UpdateQuotaData's ticker and the
// shutdown flush in main.go can overlap, and two flushes would write the rows they
// each took into the same database rows.
var quotaDataFlushLock = sync.Mutex{}

// quotaDataCacheKey identifies the database row an accumulator belongs to. The
// dimensions are joined with NUL rather than a printable character so a username
// or model name cannot make two different rows produce the same key.
func quotaDataCacheKey(quotaData *QuotaData) string {
	return fmt.Sprintf("%d\x00%s\x00%s\x00%d\x00%s\x00%d\x00%d\x00%s",
		quotaData.UserID,
		quotaData.Username,
		quotaData.ModelName,
		quotaData.CreatedAt,
		quotaData.UseGroup,
		quotaData.TokenID,
		quotaData.ChannelID,
		quotaData.NodeName,
	)
}

func logQuotaDataCache(quotaData *QuotaData) {
	key := quotaDataCacheKey(quotaData)
	count := quotaData.Count
	quota := quotaData.Quota
	tokenUsed := quotaData.TokenUsed
	cachedQuotaData, ok := CacheQuotaData[key]
	if ok {
		cachedQuotaData.Count += count
		cachedQuotaData.Quota += quota
		cachedQuotaData.TokenUsed += tokenUsed
		cachedQuotaData.CacheReadTokens += quotaData.CacheReadTokens
		cachedQuotaData.CacheCreationTokens += quotaData.CacheCreationTokens
		quotaData = cachedQuotaData
	}
	CacheQuotaData[key] = quotaData
}

func LogQuotaData(params QuotaDataLogParams) {
	// 只精确到小时
	createdAt := params.CreatedAt - (params.CreatedAt % 3600)
	quotaData := &QuotaData{
		UserID:              params.UserID,
		Username:            params.Username,
		ModelName:           params.ModelName,
		CreatedAt:           createdAt,
		UseGroup:            params.UseGroup,
		TokenID:             params.TokenID,
		ChannelID:           params.ChannelID,
		NodeName:            params.NodeName,
		Count:               1,
		Quota:               params.Quota,
		TokenUsed:           params.TokenUsed,
		CacheReadTokens:     max(0, params.CacheReadTokens),
		CacheCreationTokens: max(0, params.CacheCreationTokens),
	}

	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	logQuotaDataCache(quotaData)
}

// SaveQuotaDataCache writes the accumulated rows to the database and returns them
// to the cache if their write failed. The cache mutex is held only for the swap at
// the start, so a slow database delays no request that calls LogQuotaData.
func SaveQuotaDataCache() {
	quotaDataFlushLock.Lock()
	defer quotaDataFlushLock.Unlock()

	quotaData, ok := takeQuotaDataCache()
	if !ok {
		return
	}
	failed := make(map[string]*QuotaData)
	for key, entry := range quotaData {
		if err := writeQuotaDataRow(entry); err != nil {
			common.SysError(common.LogText("failed to save dashboard data for user %d model %s: %s", entry.UserID, entry.ModelName, err.Error()))
			failed[key] = entry
		}
	}
	mergeQuotaDataCache(failed)
	common.SysLog(common.LogText("saved dashboard data, %d records, %d kept for retry", len(quotaData), len(failed)))
}

// takeQuotaDataCache swaps the accumulated rows out of the cache and reports whether
// there was anything to write. The returned map owns those rows from then on: a row
// logged while the flush runs is accumulated into the fresh map that replaces it, so
// the flush can only ever write the rows it took.
func takeQuotaDataCache() (map[string]*QuotaData, bool) {
	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	if len(CacheQuotaData) == 0 {
		return nil, false
	}
	quotaData := CacheQuotaData
	CacheQuotaData = make(map[string]*QuotaData)
	return quotaData, true
}

// mergeQuotaDataCache puts the rows whose write failed back into the cache. A row
// is summed into whatever the cache accumulated for the same dimensions during the
// flush, because both amounts are still owed to the database row. The lock covers
// this merge and nothing else; no database call happens inside it.
func mergeQuotaDataCache(entries map[string]*QuotaData) {
	if len(entries) == 0 {
		return
	}
	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	for key, entry := range entries {
		cached, ok := CacheQuotaData[key]
		if !ok {
			CacheQuotaData[key] = entry
			continue
		}
		cached.Count += entry.Count
		cached.Quota += entry.Quota
		cached.TokenUsed += entry.TokenUsed
		cached.CacheReadTokens += entry.CacheReadTokens
		cached.CacheCreationTokens += entry.CacheCreationTokens
	}
}

// writeQuotaDataRow adds one accumulated row to the single dashboard row that holds
// its dimensions, inserting it when no row does. It reports the error instead of
// logging it: the caller keeps the row for the next flush, so a database that refuses
// the write loses nothing.
//
// Exactly one row is written. quota_data carries no unique index over its eight
// dimensions, so a second proxy replica flushing the same hour can still insert a row
// the first replica is already updating, and both rows then hold part of the bucket.
// Selecting the lowest id and updating by primary key means a later write reaches only
// one of those rows. The alternative, updating by the eight dimensions, matches every
// duplicate and applies each write once per duplicate, which inflates the bucket by
// the size of every later write.
//
// The residual overstatement has two separate causes, and only one of them is a
// duplicate row. A lost-commit retry creates no row at all: Create commits, the caller
// is told it failed and keeps the entry, and the next flush finds the committed row and
// adds the same amounts to it again, so one row carries those amounts twice. That is
// reachable from a single process and is the likelier case on this deployment. A second
// replica creates a genuine duplicate row, which the single-row write keeps from
// compounding.
//
// What the dashboard then reports is the sum over the rows, because every reader
// aggregates: see GetQuotaDataByUsername, GetQuotaDataByUserId, GetQuotaDataGroupByUser,
// GetAllQuotaDates, getRootFlowQuotaData, getAdminFlowQuotaData, getSelfFlowQuotaData,
// GetRankingQuotaTotals and GetRankingQuotaBuckets. Duplicates holding distinct amounts
// sum to the bucket's true total and this write path keeps that true. A retried lost
// commit overstates the bucket by that request, and a duplicate left holding amounts
// already written overstates it by those amounts; neither is reconciled, so the bucket
// stays overstated. That is bounded wrong data, not correct data. The unique index with
// an upsert removes the duplicates themselves; it is not in this change because
// AutoMigrate cannot add a unique index to a table that already holds duplicates, so it
// has to follow a dedupe step in model/main.go before AutoMigrate runs, which is
// outside this file.
func writeQuotaDataRow(quotaData *QuotaData) error {
	existing := &QuotaData{}
	result := quotaDataRowQuery(quotaData).
		Select("id").
		Order("id ASC").
		Limit(1).
		Find(existing)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		// The insert works on a copy so the accumulator keeps Id unset: Create fills the
		// primary key on success, and the entry may be merged back into the cache on a
		// later failure.
		row := *quotaData
		return DB.Table("quota_data").Create(&row).Error
	}
	return increaseQuotaData(existing.Id, quotaData)
}

// quotaDataRowQuery selects the dashboard rows that hold the same dimensions as the
// accumulated entry.
func quotaDataRowQuery(quotaData *QuotaData) *gorm.DB {
	return DB.Table("quota_data").
		Where("user_id = ? and username = ? and model_name = ? and created_at = ? and use_group = ? and token_id = ? and channel_id = ? and node_name = ?",
			quotaData.UserID, quotaData.Username, quotaData.ModelName, quotaData.CreatedAt, quotaData.UseGroup, quotaData.TokenID, quotaData.ChannelID, quotaData.NodeName)
}

// increaseQuotaData adds the accumulated amounts to one row, named by primary key. A
// condition on the eight dimensions would match every duplicate row at once.
func increaseQuotaData(id int, quotaData *QuotaData) error {
	return DB.Table("quota_data").
		Where("id = ?", id).
		Updates(map[string]any{
			"count":                 gorm.Expr("count + ?", quotaData.Count),
			"quota":                 gorm.Expr("quota + ?", quotaData.Quota),
			"token_used":            gorm.Expr("token_used + ?", quotaData.TokenUsed),
			"cache_read_tokens":     gorm.Expr("cache_read_tokens + ?", quotaData.CacheReadTokens),
			"cache_creation_tokens": gorm.Expr("cache_creation_tokens + ?", quotaData.CacheCreationTokens),
		}).Error
}

func GetQuotaDataByUsername(username string, startTime int64, endTime int64) (quotaData []*QuotaData, err error) {
	var quotaDatas []*QuotaData
	// 从quota_data表中查询数据
	err = DB.Table("quota_data").
		Select("user_id, username, model_name, created_at, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, sum(cache_read_tokens) as cache_read_tokens, sum(cache_creation_tokens) as cache_creation_tokens").
		Where("username = ? and created_at >= ? and created_at <= ?", username, startTime, endTime).
		Group("user_id, username, model_name, created_at").
		Find(&quotaDatas).Error
	return quotaDatas, err
}

func GetQuotaDataByUserId(userId int, startTime int64, endTime int64) (quotaData []*QuotaData, err error) {
	var quotaDatas []*QuotaData
	// 从quota_data表中查询数据
	err = DB.Table("quota_data").
		Select("user_id, username, model_name, created_at, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, sum(cache_read_tokens) as cache_read_tokens, sum(cache_creation_tokens) as cache_creation_tokens").
		Where("user_id = ? and created_at >= ? and created_at <= ?", userId, startTime, endTime).
		Group("user_id, username, model_name, created_at").
		Find(&quotaDatas).Error
	return quotaDatas, err
}

func GetQuotaDataGroupByUser(startTime int64, endTime int64) (quotaData []*QuotaData, err error) {
	var quotaDatas []*QuotaData
	err = DB.Table("quota_data").
		Select("username, created_at, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, sum(cache_read_tokens) as cache_read_tokens, sum(cache_creation_tokens) as cache_creation_tokens").
		Where("created_at >= ? and created_at <= ?", startTime, endTime).
		Group("username, created_at").
		Find(&quotaDatas).Error
	return quotaDatas, err
}

func GetAllQuotaDates(startTime int64, endTime int64, username string) (quotaData []*QuotaData, err error) {
	if username != "" {
		return GetQuotaDataByUsername(username, startTime, endTime)
	}
	var quotaDatas []*QuotaData
	// 从quota_data表中查询数据
	// only select model_name, sum(count) as count, sum(quota) as quota, model_name, created_at from quota_data group by model_name, created_at;
	//err = DB.Table("quota_data").Where("created_at >= ? and created_at <= ?", startTime, endTime).Find(&quotaDatas).Error
	err = DB.Table("quota_data").Select("model_name, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, sum(cache_read_tokens) as cache_read_tokens, sum(cache_creation_tokens) as cache_creation_tokens, created_at").Where("created_at >= ? and created_at <= ?", startTime, endTime).Group("model_name, created_at").Find(&quotaDatas).Error
	return quotaDatas, err
}
