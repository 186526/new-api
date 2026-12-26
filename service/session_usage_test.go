package service

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service/batchsettle"
	"github.com/QuantumNous/new-api/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func setupSessionUsage(t testing.TB) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.SessionUsageSummary{}, &model.SessionUsageEvent{}))
	t.Cleanup(func() {
		require.NoError(t, model.DB.Exec("DELETE FROM session_usage_events").Error)
		require.NoError(t, model.DB.Exec("DELETE FROM session_usage_summaries").Error)
	})
}

func usageRequest(path, session, body string) *gin.Context {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", path, strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Request.Header.Set("X-Session-Id", session)
	ctx.Set("id", 7431)
	ctx.Set("token_id", 27)
	ctx.Set("group", "original")
	ctx.Set(common.RequestIdKey, common.NewRequestId())
	return ctx
}

func TestSessionUsageIsolationAndSnapshot(t *testing.T) {
	setupSessionUsage(t)
	const body = `{"metadata":{"session_id":"same"},"messages":[]}`
	ctx := usageRequest("/v1/messages", "", body)
	defer common.CleanupBodyStorage(ctx)
	CaptureSessionPrincipal(ctx)
	ctx.Set("group", "rerouted")
	CaptureSessionUsage(ctx)
	raw, err := io.ReadAll(ctx.Request.Body)
	require.NoError(t, err)
	require.Equal(t, body, string(raw))
	first := ReadSessionUsage(ctx)
	require.Equal(t, &types.SessionUsage{}, first)
	first.Requests = 999
	info := &relaycommon.RelayInfo{SessionTokens: sessionTokens(13, 2, 5, 1)}
	require.NoError(t, SettleBilling(ctx, info, 0))
	require.NoError(t, SettleBilling(ctx, info, 0))
	require.Equal(t, &types.SessionUsage{}, ReadSessionUsage(ctx))
	next := usageRequest("/v1/chat/completions", "same", "")
	require.Equal(t, &types.SessionUsage{
		Requests: 1, InputTokens: 13, OutputTokens: 2, TotalTokens: 15, CacheReadTokens: 5, CacheWriteTokens: 1,
	}, ReadSessionUsage(next))
	for key, other := range map[string]any{"id": 7432, "token_id": 28, "group": "rerouted"} {
		otherRequest := usageRequest("/v1/responses", "same", "")
		otherRequest.Set(key, other)
		require.Equal(t, &types.SessionUsage{}, ReadSessionUsage(otherRequest))
	}
	playground := usageRequest("/pg/chat/completions", "same", "")
	playground.Set("token_id", 0)
	require.Equal(t, &types.SessionUsage{}, ReadSessionUsage(playground))
	require.Nil(t, ReadSessionUsage(usageRequest("/v1/responses", "", "")))
	cancelled := usageRequest("/v1/responses", "same", "")
	request, cancel := context.WithCancel(t.Context())
	cancel()
	cancelled.Request = cancelled.Request.WithContext(request)
	require.Nil(t, ReadSessionUsage(cancelled))
}

func TestSessionUsageClientDisconnectAndChildCalls(t *testing.T) {
	setupSessionUsage(t)
	truncate(t)
	seedUser(t, 7431, 1000)
	ctx := usageRequest("/v1/messages", "shared", "")
	CaptureSessionUsage(ctx)
	info := budgetRelayInfo()
	info.RequestId = ctx.GetString(common.RequestIdKey)
	require.Nil(t, PreConsumeBilling(ctx, 40, info))
	probe := func() *types.SessionUsage { return ReadSessionUsage(usageRequest("/v1/embeddings", "shared", "")) }
	require.Equal(t, &types.SessionUsage{}, probe())
	for range 2 {
		child := ctx.Copy()
		BeginGatewayBudgetChild(child)
		tool := budgetRelayInfo()
		tool.RequestId = child.GetString(common.RequestIdKey)
		require.Nil(t, PreConsumeBilling(child, 10, tool))
		tool.SessionTokens = sessionTokens(3, 4, 0, 0)
		require.NoError(t, SettleBilling(child, tool, 5))
		require.NoError(t, tool.Billing.Settle(5))
	}
	require.EqualValues(t, 10, probe().Quota)
	require.EqualValues(t, 1, probe().Requests)
	request, cancel := context.WithCancel(t.Context())
	cancel()
	ctx.Request = ctx.Request.WithContext(request)
	info.ClientCanceledUpstream = true
	require.NoError(t, info.Billing.Settle(info.Billing.GetPreConsumedQuota()))
	require.NoError(t, info.Billing.Settle(40))
	require.Equal(t, &types.SessionUsage{
		Requests: 1, Quota: 50, CostUSD: 50 / common.QuotaPerUnit,
		InputTokens: 6, OutputTokens: 8, TotalTokens: 14,
	}, probe())
	require.Equal(t, 950, getUserQuota(t, 7431))
}

func TestSessionUsageCacheSemantics(t *testing.T) {
	charge := textCharge{summary: textQuotaSummary{
		PromptTokens: 19, CompletionTokens: 2, CacheTokens: 7, CacheCreationTokens: 5,
		CacheCreationTokens5m: 3, CacheCreationTokens1h: 2,
	}}
	info := &relaycommon.RelayInfo{}
	openai := sessionTextTokens(info, charge)
	charge.summary.IsClaudeUsageSemantic = true
	charge.summary.PromptTokens = 7
	anthropic := sessionTextTokens(info, charge)
	require.Equal(t, openai, anthropic)
	require.EqualValues(t, 19, openai.InputTokens)
	require.EqualValues(t, 7, openai.CacheReadTokens)
	require.EqualValues(t, 5, openai.CacheWriteTokens)
}

func TestSessionUsageObservationKeepsAuthenticatedGroup(t *testing.T) {
	setupSessionUsage(t)
	gatewayObservationFixture(t)
	ctx := usageRequest("/v1/messages", "same", `{"model":"demo"}`)
	defer common.CleanupBodyStorage(ctx)
	CaptureSessionPrincipal(ctx)
	ctx.Set("group", "rerouted")
	finish := BeginGatewayObservation(ctx, false)
	defer finish()
	CaptureSessionUsage(ctx)
	require.NoError(t, SettleBilling(ctx, &relaycommon.RelayInfo{}, 0))
	next := usageRequest("/v1/responses", "same", "")
	require.EqualValues(t, 1, ReadSessionUsage(next).Requests)
}

func TestSessionUsageLargeBodyAndPlayground(t *testing.T) {
	setupSessionUsage(t)
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 1, MaxSizeMB: 64, Path: t.TempDir()})
	payload := `{"images":["` + strings.Repeat("a", fingerprintLimit+100) + `"],"metadata":{"session_id":"large"}}`
	ctx := usageRequest("/pg/messages", "", payload)
	ctx.Set("token_id", 0)
	ctx.Request.ContentLength = -1
	defer common.CleanupBodyStorage(ctx)
	CaptureSessionUsage(ctx)
	body, err := common.GetBodyStorage(ctx)
	require.NoError(t, err)
	require.True(t, body.IsDisk())
	written, err := io.Copy(io.Discard, ctx.Request.Body)
	require.NoError(t, err)
	require.EqualValues(t, len(payload), written)
	info := &relaycommon.RelayInfo{IsPlayground: true, SessionTokens: sessionTokens(4, 6, 0, 0)}
	require.NoError(t, SettleBilling(ctx, info, 0))
	next := usageRequest("/pg/chat/completions", "large", "")
	next.Set("token_id", 0)
	require.EqualValues(t, 10, ReadSessionUsage(next).TotalTokens)
	other := usageRequest("/pg/messages", "large", "")
	other.Set("token_id", 0)
	other.Set("group", "other")
	require.Equal(t, &types.SessionUsage{}, ReadSessionUsage(other))
	require.Equal(t, &types.SessionUsage{}, ReadSessionUsage(usageRequest("/v1/messages", "large", "")))
}

func TestSessionUsageTaskAdjustmentAndRefund(t *testing.T) {
	setupSessionUsage(t)
	truncate(t)
	seedUser(t, 7431, 1000)
	seedChannel(t, 3)
	ctx := usageRequest("/v1/videos", "task", "")
	info := budgetRelayInfo()
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, SettleSubmittedTask(ctx, info, 100, false))
	task := makeTask(7431, 3, 100, 0, BillingSourceWallet, 0)
	task.PrivateData.Session = info.SessionAttribution
	require.NoError(t, model.DB.Create(task).Error)
	var loaded model.Task
	require.NoError(t, model.DB.First(&loaded, task.ID).Error)
	RecalculateTaskQuota(t.Context(), &loaded, 120, common.NewMessage("usage"))
	probe := func() *types.SessionUsage { return ReadSessionUsage(usageRequest("/v1/chat/completions", "task", "")) }
	require.EqualValues(t, 120, probe().Quota)
	result := &relaycommon.TaskInfo{TotalTokens: 83, CompletionTokens: 25}
	RecordTerminalSessionUsage(&loaded, result)
	RecordTerminalSessionUsage(&loaded, result)
	require.True(t, RefundTaskQuota(t.Context(), &loaded, "refund"))
	require.Equal(t, &types.SessionUsage{
		Requests: 1, InputTokens: 58, OutputTokens: 25, TotalTokens: 83,
	}, probe())
	require.Equal(t, 1000, getUserQuota(t, 7431))
}

func TestSessionUsageBatchAndTransferredTask(t *testing.T) {
	setupSessionUsage(t)
	batch := &relaycommon.RelayInfo{}
	BindSessionUsage(usageRequest("/v1/batches", "batch", ""), batch)
	record := batchsettle.Record{Session: batch.SessionAttribution}
	result := batchsettle.SettlementResult{
		Charged: 20, PromptTokens: 6, CompletionTokens: 3,
		CacheReadTokens: 2, CacheWriteTokens: 1,
	}
	RecordBatchSessionUsage(record, result)
	RecordBatchSessionUsage(record, result)
	info := &relaycommon.RelayInfo{}
	BindSessionUsage(usageRequest("/v1/videos", "batch", ""), info)
	task := makeTask(7431, 3, 15, 0, BillingSourceWallet, 0)
	task.PrivateData.Session = info.SessionAttribution
	task.PrivateData.WalletDebit = &model.SQLQuotaDebit{}
	task.Status = model.TaskStatusSuccess
	RecordTerminalSessionUsage(task, &relaycommon.TaskInfo{TotalTokens: 55, UsageFacts: map[string]any{"upstreamUnits": 55}})
	require.Equal(t, &types.SessionUsage{
		Requests: 2, Quota: 35, CostUSD: 35 / common.QuotaPerUnit,
		InputTokens: 6, OutputTokens: 3, TotalTokens: 9, CacheReadTokens: 2, CacheWriteTokens: 1,
	}, ReadSessionUsage(usageRequest("/v1/messages", "batch", "")))
}

func TestSessionUsagePendingReceipts(t *testing.T) {
	setupSessionUsage(t)
	ctx := usageRequest("/v1/messages", "recover", "")
	key := sessionIdentity(ctx).Key
	receipt := pendingReceipt{rootID: "recovered_request", event: model.SessionUsageEvent{
		SessionKey: key, OperationID: "recovered", SessionCounters: model.SessionCounters{Quota: 7, InputTokens: 8},
	}}
	require.True(t, delayedUsage.keep(receipt))
	require.True(t, delayedUsage.keep(receipt))
	require.Error(t, delayedUsage.flush(t.Context(), model.SessionUsageStore{}, key))
	require.Equal(t, &types.SessionUsage{Requests: 1, Quota: 7, InputTokens: 8, TotalTokens: 8}, ReadSessionUsage(ctx))
	require.NoError(t, delayedUsage.flush(t.Context(), model.SessionUsageStore{}, key))
}

func BenchmarkSessionUsage(b *testing.B) {
	benchmarkSessionUsage(b, true, false)
}

func BenchmarkSessionUsageWrite(b *testing.B) {
	benchmarkSessionUsage(b, false, false)
}

func BenchmarkConcurrentSessionUsage(b *testing.B) {
	benchmarkSessionUsage(b, true, true)
}

func BenchmarkConcurrentSessionUsageWrite(b *testing.B) {
	benchmarkSessionUsage(b, false, true)
}

func benchmarkSessionUsage(b *testing.B, snapshot, concurrent bool) {
	setupSessionUsage(b)
	database, err := model.DB.DB()
	require.NoError(b, err)
	previousClient, previousEnabled := common.RDB, common.RedisEnabled
	defer func() { common.RDB, common.RedisEnabled = previousClient, previousEnabled }()
	server := miniredis.RunT(b)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer client.Close()
	for _, mode := range []string{"SQL", "SQLWithRedisEnabled"} {
		b.Run(mode, func(b *testing.B) {
			common.RDB, common.RedisEnabled = nil, false
			if mode == "SQLWithRedisEnabled" {
				common.RDB, common.RedisEnabled = client, true
			}
			session := common.NewRequestId()
			settle := func() {
				ctx := usageRequest("/v1/responses", session, "")
				if snapshot && ReadSessionUsage(ctx) == nil {
					b.Error("missing session")
					return
				}
				info := &relaycommon.RelayInfo{SessionTokens: sessionTokens(50, 10, 0, 0)}
				if err := SettleBilling(ctx, info, 0); err != nil {
					b.Error(err)
				}
			}
			before := database.Stats()
			b.ReportAllocs()
			b.ResetTimer()
			if concurrent {
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						settle()
					}
				})
			} else {
				for range b.N {
					settle()
				}
			}
			b.StopTimer()
			after := database.Stats()
			b.ReportMetric(float64(after.WaitDuration-before.WaitDuration)/float64(b.N), "db-wait-ns/op")
			b.ReportMetric(float64(after.WaitCount-before.WaitCount)/float64(b.N), "db-waits/op")
			result := ReadSessionUsage(usageRequest("/v1/messages", session, ""))
			require.NotNil(b, result)
			require.EqualValues(b, b.N, result.Requests)
			require.EqualValues(b, b.N*60, result.TotalTokens)
		})
	}
}

func TestSessionUsageKlingCredits(t *testing.T) {
	setupSessionUsage(t)
	info := &relaycommon.RelayInfo{}
	BindSessionUsage(usageRequest("/v1/videos", "kling", ""), info)
	task := makeTask(7431, 3, 15, 0, BillingSourceWallet, 0)
	task.PrivateData.Session = info.SessionAttribution
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{TaskPlugin: &model.TaskPluginSnapshot{Key: "kling"}}
	result := &relaycommon.TaskInfo{TotalTokens: 4, CompletionTokens: 4, UsageFacts: map[string]any{"units": 3.5}}
	RecordTerminalSessionUsage(task, result)
	probe := func() *types.SessionUsage { return ReadSessionUsage(usageRequest("/v1/messages", "kling", "")) }
	require.Zero(t, probe().TotalTokens)
	task.PrivateData.Execution.TaskPlugin.Key = "other"
	RecordTerminalSessionUsage(task, result)
	require.EqualValues(t, 4, probe().TotalTokens)
}
