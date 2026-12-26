package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SessionUsageStore uses the primary database even when consume logs are
// disabled, delayed or stored on a separate analytics server.
type SessionUsageStore struct {
	db *gorm.DB
}

func NewSessionUsageStore() SessionUsageStore { return SessionUsageStore{db: DB} }

// Record persists immutable evidence first. A crash between the insert and
// the summary update leaves recoverable rows, never a second funding debit.
func (store SessionUsageStore) Record(ctx context.Context, event SessionUsageEvent, rootID string) error {
	if store.db == nil {
		return gorm.ErrInvalidDB
	}
	db := store.db.WithContext(ctx)
	if err := appendSessionUsage(db, event, rootID); err != nil {
		return err
	}
	return applySessionUsage(db, event.SessionKey)
}

func appendSessionUsage(db *gorm.DB, event SessionUsageEvent, rootID string) error {
	if event.SessionKey == "" || event.OperationID == "" {
		return errors.New("missing session usage identity")
	}
	event.CreatedAt = time.Now().Unix()
	events := []SessionUsageEvent{event}
	if rootID != "" {
		// A separately billed judge or tool can finish before its parent or
		// be its only paid work. They share exactly one request count.
		events = append(events, SessionUsageEvent{
			OperationID: "request:" + rootID, SessionKey: event.SessionKey,
			SessionCounters: SessionCounters{Requests: 1}, CreatedAt: event.CreatedAt,
		})
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&events).Error
}

func applySessionUsage(db *gorm.DB, key string) error {
	const batchSize = 64
	for {
		var pending []SessionUsageEvent
		err := db.Where("session_key = ? AND applied = ?", key, false).
			Order("operation_id").Limit(batchSize).Find(&pending).Error
		if err != nil || len(pending) == 0 {
			return err
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			return applySessionBatch(tx, key, pending)
		}); err != nil {
			return err
		}
		if len(pending) < batchSize {
			return nil
		}
	}
}

func applySessionBatch(tx *gorm.DB, key string, pending []SessionUsageEvent) error {
	summary := SessionUsageSummary{SessionKey: key}
	var changed bool
	for _, event := range pending {
		result := tx.Model(&SessionUsageEvent{}).
			Where("operation_id = ? AND applied = ?", event.OperationID, false).
			UpdateColumn("applied", true)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			continue
		}
		changed = true
		summary.Requests += event.Requests
		summary.Quota += event.Quota
		summary.CostUSD = summary.CostUSD.Add(event.CostUSD)
		summary.InputTokens += event.InputTokens
		summary.OutputTokens += event.OutputTokens
		summary.CacheReadTokens += event.CacheReadTokens
		summary.CacheWriteTokens += event.CacheWriteTokens
	}
	if !changed {
		return nil
	}
	increment := func(column string, amount any) clause.Expr {
		return gorm.Expr("? + ?", clause.Column{Table: clause.CurrentTable, Name: column}, amount)
	}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "session_key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"requests":           increment("requests", summary.Requests),
			"quota":              increment("quota", summary.Quota),
			"cost_usd":           increment("cost_usd", summary.CostUSD),
			"input_tokens":       increment("input_tokens", summary.InputTokens),
			"output_tokens":      increment("output_tokens", summary.OutputTokens),
			"cache_read_tokens":  increment("cache_read_tokens", summary.CacheReadTokens),
			"cache_write_tokens": increment("cache_write_tokens", summary.CacheWriteTokens),
		}),
	}).Create(&summary).Error
}

func (store SessionUsageStore) Read(ctx context.Context, key string) (SessionCounters, error) {
	if store.db == nil {
		return SessionCounters{}, gorm.ErrInvalidDB
	}
	db := store.db.WithContext(ctx)
	if err := applySessionUsage(db, key); err != nil {
		return SessionCounters{}, err
	}
	var summary SessionUsageSummary
	err := db.Where("session_key = ?", key).Limit(1).Find(&summary).Error
	return summary.SessionCounters, err
}

// Reconcile rebuilds one summary from committed evidence. The locked row
// serializes repair with concurrent increments without replaying payments.
func (store SessionUsageStore) Reconcile(ctx context.Context, key string) error {
	if store.db == nil {
		return gorm.ErrInvalidDB
	}
	db := store.db.WithContext(ctx)
	if err := applySessionUsage(db, key); err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		summary := SessionUsageSummary{SessionKey: key}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&summary).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Take(&summary).Error; err != nil {
			return err
		}
		var totals SessionCounters
		err := tx.Model(&SessionUsageEvent{}).Where("session_key = ? AND applied = ?", key, true).
			Select(`COALESCE(SUM(requests),0) AS requests, COALESCE(SUM(quota),0) AS quota,
				COALESCE(SUM(cost_usd),0) AS cost_usd, COALESCE(SUM(input_tokens),0) AS input_tokens,
				COALESCE(SUM(output_tokens),0) AS output_tokens, COALESCE(SUM(cache_read_tokens),0) AS cache_read_tokens,
				COALESCE(SUM(cache_write_tokens),0) AS cache_write_tokens`).
			Scan(&totals).Error
		if err != nil {
			return err
		}
		summary.SessionCounters = totals
		return tx.Select("*").Updates(&summary).Error
	})
}
