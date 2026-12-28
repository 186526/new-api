package model

import (
	"context"
	"time"

	"github.com/186526/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BudgetThreshold struct {
	ScopeKey string `gorm:"primaryKey;size:128"`
	Level    int
	Revision int64
}

type BudgetNotice struct {
	EventID   string `gorm:"primaryKey;size:64" json:"event_id"`
	ScopeKey  string `gorm:"size:128" json:"scope"`
	Threshold int    `json:"threshold"`
	Status    string `gorm:"size:16;index:idx_notice_due,priority:1" json:"status"`
	RetryAt   int64  `gorm:"index:idx_notice_due,priority:2" json:"-"`
	CreatedAt int64  `json:"created_at"`
}

// Store each crossing and advance its watermark in the same transaction.
func RecordBudgetLevel(ctx context.Context, key string, percent int64) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var level int
		for _, step := range []int{50, 80, 100} {
			if percent >= int64(step) {
				level = step
			}
		}
		var previous BudgetThreshold
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&BudgetThreshold{ScopeKey: key}).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("scope_key = ?", key).First(&previous).Error; err != nil {
			return err
		}
		priorLevel := previous.Level
		if priorLevel == level {
			return nil
		}
		update := tx.Model(&previous).Where("revision = ?", previous.Revision).Updates(map[string]any{"level": level, "revision": previous.Revision + 1})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return gorm.ErrInvalidTransaction
		}
		for _, step := range []int{50, 80, 100} {
			if step <= priorLevel || step > level {
				continue
			}
			event := BudgetNotice{EventID: common.GetUUID(), ScopeKey: key, Threshold: step, Status: "pending"}
			if err := tx.Create(&event).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func DeliverBudgetNotices(ctx context.Context, send func(context.Context, BudgetNotice) error) error {
	now := time.Now().Unix()
	var due []BudgetNotice
	if err := DB.WithContext(ctx).Where("status <> ? AND retry_at <= ?", "sent", now).Order("retry_at").Limit(10).Find(&due).Error; err != nil {
		return err
	}
	for _, notice := range due {
		lease := now + 60
		claim := DB.WithContext(ctx).Model(&notice).Where("status <> ? AND retry_at <= ?", "sent", now).Update("retry_at", lease)
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}
		state := "sent"
		if err := send(ctx, notice); err != nil {
			state = "failed"
		}
		if err := DB.WithContext(ctx).Model(&notice).Where("retry_at = ?", lease).Update("status", state).Error; err != nil {
			return err
		}
	}
	return nil
}
