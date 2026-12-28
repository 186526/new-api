package model

import (
	"context"
	"time"

	"gorm.io/gorm/clause"
)

// One lease per complete hour across all management nodes.
type PromptCacheNotice struct {
	HourStart int64 `gorm:"primaryKey;autoIncrement:false"`
	RetryAt   int64
	Complete  bool
}

func (notice *PromptCacheNotice) Claim(ctx context.Context) (bool, error) {
	db := DB.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(notice).Error; err != nil {
		return false, err
	}
	now := time.Now().Unix()
	notice.RetryAt = now + 60
	result := db.Model(notice).Where("complete = ? AND retry_at <= ?", false, now).Update("retry_at", notice.RetryAt)
	return result.RowsAffected == 1, result.Error
}

func (notice PromptCacheNotice) Finish(ctx context.Context) error {
	return DB.WithContext(ctx).Model(&notice).Where("retry_at = ?", notice.RetryAt).Update("complete", true).Error
}

func (notice PromptCacheNotice) MissReasons(ctx context.Context) (map[string]int64, error) {
	var groups []struct {
		MissReason string
		Count      int64
	}
	err := DB.WithContext(ctx).Model(&PromptCacheEvent{}).Where("hour_start = ? AND miss_reason <> ?", notice.HourStart, "").
		Select("miss_reason, COUNT(*) AS count").Group("miss_reason").Scan(&groups).Error
	if err != nil {
		return nil, err
	}
	reasons := make(map[string]int64, len(groups))
	for _, group := range groups {
		reasons[group.MissReason] = group.Count
	}
	return reasons, nil
}
