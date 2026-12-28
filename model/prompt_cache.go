package model

import (
	"context"

	"gorm.io/gorm/clause"
)

// One row per settled call. The key is an opaque digest, never the client request ID.
type PromptCacheEvent struct {
	EventKey    string `gorm:"primaryKey;size:64"`
	HourStart   int64  `gorm:"index;index:idx_cache_user_hour,priority:2"`
	UserID      int    `gorm:"index:idx_cache_user_hour,priority:1"`
	TokenID     int
	ChannelID   int
	UseGroup    string `gorm:"size:64"`
	ModelName   string `gorm:"size:255"`
	InputTokens int64
	ReadTokens  int64
	WriteTokens int64
	Write5m     int64  `gorm:"column:write5m"`
	Write1h     int64  `gorm:"column:write1h"`
	Write12h    int64  `gorm:"column:write12h"`
	MissReason  string `gorm:"size:32"`
	ReadQuota   *float64
	WriteQuota  *float64
	SavedQuota  *float64
}

type PromptCacheFilter struct {
	Start     int64  `form:"start_timestamp"`
	End       int64  `form:"end_timestamp"`
	UserID    int    `form:"user_id" binding:"min=0"`
	TokenID   int    `form:"token_id" binding:"min=0"`
	ChannelID int    `form:"channel_id" binding:"min=0"`
	UseGroup  string `form:"group"`
	ModelName string `form:"model"`
}

type PromptCacheHour struct {
	HourStart   int64    `json:"hour_start"`
	Requests    int64    `json:"requests"`
	InputTokens int64    `json:"input_tokens"`
	ReadTokens  int64    `json:"read_tokens"`
	WriteTokens int64    `json:"write_tokens"`
	Write5m     int64    `json:"write_5m" gorm:"column:write5m"`
	Write1h     int64    `json:"write_1h" gorm:"column:write1h"`
	Write12h    int64    `json:"write_12h" gorm:"column:write12h"`
	ReadQuota   *float64 `json:"read_quota"`
	WriteQuota  *float64 `json:"write_quota"`
	SavedQuota  *float64 `json:"saved_quota"`
	HitRate     *float64 `json:"hit_rate"`
}

func (event PromptCacheEvent) Record(ctx context.Context) error {
	return DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&event).Error
}

func PromptCacheHours(ctx context.Context, filter PromptCacheFilter) ([]PromptCacheHour, error) {
	dimensions := PromptCacheEvent{UserID: filter.UserID, TokenID: filter.TokenID, ChannelID: filter.ChannelID, UseGroup: filter.UseGroup, ModelName: filter.ModelName}
	rows := []PromptCacheHour{}
	err := DB.WithContext(ctx).Model(&PromptCacheEvent{}).Where(&dimensions).
		Where("hour_start >= ? AND hour_start < ?", filter.Start, filter.End).
		Select(`hour_start, COUNT(*) AS requests, SUM(input_tokens) AS input_tokens,
 SUM(read_tokens) AS read_tokens, SUM(write_tokens) AS write_tokens,
 SUM(write5m) AS write5m, SUM(write1h) AS write1h, SUM(write12h) AS write12h,
 CASE WHEN COUNT(read_quota)=COUNT(*) THEN SUM(read_quota) END AS read_quota,
 CASE WHEN COUNT(write_quota)=COUNT(*) THEN SUM(write_quota) END AS write_quota,
 CASE WHEN COUNT(saved_quota)=COUNT(*) THEN SUM(saved_quota) END AS saved_quota`).
		Group("hour_start").Order("hour_start").Scan(&rows).Error
	for index := range rows {
		row := &rows[index]
		if row.InputTokens > 0 && row.ReadTokens <= row.InputTokens {
			ratio := float64(row.ReadTokens) / float64(row.InputTokens)
			row.HitRate = &ratio
		}
	}
	return rows, err
}
