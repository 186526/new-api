package controller

import (
	"context"
	"errors"
	"time"

	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/metrics"
	"github.com/186526/new-api/service/batchsettle"
	"github.com/186526/new-api/setting/batch_settlement_setting"
)

func processBatchOperation(parent context.Context, operation *model.BatchOperation) error {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	if err := operation.Move(ctx, operation.State, operation.Step, model.BatchLease); err != nil {
		return err
	}
	switch operation.State {
	case model.BatchSubmitting:
		return operation.Move(ctx, model.BatchReview, "unknown", 0)
	case model.BatchApplying:
		if err := operation.Recover(ctx); err != nil {
			return err
		}
	case model.BatchPending:
		if err := pollBatchOutput(ctx, operation); err != nil {
			return err
		}
	}
	if operation.State == model.BatchReserved {
		result := batchsettle.SettlementResult{Unbilled: true, RefundQuota: operation.Reserved}
		if err := operation.Settle(ctx, result, true); err != nil {
			return err
		}
	}
	if operation.State != model.BatchDelivery {
		return nil
	}
	if operation.Step == "budget" {
		if err := operation.FinishBudget(ctx); err != nil {
			return err
		}
	}
	if operation.Step == "session" {
		if err := operation.PublishSession(ctx); err != nil {
			return err
		}
	}
	if operation.Step != "log" {
		return nil
	}
	return deliverBatchLog(ctx, operation)
}

func pollBatchOutput(ctx context.Context, operation *model.BatchOperation) error {
	settings := batch_settlement_setting.Get()
	timeout := time.Duration(settings.MaxTrackSeconds) * time.Second
	output, err := FetchBatchOutput(ctx, operation.Record)
	if err != nil {
		if time.Since(operation.CreatedAt) >= timeout {
			return operation.Move(ctx, model.BatchReview, "timeout", 0)
		}
		retryErr := operation.Move(ctx, model.BatchPending, "waiting", time.Duration(settings.PollIntervalSeconds)*time.Second)
		if errors.Is(err, errBatchStillRunning) {
			return retryErr
		}
		return errors.Join(err, retryErr)
	}
	defer output.Close()
	result, err := batchsettle.Settle(ctx, operation.Record, output)
	if body, ok := output.(batchOutput); err == nil && ok && body.completed != nil && result.PassCount != *body.completed {
		err = model.ErrQuotaReviewInvalid
	}
	if err != nil {
		if time.Since(operation.CreatedAt) >= timeout {
			return errors.Join(err, operation.Move(ctx, model.BatchReview, "output_invalid", 0))
		}
		return errors.Join(err, operation.Move(ctx, model.BatchPending, "output_invalid", time.Duration(settings.PollIntervalSeconds)*time.Second))
	}
	return operation.Settle(ctx, result, false)
}

func deliverBatchLog(ctx context.Context, operation *model.BatchOperation) error {
	result := operation.Result
	other := model.NewLogOther()
	other.SetPublic("batch", map[string]any{"id": operation.Record.BatchID, "passed": result.Passed,
		"passes": result.PassCount, "prompt_tokens": result.PromptTokens, "completion_tokens": result.CompletionTokens,
		"precharged_quota": operation.Reserved, "refunded_quota": result.RefundQuota,
		"additional_quota": result.AdditionalQuota, "unbilled": result.Unbilled})
	if err := model.RecordBatchConsumeLog(ctx, operation.Record, result, other); err != nil {
		metrics.ObserveBatchDeliveryFailure()
		return err
	}
	return operation.Move(ctx, model.BatchDone, "delivered", 0)
}
