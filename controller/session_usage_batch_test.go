package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/batch_settlement_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func sessionBatchFixture(t *testing.T, withRedis bool) (*gin.Context, batchSubmission) {
	t.Helper()
	db := probePairDB(t)
	require.NoError(t, db.AutoMigrate(&model.SessionUsageBatch{}, &model.SessionUsageSummary{}, &model.SessionUsageEvent{}))
	setting := config.GlobalConfig.Get(batch_settlement_setting.ConfigName).(*batch_settlement_setting.Setting)
	previous := *setting
	t.Cleanup(func() {
		*setting = previous
		batch_settlement_setting.UpdateAndSync()
	})
	setting.SettleEnabled = !withRedis
	batch_settlement_setting.UpdateAndSync()
	if !withRedis {
		common.RDB, common.RedisEnabled = nil, false
	}
	ctx := upstreamBatchTestContext(http.MethodPost, "/v1/batches")
	ctx.Request.Header.Set("X-Session-Id", "batch-thread")
	ctx.Set(common.RequestIdKey, common.NewRequestId())
	ctx.Set("id", 55)
	ctx.Set("token_id", 72)
	ctx.Set("group", "default")
	return ctx, batchSubmission{channel: &model.Channel{Id: 7, Type: constant.ChannelTypeOpenAI}, info: upstreamSubmissionInfo(ctx)}
}

func TestSessionBatchTrackingRequiresIdentity(t *testing.T) {
	for _, mode := range []string{"no-redis", "billing-off"} {
		t.Run(mode, func(t *testing.T) {
			ctx, submission := sessionBatchFixture(t, mode == "billing-off")
			anonymous := ctx.Copy()
			anonymous.Request = ctx.Request.Clone(t.Context())
			anonymous.Request.Header.Del("X-Session-Id")
			require.Nil(t, prechargeBatch(anonymous, submission, "batch-7-anonymous"))
			require.Nil(t, prechargeBatch(ctx, submission, "batch-7-registered"))
			require.Nil(t, prechargeBatch(ctx, submission, "batch-7-registered"))
			var rows []model.SessionUsageBatch
			require.NoError(t, model.DB.Find(&rows).Error)
			require.Len(t, rows, 1)
			require.Equal(t, "batch-7-registered", rows[0].BatchID)
			require.Equal(t, submission.info.SessionAttribution.Key, rows[0].SessionKey)
			require.Equal(t, submission.info.SessionAttribution.RootID, rows[0].RootID)
			require.Equal(t, submission.channel.Id, rows[0].ChannelID)
		})
	}
}

func TestSessionBatchRetriesTransientStorageFailure(t *testing.T) {
	ctx, submission := sessionBatchFixture(t, false)
	var attempts atomic.Int32
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("fail_once", func(db *gorm.DB) {
		if _, ok := db.Statement.Dest.(*model.SessionUsageBatch); ok && attempts.Add(1) == 1 {
			db.AddError(context.DeadlineExceeded)
		}
	}))
	require.Nil(t, prechargeBatch(ctx, submission, "batch-7-retry"))
	_, finished := model.WaitDetachedQuotaWork(3 * time.Second)
	require.True(t, finished)
	require.EqualValues(t, 2, attempts.Load())
	var rows []model.SessionUsageBatch
	require.NoError(t, model.DB.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "batch-7-retry", rows[0].BatchID)
}

func TestSessionBatchPollRetriesThenRecordsWithoutBilling(t *testing.T) {
	ctx, submission := sessionBatchFixture(t, false)
	var statuses, outputs atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/batches/registered":
			if statuses.Add(1) == 1 {
				_, _ = io.WriteString(writer, `{"status":"in_progress"}`)
				return
			}
			_, _ = io.WriteString(writer, `{"status":"completed","output_file_id":"file-output"}`)
		case "/v1/files/file-output/content":
			if outputs.Add(1) == 1 {
				writer.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(writer, `{"response":{"status_code":200,"body":{"model":"no-price","usage":{"input_tokens":19,"output_tokens":3,"input_tokens_details":{"cached_tokens":5,"cache_write_tokens":2}}}}}
{"response":{"status_code":500,"body":{"usage":{"prompt_tokens":500}}}}`)
		default:
			t.Errorf("unexpected batch path %q", request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)
	submission.channel.BaseURL = &upstream.URL
	require.NoError(t, model.DB.Create(submission.channel).Error)
	require.Nil(t, prechargeBatch(ctx, submission, "batch-7-registered"))
	settings := batch_settlement_setting.Get()
	next := time.Now()
	for range 4 {
		next = next.Add(time.Duration(settings.PollIntervalSeconds) * time.Second)
		require.NoError(t, pollSessionBatches(t.Context(), next, settings))
	}
	require.EqualValues(t, 3, statuses.Load())
	require.EqualValues(t, 2, outputs.Load())
	usage := service.ReadSessionUsage(ctx)
	require.NotNil(t, usage)
	require.EqualValues(t, 1, usage.Requests)
	require.EqualValues(t, 19, usage.InputTokens)
	require.EqualValues(t, 3, usage.OutputTokens)
	require.EqualValues(t, 5, usage.CacheReadTokens)
	require.EqualValues(t, 2, usage.CacheWriteTokens)
	require.Zero(t, usage.Quota)
	require.Zero(t, usage.CostUSD)
}

func TestSessionBatchPollCancellationAndExpiry(t *testing.T) {
	ctx, submission := sessionBatchFixture(t, false)
	child, cancel := context.WithCancel(t.Context())
	cancel()
	ctx.Request = ctx.Request.WithContext(child)
	require.Nil(t, prechargeBatch(ctx, submission, "batch-7-expired"))
	settings := batch_settlement_setting.Get()
	next := time.Now().Add(time.Duration(settings.MaxTrackSeconds) * time.Second)
	require.ErrorIs(t, pollSessionBatches(child, next, settings), context.Canceled)
	store := model.NewSessionUsageStore()
	rows, err := store.DueBatches(t.Context(), next.Unix())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, pollSessionBatches(t.Context(), next, settings))
	totals, err := store.Read(t.Context(), rows[0].SessionKey)
	require.NoError(t, err)
	require.EqualValues(t, 1, totals.Requests)
	require.Zero(t, totals.Quota)
	require.Zero(t, totals.InputTokens)
	rows, err = store.DueBatches(t.Context(), next.Add(time.Hour).Unix())
	require.NoError(t, err)
	require.Empty(t, rows)
}
