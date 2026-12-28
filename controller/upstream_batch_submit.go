package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/batchsettle"
	"github.com/186526/new-api/service/gatewaybudget"
	"github.com/gin-gonic/gin"
)

var batchObjectID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,255}$`)

func submitBatchObject(ctx *gin.Context, submission batchSubmission) {
	parent, cancel := context.WithTimeout(ctx.Request.Context(), 2*time.Minute)
	defer cancel()
	ctx.Request = ctx.Request.WithContext(parent)
	batch := ctx.Request.URL.Path == "/v1/batches"
	var operation *model.BatchOperation
	if batch {
		var err error
		operation, err = submission.prepare(ctx)
		if err != nil {
			writeBatchRefusal(ctx, err)
			return
		}
	}
	if operation != nil {
		ctx.Header("X-Batch-Operation", operation.ID)
		if err := operation.Move(parent, model.BatchSubmitting, "sending", model.BatchLease); err != nil {
			writeUpstreamProxyError(ctx, 503, "batch_unavailable", "batch tracking unavailable")
			return
		}
	}
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	ctx.Request = ctx.Request.WithContext(httptrace.WithClientTrace(parent, trace))
	response, apiErr := sendUpstreamProxy(ctx, submission.channel, http.MethodPost, ctx.Request.URL.Path, submission.body, ctx.GetHeader("Content-Type"))
	if apiErr != nil {
		finishBatchFailure(ctx, operation, !connected.Load())
		writeAPIError(ctx, apiErr)
		return
	}
	defer service.CloseResponseBodyGracefully(response)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		finishBatchFailure(ctx, operation, response.StatusCode >= 400 && response.StatusCode < 500 && response.StatusCode != 408)
		copyUpstreamAnswer(ctx, response, 0)
		return
	}
	persistBatchAnswer(ctx, submission, operation, response)
}

func writeBatchRefusal(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, errBatchPermission):
		writeUpstreamProxyError(ctx, 403, "batch_forbidden", "batch file or model unavailable")
	case errors.Is(err, model.ErrQuotaTokenInsufficient), errors.Is(err, model.ErrQuotaWalletInsufficient), errors.Is(err, model.ErrRegionLeaseUnavailable), errors.Is(err, gatewaybudget.ErrLimit):
		writeUpstreamProxyError(ctx, 403, "insufficient_quota", "insufficient batch quota")
	case errors.Is(err, gatewaybudget.ErrUnavailable), errors.Is(err, model.ErrBatchConflict):
		writeUpstreamProxyError(ctx, 503, "batch_unavailable", "batch tracking unavailable")
	default:
		writeUpstreamProxyError(ctx, 400, "invalid_batch_input", "batch input could not be validated")
	}
}

func finishBatchFailure(ctx *gin.Context, operation *model.BatchOperation, rejected bool) {
	if operation == nil {
		return
	}
	detached, cancel := context.WithTimeout(context.WithoutCancel(ctx.Request.Context()), 10*time.Second)
	defer cancel()
	var err error
	if rejected {
		err = operation.Settle(detached, batchsettle.SettlementResult{Unbilled: true, RefundQuota: operation.Reserved}, true)
		if err == nil {
			err = operation.FinishBudget(detached)
		}
	} else {
		err = operation.Move(detached, model.BatchReview, "unknown", 0)
	}
	if err != nil {
		common.SysError(common.LogText("batch settlement skipped batch %s: %s", operation.ID, err.Error()))
	}
}

func persistBatchAnswer(ctx *gin.Context, submission batchSubmission, operation *model.BatchOperation, response *http.Response) {
	raw, err := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
	if err != nil || len(raw) > 8<<20 {
		finishBatchFailure(ctx, operation, false)
		writeUpstreamProxyError(ctx, 502, "batch_invalid_response", "invalid upstream response")
		return
	}
	answer := rewriteUpstreamAnswer(ctx.Request.URL.Path, raw, submission.channel.Id)
	id := answerBatchID(answer)
	if !batchObjectID.MatchString(id) {
		finishBatchFailure(ctx, operation, false)
		writeUpstreamProxyError(ctx, 502, "batch_invalid_response", "upstream identifier missing")
		return
	}
	detached, cancel := context.WithTimeout(context.WithoutCancel(ctx.Request.Context()), 10*time.Second)
	defer cancel()
	switch {
	case operation != nil:
		operation.Record.BatchID = id
		operation.BatchID = &id
		err = operation.Move(detached, model.BatchPending, "accepted", 0)
	case submission.batchCreated(ctx, answer):
		prechargeBatch(ctx, submission, id)
	default:
		file := model.BatchInputFile{FileID: id, ChannelID: submission.channel.Id, UserID: submission.info.UserId, Model: common.GetContextKeyString(ctx, constant.ContextKeyOriginalModel)}
		err = model.DB.WithContext(detached).Create(&file).Error
	}
	if err != nil {
		writeUpstreamProxyError(ctx, 503, "batch_tracking_failed", "upstream response pending reconciliation")
		return
	}
	for key, values := range response.Header {
		switch strings.ToLower(key) {
		case "content-length", "content-encoding", "content-type", "transfer-encoding", "connection":
			continue
		}
		for _, value := range values {
			ctx.Writer.Header().Add(key, value)
		}
	}
	ctx.Data(response.StatusCode, "application/json", answer)
}
