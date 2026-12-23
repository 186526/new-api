package model

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/batchsettle"
)

// RecordBatchConsumeLog writes the single consume log of a forwarded batch. A
// batch answers asynchronously, so there is no request context left when it
// ends; the log carries the entries an ordinary consume log carries, and
// other.batch names the batch and its accounting.
func RecordBatchConsumeLog(record batchsettle.Record, result batchsettle.SettlementResult, other *LogOther) {
	if !common.LogConsumeEnabled {
		return
	}
	if other == nil {
		other = NewLogOther()
	}
	log := &Log{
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
	if err := createLog(log); err != nil {
		common.SysLog(common.LogText("failed to record the consume log of batch %s: %s", record.BatchID, err.Error()))
	}
}

// batchSettlementContent is the text the log viewer shows for a batch.
func batchSettlementContent(record batchsettle.Record, result batchsettle.SettlementResult) string {
	if result.Unbilled {
		return fmt.Sprintf("batch %s: no billable output, the reservation was refunded", record.BatchID)
	}
	return fmt.Sprintf("batch %s: %d completed, %d prompt tokens, %d completion tokens", record.BatchID, result.PassCount, result.PromptTokens, result.CompletionTokens)
}
