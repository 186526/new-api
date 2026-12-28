package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service/batchsettle"
	"github.com/186526/new-api/service/gatewaybudget"
	"github.com/186526/new-api/setting/batch_settlement_setting"
	"github.com/186526/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newBatchTestDB(t *testing.T, handler http.HandlerFunc) *gorm.DB {
	t.Helper()
	db := probePairDB(t)
	previousDB, previousMemory, previousLogs := model.LOG_DB, common.MemoryCacheEnabled, common.LogConsumeEnabled
	policy := config.GlobalConfig.Get(batch_settlement_setting.ConfigName).(*batch_settlement_setting.Setting)
	prev := *policy
	t.Cleanup(func() {
		model.LOG_DB, common.MemoryCacheEnabled, common.LogConsumeEnabled = previousDB, previousMemory, previousLogs
		*policy = prev
		batch_settlement_setting.UpdateAndSync()
	})
	policy.SettleEnabled = true
	batch_settlement_setting.UpdateAndSync()
	common.MemoryCacheEnabled, common.RedisEnabled, common.RDB, model.LOG_DB, common.LogConsumeEnabled = false, false, nil, db, true
	require.NoError(t, db.AutoMigrate(&model.BatchOperation{}, &model.BatchInputFile{}, &model.QuotaBalancePublication{}, &model.User{}, &model.Token{}, &model.Ability{}, &model.Log{}, &model.SessionUsageSummary{}, &model.SessionUsageEvent{}))
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	require.NoError(t, db.Create(&model.Channel{Id: 7, Type: constant.ChannelTypeOpenAI, Key: common.GetUUID(), BaseURL: &upstream.URL}).Error)
	require.NoError(t, db.Create(&model.User{Id: 55, Username: "batch", Quota: 5000}).Error)
	require.NoError(t, db.Create(&model.Token{UserId: 55, Id: 72, Key: common.GetUUID(), RemainQuota: 5000}).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: 7, Group: "default", Model: "unquoted-batch", Enabled: true}).Error)
	require.NoError(t, db.Create(&model.BatchInputFile{FileID: "file-7-upload", ChannelID: 7, UserID: 55, Model: "unquoted-batch"}).Error)
	return db
}

func runBatchSubmit() *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/batches", strings.NewReader(`{"input_file_id":"file-7-upload","endpoint":"/v1/responses","completion_window":"24h"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Request.Header.Set("X-Session-Id", "batch-example")
	ctx.Set(common.RequestIdKey, common.NewRequestId())
	ctx.Set("id", 55)
	ctx.Set("token_id", 72)
	ctx.Set("group", "default")
	ctx.Set("channel_id", 7)
	ProxyBatches(ctx)
	ctx.Writer.WriteHeaderNow()
	return recorder
}

const batchExampleInput = `{"custom_id":"a","url":"/v1/responses","method":"POST","body":{"model":"unquoted-batch"}}
{"custom_id":"b","url":"/v1/responses","method":"POST","body":{"model":"unquoted-batch"}}`

func TestBatchPrechargeAndDurableLogRetry(t *testing.T) {
	var submissions, outputs atomic.Int32
	db := newBatchTestDB(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/files/upload/content":
			io.WriteString(writer, batchExampleInput)
		case "/v1/batches":
			submissions.Add(1)
			body, _ := io.ReadAll(request.Body)
			if !strings.Contains(string(body), `"input_file_id":"upload"`) {
				t.Error("wrapped file id reached upstream")
			}
			if quota, err := model.GetUserQuota(55, true); err != nil || quota != 3000 {
				t.Errorf("reservation before POST: %v / %v", quota, err)
			}
			io.WriteString(writer, `{"object":"batch","id":"accepted"}`)
		case "/v1/batches/accepted":
			io.WriteString(writer, `{"status":"completed","output_file_id":"output"}`)
		case "/v1/files/output/content":
			outputs.Add(1)
			io.WriteString(writer, `{"custom_id":"a","response":{"status_code":200,"body":{"model":"unquoted-batch"}}}`)
		default:
			t.Errorf("unexpected path %s", request.URL.Path)
			writer.WriteHeader(400)
		}
	})
	response := runBatchSubmit()
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.JSONEq(t, `{"object":"batch","id":"batch-7-accepted"}`, response.Body.String())
	var operation model.BatchOperation
	require.NoError(t, db.First(&operation).Error)
	require.Equal(t, model.BatchPending, operation.State)
	duplicate := operation
	model.LOG_DB = nil
	require.ErrorIs(t, processBatchOperation(t.Context(), &operation), gorm.ErrInvalidDB)
	require.Equal(t, model.BatchDelivery, operation.State)
	require.Equal(t, "log", operation.Step)
	require.ErrorIs(t, processBatchOperation(t.Context(), &duplicate), model.ErrBatchConflict)
	model.LOG_DB = db
	require.NoError(t, processBatchOperation(t.Context(), &operation))
	require.NoError(t, deliverBatchLogAgain(t.Context(), operation))
	require.Equal(t, model.BatchDone, operation.State)
	require.EqualValues(t, 1, submissions.Load())
	require.EqualValues(t, 1, outputs.Load())
	var logs []model.Log
	require.NoError(t, db.Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, operation.ID, logs[0].RequestId)
	require.Equal(t, 1000, logs[0].Quota)
	token, err := model.GetTokenById(72)
	require.NoError(t, err)
	require.Equal(t, 4000, token.RemainQuota)
	quota, err := model.GetUserQuota(55, true)
	require.NoError(t, err)
	require.Equal(t, 4000, quota)
}

func deliverBatchLogAgain(ctx context.Context, operation model.BatchOperation) error {
	return model.RecordBatchConsumeLog(ctx, operation.Record, operation.Result, nil)
}

func TestBatchExpiredWorkerTakeover(t *testing.T) {
	for _, scenario := range []struct {
		stop, state   string
		balance, logs int
	}{
		{"held", model.BatchRejected, 5000, 0},
		{"sending", model.BatchReview, 3000, 0},
		{"budget", model.BatchDone, 4000, 1},
		{"session", model.BatchDone, 4000, 1},
		{"log", model.BatchDone, 4000, 1},
		{"logged", model.BatchDone, 4000, 1},
	} {
		t.Run(scenario.stop, func(t *testing.T) {
			db := newBatchTestDB(t, func(_ http.ResponseWriter, request *http.Request) {
				t.Errorf("unexpected upstream request after takeover: %s", request.Method)
			})
			previous := interruptedBatch(t, scenario.stop)
			require.NoError(t, db.Model(&previous).UpdateColumn("due", 0).Error)
			due, err := model.DueBatchOperations(t.Context())
			require.NoError(t, err)
			require.Len(t, due, 1)
			require.NoError(t, processBatchOperation(t.Context(), &due[0]))
			require.ErrorIs(t, processBatchOperation(t.Context(), &previous), model.ErrBatchConflict)
			var stored model.BatchOperation
			require.NoError(t, db.Take(&stored, "id = ?", previous.ID).Error)
			require.Equal(t, scenario.state, stored.State)
			quota, err := model.GetUserQuota(55, true)
			require.NoError(t, err)
			require.Equal(t, scenario.balance, quota)
			token, err := model.GetTokenById(72)
			require.NoError(t, err)
			require.Equal(t, scenario.balance, token.RemainQuota)
			var logs []model.Log
			require.NoError(t, db.Where("request_id = ?", previous.ID).Find(&logs).Error)
			require.Len(t, logs, scenario.logs)
			if len(logs) > 0 {
				require.Equal(t, 1000, logs[0].Quota)
			}
		})
	}
}

func interruptedBatch(t *testing.T, stop string) model.BatchOperation {
	t.Helper()
	record := batchsettle.Record{UserID: 55, TokenID: 72, ChannelID: 7, Model: "unquoted-batch", PrechargedQuota: 2000}
	operation, err := model.ReserveBatch(t.Context(), record, gatewaybudget.Scope{})
	require.NoError(t, err)
	if stop == "held" {
		return *operation
	}
	require.NoError(t, operation.Move(t.Context(), model.BatchSubmitting, "sending", model.BatchLease))
	if stop == "sending" {
		return *operation
	}
	operation.Record.BatchID = "batch-7-accepted"
	operation.BatchID = &operation.Record.BatchID
	require.NoError(t, operation.Move(t.Context(), model.BatchPending, "accepted", model.BatchLease))
	require.NoError(t, operation.Settle(t.Context(), batchsettle.SettlementResult{Charged: 1000}, false))
	if stop != "budget" {
		require.NoError(t, operation.FinishBudget(t.Context()))
	}
	if stop == "log" || stop == "logged" {
		require.NoError(t, operation.PublishSession(t.Context()))
	}
	if stop == "logged" {
		require.NoError(t, deliverBatchLogAgain(t.Context(), *operation))
	}
	return *operation
}

func TestBatchUpstreamFailure(t *testing.T) {
	for _, status := range []int{400, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			db := newBatchTestDB(t, func(writer http.ResponseWriter, request *http.Request) {
				if request.Method == "GET" {
					io.WriteString(writer, batchExampleInput)
					return
				}
				writer.WriteHeader(status)
				io.WriteString(writer, `{"error":"upstream"}`)
			})
			response := runBatchSubmit()
			require.Equal(t, status, response.Code, response.Body.String())
			require.JSONEq(t, `{"error":"upstream"}`, response.Body.String())
			var operation model.BatchOperation
			require.NoError(t, db.First(&operation).Error)
			quota, err := model.GetUserQuota(55, true)
			require.NoError(t, err)
			if status == 400 {
				require.Equal(t, model.BatchRejected, operation.State)
				require.Equal(t, 5000, quota)
			} else {
				require.Equal(t, model.BatchReview, operation.State)
				require.Equal(t, 3000, quota)
				review := batchReview{Action: "refund", Reason: "confirmed rejected"}
				require.NoError(t, review.apply(t.Context(), &operation, 1))
				require.Contains(t, operation.Audit, "confirmed rejected")
				quota, err = model.GetUserQuota(55, true)
				require.NoError(t, err)
				require.Equal(t, 5000, quota)
			}
		})
	}
}
func TestBatchRejectsWrongOwnerAndDeniedModelBeforeSubmission(t *testing.T) {
	var submissions, reads atomic.Int32
	db := newBatchTestDB(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodPost {
			submissions.Add(1)
			return
		}
		reads.Add(1)
		io.WriteString(writer, batchExampleInput)
	})
	require.NoError(t, db.Model(&model.BatchInputFile{}).Where("user_id = ?", 55).Update("user_id", 99).Error)
	require.Equal(t, 403, runBatchSubmit().Code)
	require.Zero(t, reads.Load())
	require.NoError(t, db.Model(&model.BatchInputFile{}).Where("user_id = ?", 99).Update("user_id", 55).Error)
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 72).Updates(map[string]any{"model_limits_enabled": true, "model_limits": "another-model"}).Error)
	require.Equal(t, 403, runBatchSubmit().Code)
	require.EqualValues(t, 1, reads.Load())
	require.Zero(t, submissions.Load())
}

func TestBatchReconciliationRequiresSameInput(t *testing.T) {
	db := newBatchTestDB(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/files/upload/content":
			io.WriteString(writer, batchExampleInput)
		case "/v1/batches":
			writer.WriteHeader(503)
		case "/v1/batches/other":
			io.WriteString(writer, `{"input_file_id":"unrelated","status":"in_progress"}`)
		case "/v1/batches/found":
			io.WriteString(writer, `{"input_file_id":"upload","status":"in_progress"}`)
		default:
			t.Errorf("unexpected path %s", request.URL.Path)
			writer.WriteHeader(400)
		}
	})
	require.Equal(t, 503, runBatchSubmit().Code)
	var operation model.BatchOperation
	require.NoError(t, db.First(&operation).Error)
	bad := batchReview{Action: "link", Reason: "wrong", BatchID: "batch-7-other"}
	require.ErrorIs(t, bad.apply(t.Context(), &operation, 1), model.ErrQuotaReviewInvalid)
	require.Nil(t, operation.BatchID)
	good := batchReview{Action: "link", Reason: "verified", BatchID: "batch-7-found"}
	require.NoError(t, good.apply(t.Context(), &operation, 1))
	require.Equal(t, model.BatchPending, operation.State)
	require.Equal(t, "batch-7-found", *operation.BatchID)
}
