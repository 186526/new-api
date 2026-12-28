package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service/batchsettle"
	"github.com/186526/new-api/setting/batch_settlement_setting"
	"github.com/gin-gonic/gin"
)

func ListBatchReviews(ctx *gin.Context) {
	offset, err := strconv.Atoi(ctx.DefaultQuery("offset", "0"))
	if err != nil || offset < 0 {
		quotaReviewError(ctx, model.ErrQuotaReviewInvalid)
		return
	}
	items, err := model.ListBatchReviews(ctx.Request.Context(), offset)
	if err != nil {
		quotaReviewError(ctx, err)
		return
	}
	common.ApiSuccess(ctx, items)
}

type batchReview struct {
	ID      string `json:"operation_id"`
	Action  string `json:"action"`
	Reason  string `json:"reason"`
	BatchID string `json:"batch_id"`
	Actual  *int   `json:"actual"`
}

func ReconcileBatch(ctx *gin.Context) {
	var review batchReview
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 8192)
	if err := ctx.ShouldBindJSON(&review); err != nil || strings.TrimSpace(review.Reason) == "" || len(review.Reason) > 2000 || ctx.GetInt("id") <= 0 {
		quotaReviewError(ctx, model.ErrQuotaReviewInvalid)
		return
	}
	var operation model.BatchOperation
	if err := model.DB.WithContext(ctx.Request.Context()).Where("id = ? AND state = ?", review.ID, model.BatchReview).Take(&operation).Error; err != nil {
		quotaReviewError(ctx, model.ErrQuotaReviewPending)
		return
	}
	if err := review.apply(ctx.Request.Context(), &operation, ctx.GetInt("id")); err != nil {
		if errors.Is(err, model.ErrBatchConflict) {
			quotaReviewError(ctx, model.ErrQuotaReviewPending)
			return
		}
		quotaReviewError(ctx, err)
		return
	}
	model.RecordAuditLog(ctx, model.AuditLog{Category: model.AuditCategoryOperation, Action: "batch." + review.Action, UserId: ctx.GetInt("id"), ActorRole: ctx.GetInt("role"), Success: true, Status: 200, Content: operation.ID})
	common.ApiSuccess(ctx, operation)
}

func (review batchReview) apply(ctx context.Context, operation *model.BatchOperation, operator int) error {
	if operation.Step == "ledger_uncertain" || operation.Step == "budget" {
		return model.ErrBatchConflict
	}
	event, err := common.Marshal(map[string]any{"operator": operator, "action": review.Action, "reason": review.Reason, "timestamp": time.Now().Unix(), "actual": review.Actual, "batch_id": review.BatchID})
	if err != nil {
		return err
	}
	audit := operation.Audit + string(event) + "\n"
	switch review.Action {
	case "link":
		if operation.BatchID != nil || !batchObjectID.MatchString(review.BatchID) || !strings.HasPrefix(review.BatchID, fmt.Sprintf("batch-%d-", operation.ChannelID)) {
			return model.ErrQuotaReviewInvalid
		}
		if err := review.verifyLink(ctx, operation); err != nil {
			return err
		}
		operation.Audit = audit
		operation.BatchID = &review.BatchID
		operation.Record.BatchID = review.BatchID
		return operation.Move(ctx, model.BatchPending, "linked", 0)
	case "settle", "refund":
		result := operation.Result
		if review.Action == "settle" {
			if review.Actual == nil || *review.Actual < 0 || *review.Actual > common.MaxQuota {
				return model.ErrQuotaReviewInvalid
			}
			result.Charged = *review.Actual
			result.Unbilled = false
			result.Passed = true
		} else {
			result = batchsettle.SettlementResult{Unbilled: true}
		}
		result.RefundQuota = max(operation.Reserved-result.Charged, 0)
		result.AdditionalQuota = max(result.Charged-operation.Reserved, 0)
		if operation.Legacy && common.RegionLeaseEnabled && result.Charged != 0 {
			return model.ErrBatchConflict
		}
		operation.Audit = audit
		if err := operation.Settle(ctx, result, false); err != nil {
			return err
		}
		return operation.Move(ctx, model.BatchDelivery, "budget", 0)
	default:
		return model.ErrQuotaReviewInvalid
	}
}

func (review batchReview) verifyLink(parent context.Context, operation *model.BatchOperation) error {
	if operation.Record.InputFileID == "" {
		return model.ErrQuotaReviewInvalid
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	channel, err := model.GetChannelById(operation.ChannelID, true)
	if err != nil {
		return err
	}
	probe, _ := gin.CreateTestContext(nil)
	probe.Request, err = http.NewRequestWithContext(ctx, http.MethodGet, "/v1/batches", http.NoBody)
	if err != nil {
		return err
	}
	report, err := batchStatus(probe, channel, review.BatchID)
	if err != nil {
		return model.ErrQuotaReviewPending
	}
	if report.InputFileID != operation.Record.InputFileID {
		return model.ErrQuotaReviewInvalid
	}
	return nil
}

func StartBatchOperations(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if err := model.RefreshBatchReviewMetrics(ctx); err != nil {
				common.SysError(common.LogText("batch settlement pass failed: %s", err.Error()))
			}
			operations, err := model.DueBatchOperations(ctx)
			if err != nil {
				common.SysError(common.LogText("batch settlement pass failed: %s", err.Error()))
			}
			for index := range operations {
				operation := &operations[index]
				if err := processBatchOperation(ctx, operation); err != nil && !errors.Is(err, model.ErrBatchConflict) {
					common.SysError(common.LogText("batch settlement skipped batch %s: %s", operation.ID, err.Error()))
				}
			}
			timer := time.NewTimer(time.Duration(batch_settlement_setting.Get().PollIntervalSeconds) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return func() { cancel(); <-done }
}
