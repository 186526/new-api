package model

import (
	"errors"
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

// writeQuotaDataRow adds one accumulated row to the row that already holds its
// dimensions, and inserts it when no such row exists. It reports the error instead of
// logging it: the caller keeps the row for the next flush, so a database that refuses
// the write loses nothing.
func writeQuotaDataRow(quotaData *QuotaData) error {
	existing := &QuotaData{}
	err := quotaDataRowQuery(quotaData).First(existing).Error
	if err == nil {
		return increaseQuotaData(quotaData)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	// The insert works on a copy so the accumulator keeps Id unset: Create fills the
	// primary key on success, and the entry may be merged back into the cache on a
	// later failure.
	row := *quotaData
	return DB.Table("quota_data").Create(&row).Error
}

// quotaDataRowQuery selects the dashboard row that holds the same dimensions as the
// accumulated entry.
func quotaDataRowQuery(quotaData *QuotaData) *gorm.DB {
	return DB.Table("quota_data").
		Where("user_id = ? and username = ? and model_name = ? and created_at = ? and use_group = ? and token_id = ? and channel_id = ? and node_name = ?",
			quotaData.UserID, quotaData.Username, quotaData.ModelName, quotaData.CreatedAt, quotaData.UseGroup, quotaData.TokenID, quotaData.ChannelID, quotaData.NodeName)
}

func increaseQuotaData(quotaData *QuotaData) error {
	return quotaDataRowQuery(quotaData).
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
