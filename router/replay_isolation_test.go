package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/186526/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func replayTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	binary, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server is required for the two-instance isolation test")
	}
	directory := t.TempDir()
	socket := filepath.Join(directory, "db.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	command := exec.CommandContext(ctx, binary, "--port", "0", "--unixsocket", socket, "--unixsocketperm", "700",
		"--dir", directory, "--save", "", "--appendonly", "no", "--maxmemory", "64mb", "--maxmemory-policy", "noeviction")
	command.Dir = directory
	require.NoError(t, command.Start())
	t.Cleanup(func() {
		require.NoError(t, command.Process.Signal(os.Interrupt))
		require.NoError(t, command.Wait())
	})
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: socket, MaxRetries: -1})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	require.Eventually(t, func() bool { return client.Ping(ctx).Err() == nil }, 5*time.Second, 20*time.Millisecond)
	return client
}

func replayDatabases(t *testing.T) *redis.Client {
	t.Helper()
	primary, archive := replayTestRedis(t), replayTestRedis(t)
	priorRedis, enabled, secret, priorPolicy := common.RDB, common.RedisEnabled, common.CryptoSecret, gatewaypolicy.Get()
	common.RDB, common.RedisEnabled, common.CryptoSecret = primary, true, t.Name()
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled, common.CryptoSecret = priorRedis, enabled, secret
		gatewaypolicy.Publish(priorPolicy)
	})
	t.Setenv("REPLAY_REDIS_CONN_STRING", "unix://"+archive.Options().Addr)
	t.Setenv("REPLAY_SNAPSHOT_MAX_COUNT", "4096")
	t.Setenv("REPLAY_SNAPSHOT_MAX_BYTES", "33554432")
	t.Setenv("REPLAY_REDIS_LEGACY_READ_UNTIL", "")
	t.Cleanup(replay.StartStorage())
	require.True(t, replay.StorageAvailable())
	require.Equal(t, archive.Options().Addr, replay.StorageClient().Options().Addr)
	policy := gatewaypolicy.Defaults()
	policy.SamplePercent = 100
	gatewaypolicy.Publish(policy)
	return archive
}

func replayStatusRouter(t *testing.T) *gin.Engine {
	t.Helper()
	enabled, amount, duration := common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
	common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = true, 1, 60
	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = enabled, amount, duration
	})
	api := gin.New()
	SetApiRouter(api)
	return api
}

func replayStatus(t *testing.T, api http.Handler, want int) {
	t.Helper()
	recorder := httptest.NewRecorder()
	api.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/status", nil))
	require.Equal(t, want, recorder.Code)
	if want != http.StatusTooManyRequests {
		success := gjson.GetBytes(recorder.Body.Bytes(), "success")
		require.True(t, success.Exists())
		require.Equal(t, want == http.StatusOK, success.Bool())
	}
	if want != http.StatusOK {
		require.NotEmpty(t, recorder.Header().Get("Retry-After"))
	}
}

func replayLogDB(t *testing.T) {
	t.Helper()
	original := model.LOG_DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	connection, err := db.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(1)
	t.Cleanup(func() {
		model.LOG_DB = original
		require.NoError(t, connection.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	model.LOG_DB = db
}

func replayChat(t *testing.T, engine http.Handler, key string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"model":"replay-test","messages":[{"role":"user","content":"hello"}]}`
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func replayBalances(t *testing.T, token model.Token, want int) {
	t.Helper()
	_, finished := model.WaitDetachedQuotaWork(3 * time.Second)
	require.True(t, finished)
	for _, database := range []bool{true, false} {
		wallet, err := model.GetUserQuota(token.UserId, database)
		require.NoError(t, err)
		require.Equal(t, want, wallet)
		stored, err := model.GetTokenByKey(token.Key, database)
		require.NoError(t, err)
		require.Equal(t, want, stored.RemainQuota)
	}
}

func replayUpstream(t *testing.T, token model.Token) *atomic.Int32 {
	t.Helper()
	prices, count, unit := ratio_setting.ModelPrice2JSONString(), constant.CountToken, common.QuotaPerUnit
	t.Cleanup(func() {
		constant.CountToken, common.QuotaPerUnit = count, unit
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	})
	constant.CountToken, common.QuotaPerUnit = false, 500000
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"replay-test":0.002}`))
	calls := new(atomic.Int32)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(writer http.ResponseWriter, request *http.Request) {
		number := calls.Add(1)
		precharged := mcpTestQuota - int(number)*1000
		wallet, err := model.GetUserQuota(token.UserId, true)
		if err != nil || wallet != precharged {
			t.Errorf("wallet after precharge = %d, want %d, error %v", wallet, precharged, err)
		}
		var stored model.Token
		if err := model.DB.First(&stored, token.Id).Error; err != nil || stored.RemainQuota != precharged {
			t.Errorf("token after precharge = %d, want %d, error %v", stored.RemainQuota, precharged, err)
		}
		writer.Header().Set("Content-Type", "application/json")
		if number == 3 {
			writer.WriteHeader(http.StatusBadRequest)
			_, err = writer.Write([]byte(`{"error":{"message":"refused","type":"invalid_request_error"}}`))
		} else {
			_, err = writer.Write([]byte(`{"id":"chat","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":2,"total_tokens":13}}`))
		}
		if err != nil {
			t.Errorf("upstream write: %v", err)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	channel := model.Channel{Name: "replay", Type: constant.ChannelTypeOpenAI, Key: "fixture", BaseURL: &server.URL, Group: "default", Models: "replay-test", Status: common.ChannelStatusEnabled}
	require.NoError(t, channel.Insert())
	return calls
}

func TestReplayArchiveOOMPreservesRelay(t *testing.T) {
	engine, _, token := setupMCPToolGateway(t)
	replayLogDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}))
	archive := replayDatabases(t)
	statusAPI := replayStatusRouter(t)
	calls := replayUpstream(t, token)
	ctx := t.Context()
	var saved string
	for number := 1; number <= 2; number++ {
		if number == 2 {
			require.NoError(t, archive.ConfigSet(ctx, "maxmemory", "1").Err())
			replayStatus(t, statusAPI, http.StatusOK)
			replayStatus(t, statusAPI, http.StatusTooManyRequests)
			require.Equal(t, http.StatusUnauthorized, replayChat(t, engine, "").Code)
			require.EqualValues(t, 1, calls.Load())
		}
		result := replayChat(t, engine, token.Key)
		require.Equal(t, http.StatusOK, result.Code, result.Body.String())
		require.Equal(t, "ok", gjson.GetBytes(result.Body.Bytes(), "choices.0.message.content").String())
		require.EqualValues(t, number, calls.Load())
		replayBalances(t, token, mcpTestQuota-number*1000)
		var logs []model.Log
		require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
		require.Len(t, logs, number)
		latest := logs[number-1]
		require.Equal(t, 1000, latest.Quota)
		link := gjson.Get(latest.Other, "admin_info.replay_id")
		require.Equal(t, number == 1, link.Exists())
		if number == 1 {
			saved = link.String()
		}
		snapshot, err := replay.Load(ctx, saved)
		require.NoError(t, err)
		require.Equal(t, "replay-test", snapshot.Model)
	}
	refused := replayChat(t, engine, token.Key)
	require.Equal(t, http.StatusBadRequest, refused.Code, refused.Body.String())
	require.EqualValues(t, 3, calls.Load())
	replayBalances(t, token, mcpTestQuota-2000)
	primaryStats, err := common.RDB.Info(ctx, "errorstats").Result()
	require.NoError(t, err)
	require.NotContains(t, primaryStats, "errorstat_OOM")
	require.Contains(t, archive.Info(ctx, "errorstats").Val(), "errorstat_OOM")
	require.NoError(t, common.RDB.ConfigSet(ctx, "maxmemory", "1").Err())
	replayStatus(t, statusAPI, http.StatusServiceUnavailable)
	require.Contains(t, common.RDB.Info(ctx, "errorstats").Val(), "errorstat_OOM")
}
