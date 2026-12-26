package model

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (store SessionUsageStore) TrackBatch(ctx context.Context, batch SessionUsageBatch) error {
	if store.db == nil {
		return gorm.ErrInvalidDB
	}
	if batch.BatchID == "" || batch.OperationID == "" || batch.SessionKey == "" || batch.RootID == "" || batch.ChannelID <= 0 {
		return errors.New("missing batch usage identity")
	}
	return store.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&batch).Error
}

func (store SessionUsageStore) DueBatches(ctx context.Context, now int64) ([]SessionUsageBatch, error) {
	if store.db == nil {
		return nil, gorm.ErrInvalidDB
	}
	var batches []SessionUsageBatch
	err := store.db.WithContext(ctx).Where("next_poll <= ?", now).
		Order("next_poll, operation_id").Limit(32).Find(&batches).Error
	return batches, err
}

// The next due time doubles as a lease. Only one admin can move a given
// version forward, and a crash leaves it eligible at the next deadline.
func (store SessionUsageStore) ClaimBatch(ctx context.Context, batch SessionUsageBatch, until int64) (bool, error) {
	if until <= batch.NextPoll {
		return false, errors.New("batch lease must advance")
	}
	result := store.db.WithContext(ctx).Model(&SessionUsageBatch{}).
		Where("operation_id = ? AND next_poll = ?", batch.OperationID, batch.NextPoll).
		UpdateColumn("next_poll", until)
	return result.RowsAffected == 1, result.Error
}

// Only drop tracking after the idempotent event and summary are durable.
func (store SessionUsageStore) FinishBatch(ctx context.Context, batch SessionUsageBatch, counters SessionCounters) error {
	event := SessionUsageEvent{
		OperationID: batch.OperationID + ":batch", SessionKey: batch.SessionKey,
		SessionCounters: counters,
	}
	if err := store.Record(ctx, event, batch.RootID); err != nil {
		return err
	}
	return store.db.WithContext(ctx).Where("operation_id = ? AND next_poll = ?", batch.OperationID, batch.NextPoll).
		Delete(&SessionUsageBatch{}).Error
}
