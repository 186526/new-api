package model

import (
	"context"
	"fmt"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/service/batchsettle"
	"gorm.io/gorm"
)

// RecordBatchConsumeLog writes the single consume log of a forwarded batch. A
// batch answers asynchronously, so there is no request context left when it
// ends; the log carries the entries an ordinary consume log carries, and
// other.batch names the batch and its accounting.
func RecordBatchConsumeLog(ctx context.Context, record batchsettle.Record, result batchsettle.SettlementResult, other *LogOther) error {
	if !common.LogConsumeEnabled {
		return nil
	}
	if LOG_DB == nil {
		return gorm.ErrInvalidDB
	}
	if record.OperationID == "" {
		return ErrBatchConflict
	}
	db := LOG_DB.WithContext(ctx)
	var count int64
	if err := db.Model(&Log{}).Where("request_id = ? AND type = ?", record.OperationID, LogTypeConsume).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return nil
	}
	if other == nil {
		other = NewLogOther()
	}
	log := &Log{
		RequestId:        record.OperationID,
		UserId:           record.UserID,
		CreatedAt:        common.GetTimestamp(),
		Type:             LogTypeConsume,
		Content:          batchSettlementContent(record, result),
		PromptTokens:     result.PromptTokens,
		CompletionTokens: result.CompletionTokens,
		ModelName:        record.Model,
		Quota:            result.Charged,
		ChannelId:        record.ChannelID,
		TokenId:          record.TokenID,
		Group:            record.Group,
		Other:            other.JSONString(),
	}
	return db.Create(log).Error
}

// batchSettlementContent is the text the log viewer shows for a batch.
func batchSettlementContent(record batchsettle.Record, result batchsettle.SettlementResult) string {
	if result.Unbilled {
		return fmt.Sprintf("batch %s: no billable output, the reservation was refunded", record.BatchID)
	}
	return fmt.Sprintf("batch %s: %d completed, %d prompt tokens, %d completion tokens", record.BatchID, result.PassCount, result.PromptTokens, result.CompletionTokens)
}
