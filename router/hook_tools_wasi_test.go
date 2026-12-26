//go:build hookjs_wasi

package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/hookjs"
	websearchrequest "github.com/186526/new-api/service/websearch/request"
	"github.com/186526/new-api/setting/ratio_setting"
	"github.com/186526/new-api/setting/user_hook"
	"github.com/186526/new-api/types"
	"github.com/stretchr/testify/require"
)

const sessionSearchHook = `
const threshold: number = 5000
request.on({family:"conversation", model:"hook-large"}).addHook(async (it,ctx) => {
  if (ctx.session && ctx.session.usage.quota >= threshold) {
    it.model = "hook-small"
    return
  }
  try {
    const answer = await ctx.tools.search({query:"hook-session"})
    ctx.state.hit = answer.results[0].title
  } catch (error) {
    if (!(error instanceof Error)) throw error
    return {action:"reject", status:403, message:"search denied"}
  }
})
response.on().addHook((it,ctx) => {
  it.body = {...it.body, hit:ctx.state.hit, snapshot:ctx.session?.usage}
})
`

func bindSessionSearchHook(t *testing.T, token model.Token) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.UserHook{}, &model.SessionUsageEvent{}, &model.SessionUsageSummary{}))
	script := model.UserHook{
		UserId: token.UserId, Name: "session search", Mode: model.UserHookModeGateway, Enabled: true, Script: sessionSearchHook,
	}
	require.NoError(t, model.CreateUserHook(&script))
	registry := hookjs.ProcessUserRegistry()
	t.Cleanup(func() {
		registry.Forget(script.Id)
		model.InvalidateUserHookCache(script.Id)
	})
	require.NoError(t, registry.Install(t.Context(), script.Id, script.Name, script.Script))
	require.NoError(t, model.DB.Model(&token).Updates(map[string]any{
		"hook_user_script_id": script.Id, "hook_user_script_enabled": true,
		"model_limits_enabled": true, "model_limits": "hook-large,hook-small," + constant.ToolsSearchModel,
	}).Error)
}

func insertHookChatChannel(t *testing.T) chan string {
	t.Helper()
	prices, count := ratio_setting.ModelPrice2JSONString(), constant.CountToken
	t.Cleanup(func() {
		constant.CountToken = count
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	})
	constant.CountToken = false
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"hook-large":0.002,"hook-small":0.001}`))
	models := make(chan string, 10)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(writer http.ResponseWriter, request *http.Request) {
		var body struct{ Model string }
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			http.Error(writer, err.Error(), http.StatusBadRequest)
			return
		}
		models <- body.Model
		writer.Header().Set("Content-Type", "application/json")
		_, err := writer.Write([]byte(`{"id":"chat","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":2,"total_tokens":13}}`))
		if err != nil {
			t.Errorf("write chat completion: %v", err)
		}
	})
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)
	channel := model.Channel{
		Name: "hook-chat", Type: constant.ChannelTypeOpenAI, Key: "fixturekey", BaseURL: &upstream.URL,
		Group: "default", Models: "hook-large,hook-small", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, channel.Insert())
	return models
}

func postHookChat(t *testing.T, engine http.Handler, key string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"model":"hook-large","messages":[{"role":"user","content":"hello"}]}`
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Session-Id", "hook-session")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func requireHookBalances(t *testing.T, token model.Token, spent int) {
	t.Helper()
	quota, err := model.GetUserQuota(token.UserId, true)
	require.NoError(t, err)
	require.Equal(t, mcpTestQuota-spent, quota)
	var stored model.Token
	require.NoError(t, model.DB.First(&stored, token.Id).Error)
	require.Equal(t, quota, stored.RemainQuota)
}

func TestHookSearchAuthorization(t *testing.T) {
	engine, _, token := setupMCPToolGateway(t)
	bindSessionSearchHook(t, token)
	upstream, calls := newMCPToolUpstream(t)
	insertMCPToolChannel(t, upstream)
	chat := insertHookChatChannel(t)
	previous := user_hook.Get()
	t.Cleanup(func() { user_hook.Publish(previous) })
	for _, test := range []struct {
		name        string
		allowSearch bool
		tool        string
	}{
		{"user policy", false, constant.ToolsSearchModel},
		{"token restrictions", true, constant.ToolsFetchModel},
	} {
		t.Run(test.name, func(t *testing.T) {
			user_hook.Publish(user_hook.Setting{Enabled: true, AllowSearch: test.allowSearch})
			require.NoError(t, model.DB.Model(&token).Update("model_limits", "hook-large,hook-small,"+test.tool).Error)
			response := postHookChat(t, engine, token.Key)
			require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), "search denied")
			require.Empty(t, calls)
			require.Empty(t, chat)
			requireHookBalances(t, token, 0)
		})
	}
}

func TestHookSearchSharesChatSession(t *testing.T) {
	engine, _, token := setupMCPToolGateway(t)
	bindSessionSearchHook(t, token)
	upstream, calls := newMCPToolUpstream(t)
	insertMCPToolChannel(t, upstream)
	chat := insertHookChatChannel(t)
	previous := user_hook.Get()
	t.Cleanup(func() { user_hook.Publish(previous) })
	user_hook.Publish(user_hook.Setting{Enabled: true, AllowSearch: true, AllowModelRewrite: true})
	_, err := websearchrequest.InvalidateWebSearchCache(t.Context(), websearchrequest.CacheSelection{Scope: "forward", Query: "hook-session"})
	require.NoError(t, err)
	for _, turn := range []struct {
		model, hit string
		snapshot   types.SessionUsage
		spent      int
	}{
		{"hook-large", "Result", types.SessionUsage{}, 6000},
		{"hook-small", "", types.SessionUsage{
			Requests: 1, Quota: 6000, CostUSD: 0.012, InputTokens: 11, OutputTokens: 2, TotalTokens: 13,
		}, 6500},
	} {
		response := postHookChat(t, engine, token.Key)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, strconv.Itoa(response.Body.Len()), response.Header().Get("Content-Length"))
		var answer struct {
			Hit      string
			Snapshot *types.SessionUsage
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
		require.Equal(t, turn.hit, answer.Hit, response.Body.String())
		require.Equal(t, &turn.snapshot, answer.Snapshot)
		require.Len(t, chat, 1)
		require.Equal(t, turn.model, <-chat)
		requireHookBalances(t, token, turn.spent)
	}
	require.Len(t, calls, 1)
	search := <-calls
	require.Equal(t, "/v1/tools/search", search.path)
	require.JSONEq(t, `{"query":"hook-session"}`, search.body)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
	require.Len(t, logs, 3)
	require.Equal(t, constant.ToolsSearchModel, logs[0].ModelName)
	require.Equal(t, 5000, logs[0].Quota)
	require.NotEqual(t, logs[0].RequestId, logs[1].RequestId)
}

func TestHookSearchSurvivesChannelRetry(t *testing.T) {
	engine, _, token := setupMCPToolGateway(t)
	bindSessionSearchHook(t, token)
	upstream, calls := newMCPToolUpstream(t)
	insertMCPToolChannel(t, upstream)
	chat := insertHookChatChannel(t)
	previous, retries := user_hook.Get(), common.RetryTimes
	t.Cleanup(func() {
		user_hook.Publish(previous)
		common.RetryTimes = retries
	})
	common.RetryTimes = 1
	user_hook.Publish(user_hook.Setting{Enabled: true, AllowSearch: true})
	_, err := websearchrequest.InvalidateWebSearchCache(t.Context(), websearchrequest.CacheSelection{Scope: "forward", Query: "hook-session"})
	require.NoError(t, err)
	var attempts atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"type":"server_error","message":"retry"}}`))
	}))
	t.Cleanup(first.Close)
	channel := model.Channel{
		Name: "first", Type: constant.ChannelTypeOpenAI, Key: "fixturekey", BaseURL: &first.URL,
		Group: "default", Models: "hook-large", Status: common.ChannelStatusEnabled, Priority: new(int64(10)),
	}
	require.NoError(t, channel.Insert())
	response := postHookChat(t, engine, token.Key)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.EqualValues(t, 1, attempts.Load())
	require.Len(t, chat, 1)
	require.Len(t, calls, 1)
	requireHookBalances(t, token, 6000)
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ? AND model_name = ?", model.LogTypeConsume, constant.ToolsSearchModel).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
