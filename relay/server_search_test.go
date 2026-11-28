package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMistralServerSearchSettlesOnce(t *testing.T) {
	t.Run("JSON", func(t *testing.T) { testMistralServerSearch(t, false, false) })
	t.Run("early SSE", func(t *testing.T) { testMistralServerSearch(t, true, false) })
	t.Run("early SSE with usage", func(t *testing.T) { testMistralServerSearch(t, true, true) })
}

func testMistralServerSearch(t *testing.T, stream, includeUsage bool) {
	initLegacyWebsearchTest(t)
	db := setupRelayChannelDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Log{}, &model.User{}))
	oldLogDB, oldRedis := model.LOG_DB, common.RedisEnabled
	model.LOG_DB, common.RedisEnabled = db, false
	common.LogConsumeEnabled = true
	t.Cleanup(func() { model.LOG_DB, common.RedisEnabled = oldLogDB, oldRedis })
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "search-test"}).Error)
	toolRequests := make(chan string, 4)
	toolUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		toolRequests <- r.URL.Path + ":" + r.Header.Get("Authorization") + ":" + string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"results":[{"url":"https://weather.example/","title":"Forecast"}]}`)
	}))
	t.Cleanup(toolUpstream.Close)
	toolChannel := &model.Channel{Id: 52, Type: constant.ChannelTypeDeepSeek, Status: common.ChannelStatusEnabled,
		Name: "search test", BaseURL: &toolUpstream.URL, Key: "search-test-key", Group: "default", Models: constant.ToolsSearchModel}
	require.NoError(t, db.Create(toolChannel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: constant.ToolsSearchModel, ChannelId: toolChannel.Id, Enabled: true}).Error)

	chatRequests := make(chan string, 4)
	chatUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		chatRequests <- string(body)
		w.Header().Set("Content-Type", "application/json")
		if gjson.GetBytes(body, "messages.#(role==\"tool\")").Exists() {
			_, _ = io.WriteString(w, `{"id":"final-id","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":"Final forecast"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":7,"total_tokens":37}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"hidden-id","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"abc123def","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"weather tomorrow at the test site\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`)
	}))
	t.Cleanup(chatUpstream.Close)
	client := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(client)
	body := `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}],"tools":[{"type":"web_search"}],"web_search_options":{},"stream":false}`
	if stream {
		options := `"stream":true,"stream_options":{"include_usage":false}`
		if includeUsage {
			options = `"stream":true,"stream_options":{"include_usage":true}`
		}
		body = strings.Replace(body, `"stream":false`, options, 1)
	}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "mistral-test")
	common.SetContextKey(c, constant.ContextKeyUserId, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMistral)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, chatUpstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "chat-test-key")
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{ServerSearch: dto.ServerSearchFallback})
	chatRequest, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAI)
	require.NoError(t, err)
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, chatRequest, nil)
	require.NoError(t, err)
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	settlement := &recordedSettlement{}
	info.Billing = settlement

	require.Nil(t, TextHelper(c, info))
	require.Len(t, chatRequests, 2)
	first := <-chatRequests
	require.Equal(t, "false", gjson.Get(first, "stream").Raw)
	require.False(t, gjson.Get(first, "web_search_options").Exists())
	require.Equal(t, `["function","function"]`, gjson.Get(first, "tools.#.type").Raw)
	require.Equal(t, `["web_search","web_fetch"]`, gjson.Get(first, "tools.#.function.name").Raw)
	second := <-chatRequests
	require.Equal(t, "abc123def", gjson.Get(second, "messages.1.tool_calls.0.id").String())
	require.Equal(t, "tool", gjson.Get(second, "messages.2.role").String())
	require.Equal(t, "abc123def", gjson.Get(second, "messages.2.tool_call_id").String())
	require.Contains(t, gjson.Get(second, "messages.2.content").String(), "Forecast")
	require.Len(t, toolRequests, 1)
	require.Contains(t, <-toolRequests, `/v1/tools/search:Bearer search-test-key:{"query":"weather tomorrow at the test site"`)
	require.Contains(t, client.Body.String(), "Final forecast")
	require.NotContains(t, client.Body.String(), "hidden-id")
	require.NotContains(t, client.Body.String(), "tool_calls")
	if stream {
		require.Equal(t, "text/event-stream", client.Header().Get("Content-Type"))
		frames := strings.Split(strings.TrimSpace(client.Body.String()), "\n\n")
		count := 4
		if includeUsage {
			count++
		}
		require.Len(t, frames, count)
		for _, frame := range frames {
			require.True(t, strings.HasPrefix(frame, "data: "))
		}
		role := gjson.Get(strings.TrimPrefix(frames[0], "data: "), "choices.0")
		require.JSONEq(t, `{"role":"assistant"}`, role.Get("delta").Raw)
		require.Equal(t, "null", role.Get("finish_reason").Raw)
		content := gjson.Get(strings.TrimPrefix(frames[1], "data: "), "choices.0")
		require.JSONEq(t, `{"content":"Final forecast"}`, content.Get("delta").Raw)
		require.Equal(t, "null", content.Get("finish_reason").Raw)
		finish := gjson.Get(strings.TrimPrefix(frames[2], "data: "), "choices.0")
		require.JSONEq(t, `{}`, finish.Get("delta").Raw)
		require.Equal(t, "stop", finish.Get("finish_reason").String())
		if includeUsage {
			usage := gjson.Parse(strings.TrimPrefix(frames[3], "data: "))
			require.Equal(t, "[]", usage.Get("choices").Raw)
			require.Equal(t, int64(37), usage.Get("usage.total_tokens").Int())
		}
		require.Equal(t, "data: [DONE]", frames[count-1])
	}
	var logs []model.Log
	require.NoError(t, db.Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, 40, logs[0].PromptTokens)
	require.Equal(t, 10, logs[0].CompletionTokens)
	require.Equal(t, []int{5050}, settlement.settled)
	require.Equal(t, 5050, logs[0].Quota)
}
