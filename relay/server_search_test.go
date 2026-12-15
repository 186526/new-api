package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

// The two middle layers never drive one request: a request the Messages loop
// already owns is not taken up by the Chat loop as well.
func TestServerSearchDeclinesARequestTheClaudeLoopOwns(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	request := &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "user", Content: "Weather?"}},
		WebSearchOptions: &dto.WebSearchOptions{}}
	info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeMistral}}

	require.True(t, shouldUseServerSearch(c, info, request), "the hosted tool on a channel without it is served here")

	c.Set(ginKeyServerSearchOwner, true)
	require.False(t, shouldUseServerSearch(c, info, request), "the Messages loop already owns this request")

	c.Set(ginKeyServerSearchOwner, false)
	require.True(t, shouldUseServerSearch(c, info, request), "the key is the only reason it declined")
}

func TestMistralServerSearchSettlesOnce(t *testing.T) {
	t.Run("JSON", func(t *testing.T) { testMistralServerSearch(t, false, false) })
	t.Run("early SSE", func(t *testing.T) { testMistralServerSearch(t, true, false) })
	t.Run("early SSE with usage", func(t *testing.T) { testMistralServerSearch(t, true, true) })
}

func TestMistralServerSearchTerminalToolCall(t *testing.T) {
	fixture := newServerSearchFixture(t, func(round int) string {
		return serverSearchToolReply(t, round, 1, true)
	})
	client, info, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}],"stream":true}`)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	require.Empty(t, client.Body.String())
	require.Len(t, fixture.chatRequests, 3)
	require.Len(t, fixture.toolRequests, 2)
	require.Len(t, info.Billing.(*recordedSettlement).settled, 0)
	for round := 0; round < 3; round++ {
		body := <-fixture.chatRequests
		require.False(t, gjson.Get(body, "stream").Bool())
		require.Equal(t, round < 2, gjson.Get(body, "tools").Exists())
	}
}

func TestMistralServerSearchTerminalPricingFailure(t *testing.T) {
	fixture := newServerSearchFixture(t, func(round int) string {
		if round < 2 {
			return serverSearchToolReply(t, round, 1, true)
		}
		return `{"choices":[{"index":0,"message":{"role":"assistant","content":"do not send"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":7,"total_tokens":37}}`
	})
	fixture.configure = func(info *relaycommon.RelayInfo) {
		expression := `p > 20 ? 1 % int(p - 30) : p`
		info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expression, ExprHash: billingexpr.ExprHashString(expression), GroupRatio: 1}
	}
	client, info, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}],"stream":true}`)
	require.NotNil(t, apiErr)
	require.Equal(t, types.ErrorCodeModelPriceError, apiErr.GetErrorCode())
	require.Empty(t, client.Body.String())
	require.Len(t, fixture.chatRequests, 3)
	require.Len(t, fixture.toolRequests, 2)
	require.Empty(t, info.Billing.(*recordedSettlement).settled)
}

func TestMistralServerSearchPreservesClientTools(t *testing.T) {
	for _, test := range []struct{ name, fields string }{
		{"client function", `,"tools":[{"type":"function","function":{"name":"lookup_account"}}]`},
		{"same name", `,"tools":[{"type":"function","function":{"name":"web_search"}}]`},
		{"multiple choices", `,"n":2`},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newServerSearchFixture(t, func(int) string {
				return `{"choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"client000","type":"function","function":{"name":"lookup_account","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`
			})
			body := `{"model":"mistral-test","messages":[{"role":"user","content":"Lookup?"}],"enable_search":true,"search_options":{"mode":"lite"}` + test.fields + `}`
			client, _, apiErr := fixture.run(t, body)
			require.Nil(t, apiErr)
			require.Len(t, fixture.chatRequests, 1)
			require.Empty(t, fixture.toolRequests)
			outbound := <-fixture.chatRequests
			for _, field := range []string{"tools", "n", "enable_search", "search_options"} {
				require.Equal(t, gjson.Get(body, field).Raw, gjson.Get(outbound, field).Raw)
			}
			require.Equal(t, "lookup_account", gjson.Get(client.Body.String(), "choices.0.message.tool_calls.0.function.name").String())
		})
	}
}

func TestMistralServerSearchLegacyToolArrays(t *testing.T) {
	for _, test := range []struct {
		name, fields string
		inject       bool
	}{
		{"empty functions", `,"functions":[],"messages":[{"role":"user","content":"Forecast?"}]`, true},
		{"null functions", `,"functions":null,"messages":[{"role":"user","content":"Forecast?"}]`, true},
		{"null message tools", `,"messages":[{"role":"system","tools":null},{"role":"user","content":"Forecast?"}]`, true},
		{"empty message tools", `,"messages":[{"role":"system","tools":[]},{"role":"user","content":"Forecast?"}]`, true},
		{"client functions", `,"functions":[{"name":"x"}],"messages":[{"role":"user","content":"Forecast?"}]`, false},
		{"function with empty definition", `,"functions":[{}],"messages":[{"role":"user","content":"Forecast?"}]`, false},
		{"client message tools", `,"messages":[{"role":"system","tools":[{"type":"function","function":{"name":"x"}}]},{"role":"user","content":"Forecast?"}]`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newServerSearchFixture(t, serverSearchFinalReply)
			fixture.searchMode = dto.ServerSearchAlways
			_, _, apiErr := fixture.run(t, `{"model":"mistral-test"`+test.fields+`}`)
			require.Nil(t, apiErr)
			require.Len(t, fixture.chatRequests, 1)
			outbound := <-fixture.chatRequests
			if test.inject {
				checkInjectedSearchTools(t, outbound)
				return
			}
			require.False(t, gjson.Get(outbound, "tools").Exists())
		})
	}
}

func TestMistralServerSearchHostedToolVersions(t *testing.T) {
	for _, kind := range []string{"web_search_2025_08_26", "web_search_20260209", "web_search_20260318"} {
		t.Run(kind, func(t *testing.T) {
			for _, mode := range []string{dto.ServerSearchFallback, ""} {
				fixture := newServerSearchFixture(t, serverSearchFinalReply)
				fixture.searchMode = mode
				body := fmt.Sprintf(`{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}],"tools":[{"type":%q}]}`, kind)
				_, _, apiErr := fixture.run(t, body)
				require.Nil(t, apiErr)
				require.Len(t, fixture.chatRequests, 1)
				checkInjectedSearchTools(t, <-fixture.chatRequests)
			}
		})
	}
}

func TestMistralServerSearchOverridesStream(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	fixture := newServerSearchFixture(t, func(round int) string {
		if round == 0 {
			return serverSearchToolReply(t, round, 1, true)
		}
		return serverSearchFinalReply(round)
	})
	fixture.paramOverride = map[string]any{"stream": true}
	client, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}],"stream":false}`)
	require.Len(t, fixture.chatRequests, 2, "relay error: %v", apiErr)
	for range 2 {
		require.Equal(t, "false", gjson.Get(<-fixture.chatRequests, "stream").Raw)
	}
	require.Nil(t, apiErr)
	require.Len(t, fixture.toolRequests, 1)
	require.Equal(t, http.StatusOK, client.Code)
	require.Contains(t, client.Header().Get("Content-Type"), "application/json")
	require.Equal(t, "Final forecast", gjson.Get(client.Body.String(), "choices.0.message.content").String())
}

func TestServerSearchGeminiNativeRequest(t *testing.T) {
	fixture := newServerSearchFixture(t, func(int) string {
		return `{"candidates":[{"content":{"role":"model","parts":[{"text":"Final forecast"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":7,"totalTokenCount":37}}`
	})
	fixture.channelType = constant.ChannelTypeGemini
	fixture.searchMode = dto.ServerSearchAlways
	client, _, apiErr := fixture.run(t, `{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"Forecast?"}],"stream":true,"stream_options":{"include_usage":false}}`)
	require.Len(t, fixture.chatRequests, 1, "relay error: %v", apiErr)
	require.Equal(t, "/v1beta/models/gemini-2.5-flash:generateContent", <-fixture.chatPaths)
	outbound := gjson.Parse(<-fixture.chatRequests)
	require.Equal(t, "Forecast?", outbound.Get("contents.0.parts.0.text").String())
	require.Equal(t, `["web_search","web_fetch"]`, outbound.Get("tools.0.functionDeclarations.#.name").Raw)
	require.False(t, outbound.Get("stream").Exists(), "unexpected stream field in Gemini native request: %s", outbound.Get("stream").Raw)
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)
	checkSearchSSE(t, client, false)
}

func serverSearchFinalReply(int) string {
	return `{"id":"final-id","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":"Final forecast"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":7,"total_tokens":37}}`
}

func checkInjectedSearchTools(t *testing.T, outbound string) {
	t.Helper()
	require.Equal(t, `["function","function"]`, gjson.Get(outbound, "tools.#.type").Raw)
	require.Equal(t, `["web_search","web_fetch"]`, gjson.Get(outbound, "tools.#.function.name").Raw)
}

func TestMistralServerSearchLimitsAndEstimates(t *testing.T) {
	oldCount := constant.CountToken
	constant.CountToken = true
	t.Cleanup(func() { constant.CountToken = oldCount })
	fixture := newServerSearchFixture(t, func(round int) string {
		switch round {
		case 0:
			return serverSearchToolReply(t, round, 8, false)
		case 1:
			return serverSearchToolReply(t, round, 3, false)
		}
		return `{"id":"final-id","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":"Final forecast"},"finish_reason":"stop"}]}`
	})
	fixture.configure = func(info *relaycommon.RelayInfo) { info.SetEstimatePromptTokens(1) }
	client, info, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}],"stream":true,"stream_options":{"include_usage":false},"web_search_options":{},"enable_search":true,"search_options":{"mode":"lite"}}`)
	require.Nil(t, apiErr)
	checkSearchSSE(t, client, false)
	require.Equal(t, 1, info.GetEstimatePromptTokens())
	require.Len(t, fixture.chatRequests, 3)
	require.Len(t, fixture.toolRequests, 6)
	for index := 0; index < 6; index++ {
		round, query := 0, index
		if index >= 4 {
			round, query = 1, index-4
		}
		require.Contains(t, <-fixture.toolRequests, fmt.Sprintf(`weather round %d query %d`, round, query))
	}
	require.Equal(t, http.StatusOK, client.Code)
	// The conversation is what accumulates: every round carries the previous
	// round's messages unchanged and appends that round's assistant tool calls
	// plus one result per call, in call order. The tools member is sized by the
	// gateway's own tool description and is dropped at the call cap, so the whole
	// request body can shrink between rounds while the conversation still grows.
	var carried []string
	for round, denied := range [][]string{nil, {"r0000t004", "r0000t005", "r0000t006", "r0000t007"}, {"r0000t004", "r0000t005", "r0000t006", "r0000t007", "r0001t002"}} {
		outbound := <-fixture.chatRequests
		messages := gjson.Get(outbound, "messages").Array()
		raw := make([]string, len(messages))
		for index, message := range messages {
			raw[index] = message.Raw
		}
		if round > 0 {
			require.Greater(t, len(messages), len(carried), "round %d: the earlier turns were not carried over", round+1)
			require.Equal(t, carried, raw[:len(carried)], "round %d: the earlier turns were not carried over unchanged", round+1)
			appended := messages[len(carried):]
			require.Equal(t, "assistant", appended[0].Get("role").String(), "round %d: the carried conversation does not end with the assistant's call", round+1)
			calls := appended[0].Get("tool_calls").Array()
			require.NotEmpty(t, calls, "round %d: the assistant's tool calls were not carried over", round+1)
			require.Len(t, appended, 1+len(calls), "round %d: the carried conversation does not hold one result per call", round+1)
			for index, call := range calls {
				result := appended[1+index]
				require.Equal(t, "tool", result.Get("role").String(), "round %d: message %d of the carried conversation", round+1, len(carried)+1+index)
				require.Equal(t, call.Get("id").String(), result.Get("tool_call_id").String(), "round %d: result %d does not answer its own call", round+1, index)
			}
		}
		carried = raw
		var deniedIDs []string
		for _, message := range messages {
			if message.Get("role").String() == "tool" && message.Get("content").String() == `{"error":"server tool call limit reached"}` {
				deniedIDs = append(deniedIDs, message.Get("tool_call_id").String())
			}
		}
		require.Equal(t, denied, deniedIDs)
		require.Equal(t, round < 2, gjson.Get(outbound, "tools").Exists())
		for _, field := range []string{"web_search_options", "enable_search", "search_options"} {
			require.False(t, gjson.Get(outbound, field).Exists(), "round %d: %s", round+1, field)
		}
	}
	var log model.Log
	require.NoError(t, fixture.db.First(&log).Error)
	charges := gjson.Get(log.Other, "server_search_rounds.#.quota").Array()
	require.Len(t, charges, 3)
	// The estimate is pinned to one token, so a charge above thirty is the real
	// prompt of that round: every round is billed, not only the last.
	for round, charge := range charges {
		require.Greater(t, charge.Int(), int64(30), "round %d was not charged", round+1)
	}
	// Eight tool results ride into the second round, so it is billed well above
	// the first. The third round is billed less than the second because the call
	// cap drops the tools member, whose description is billed as prompt, so the
	// growth of the conversation is asserted on the messages above and on the
	// prompt total below instead of on strict round-to-round growth here.
	require.Greater(t, charges[1].Int(), charges[0].Int()+50)
	require.Greater(t, log.PromptTokens, 250)
}

func TestServerSearchEstimatesConvertedResponses(t *testing.T) {
	oldCount := constant.CountToken
	constant.CountToken = true
	settings := model_setting.GetGlobalSettings()
	oldPolicy := settings.ChatCompletionsToResponsesPolicy
	settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{
		Enabled: true, AllChannels: true, ModelPatterns: []string{"^mistral-test$"},
	}
	t.Cleanup(func() {
		constant.CountToken = oldCount
		settings.ChatCompletionsToResponsesPolicy = oldPolicy
	})
	fixture := newServerSearchFixture(t, func(int) string {
		return `{"id":"resp_1","object":"response","status":"completed","model":"mistral-test","output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"Final forecast"}]}]}`
	})
	fixture.channelType = constant.ChannelTypeOpenAI
	fixture.searchMode = dto.ServerSearchAlways
	fixture.configure = func(info *relaycommon.RelayInfo) { info.SetEstimatePromptTokens(1) }
	client, info, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}]}`)
	require.Nil(t, apiErr)
	require.Len(t, fixture.chatRequests, 1)
	outbound := <-fixture.chatRequests
	require.False(t, gjson.Get(outbound, "messages").Exists())
	require.Equal(t, "Forecast?", gjson.Get(outbound, "input.0.content").String())
	require.Equal(t, "web_search", gjson.Get(outbound, "tools.0.name").String())
	require.Greater(t, gjson.Get(client.Body.String(), "usage.prompt_tokens").Int(), int64(30))
	require.Equal(t, 1, info.GetEstimatePromptTokens())
}

func TestMistralServerSearchToolOnlyUsage(t *testing.T) {
	oldCount := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = oldCount })
	fixture := newServerSearchFixture(t, func(round int) string {
		if round == 0 {
			return serverSearchToolReply(t, round, 1, false)
		}
		return `{"choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`
	})
	common.BatchUpdateEnabled = false
	_, info, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}]}`)
	require.Nil(t, apiErr)
	user, err := model.GetUserById(1, false)
	require.NoError(t, err)
	require.Equal(t, 1, user.RequestCount)
	require.Equal(t, 5000, user.UsedQuota)
	var toolChannel model.Channel
	require.NoError(t, fixture.db.First(&toolChannel, 52).Error)
	require.EqualValues(t, 5000, toolChannel.UsedQuota)
	var logs []model.Log
	require.NoError(t, fixture.db.Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Zero(t, logs[0].PromptTokens)
	require.Zero(t, logs[0].CompletionTokens)
	require.Equal(t, 5000, logs[0].Quota)
	require.Equal(t, []int{5000}, info.Billing.(*recordedSettlement).settled)
}

// TestServerSearchToolFailureKeepsTheReason pins the tool result left in the
// conversation when the gateway cannot run a call. The console playground
// relays under a temporary token, so with no channel serving tools-search the
// selection answers 503; the model used to read a fixed sentence no operator
// could diagnose, and now reads the status and error code with it.
func TestServerSearchToolFailureKeepsTheReason(t *testing.T) {
	fixture := newServerSearchFixture(t, func(round int) string {
		if round == 0 {
			return serverSearchToolReply(t, round, 1, false)
		}
		return serverSearchFinalReply(round)
	})
	require.NoError(t, fixture.db.Where("model = ?", constant.ToolsSearchModel).Delete(&model.Ability{}).Error)
	settings := config.GlobalConfig.Get("websearch_setting").(*websearch_setting.WebSearchSetting)
	previous := *settings
	t.Cleanup(func() {
		*settings = previous
		require.NoError(t, websearch_setting.UpdateAndSync())
	})
	settings.BuiltinFallbackEnabled = true
	settings.ExaAPIKey = ""
	require.NoError(t, websearch_setting.UpdateAndSync())

	client, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}]}`)
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)
	require.Empty(t, fixture.toolRequests)
	require.Len(t, fixture.chatRequests, 2)
	_ = <-fixture.chatRequests
	var content string
	for _, message := range gjson.Get(<-fixture.chatRequests, "messages").Array() {
		if message.Get("role").String() == "tool" {
			content = message.Get("content").String()
		}
	}
	require.NotEmpty(t, content)
	require.NotEqual(t, `{"error":"server tool is unavailable or its arguments are invalid"}`, content)
	require.Equal(t, int64(http.StatusServiceUnavailable), gjson.Get(content, "status_code").Int())
	require.Equal(t, string(types.ErrorCodeModelNotFound), gjson.Get(content, "code").String())
	require.NotEmpty(t, gjson.Get(content, "error").String())
}

func TestPlaygroundServerSearchExposesToolTrace(t *testing.T) {
	fixture := newServerSearchFixture(t, func(round int) string {
		if round == 0 {
			return serverSearchToolReply(t, round, 1, true)
		}
		return serverSearchFinalReply(round)
	})
	fixture.configure = func(info *relaycommon.RelayInfo) {
		info.IsPlayground = true
	}
	client, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}],"tools":[{"type":"web_search"}],"web_search_options":{},"stream":true}`)
	require.Nil(t, apiErr)

	body := strings.TrimSpace(client.Body.String())
	frames := strings.Split(body, "\n\n")
	require.Greater(t, len(frames), 1)
	// The trace is the first frame: the answer starts after it.
	require.Equal(t, body[:strings.Index(client.Body.String(), "\n\n")], frames[0])
	answer, traces := splitServerTrace(frames)
	require.Len(t, traces, 1)
	checkSearchSSEFrames(t, answer, true)

	entries := traces[0].Array()
	require.Len(t, entries, 1)
	entry := entries[0]
	require.Equal(t, "web_search", entry.Get("tool").String())
	require.Equal(t, "weather round 0 query 0", entry.Get("query").String())
	require.Equal(t, "ok", entry.Get("status").String())
	require.Equal(t, int64(1), entry.Get("results_count").Int())
	require.Equal(t, "https://weather.example/", entry.Get("results.0.url").String())
	require.Equal(t, "Forecast", entry.Get("results.0.title").String())
	require.NotContains(t, client.Body.String(), "hidden-id")
}

func TestPlaygroundServerSearchExposesToolTraceWithoutStream(t *testing.T) {
	fixture := newServerSearchFixture(t, func(round int) string {
		if round == 0 {
			return serverSearchToolReply(t, round, 1, true)
		}
		return serverSearchFinalReply(round)
	})
	fixture.configure = func(info *relaycommon.RelayInfo) {
		info.IsPlayground = true
	}
	client, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}],"tools":[{"type":"web_search"}],"web_search_options":{},"stream":false}`)
	require.Nil(t, apiErr)

	body := client.Body.String()
	require.Equal(t, fmt.Sprintf("%d", len(body)), client.Header().Get("Content-Length"))
	require.Equal(t, "Final forecast", gjson.Get(body, "choices.0.message.content").String())
	require.Len(t, gjson.Get(body, "newapi_server_tools").Array(), 1)
	entry := gjson.Get(body, "newapi_server_tools.0")
	require.Equal(t, "web_search", entry.Get("tool").String())
	require.Equal(t, "ok", entry.Get("status").String())
	require.Equal(t, "https://weather.example/", entry.Get("results.0.url").String())
	require.NotContains(t, body, "hidden-id")
}

func TestPlaygroundServerSearchTracesFetchByRequestedURL(t *testing.T) {
	fixture := newServerSearchFixture(t, func(round int) string {
		if round == 0 {
			return `{"id":"hidden-id","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"fetch001","type":"function","function":{"name":"web_fetch","arguments":"{\"url\":\"https://example.test/page\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`
		}
		return serverSearchFinalReply(round)
	})
	fixture.configure = func(info *relaycommon.RelayInfo) {
		info.IsPlayground = true
	}
	client, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Read the page?"}],"tools":[{"type":"web_fetch"}],"web_search_options":{},"stream":false}`)
	require.Nil(t, apiErr)

	entry := gjson.Get(client.Body.String(), "newapi_server_tools.0")
	require.Equal(t, "web_fetch", entry.Get("tool").String())
	require.Equal(t, "https://example.test/page", entry.Get("url").String())
	require.Equal(t, "ok", entry.Get("status").String())
	require.Equal(t, int64(1), entry.Get("results_count").Int())
	// The fetch answer carries no address of its own; the card links to the
	// address the model asked for even when the page reported no title.
	require.Equal(t, "https://example.test/page", entry.Get("results.0.url").String())
	require.Equal(t, "", entry.Get("results.0.title").String())
}

func TestLimitToolResultKeepsWhatFits(t *testing.T) {
	hit := func(index, contentLength int) map[string]any {
		return map[string]any{
			"title": fmt.Sprintf("Hit %d", index), "url": fmt.Sprintf("https://example.test/%d", index),
			"snippet": "snippet", "content": strings.Repeat("正文", contentLength/2),
		}
	}
	encode := func(t *testing.T, value any) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		require.NoError(t, err)
		return raw
	}

	t.Run("short body is returned untouched", func(t *testing.T) {
		body := []byte(`{"results":[{"url":"https://example.test/","title":"Hit"}]}`)
		require.Equal(t, body, limitToolResult(body))
	})

	t.Run("search keeps the leading hits that fit", func(t *testing.T) {
		var hits []any
		for index := range 20 {
			hits = append(hits, hit(index, 8<<10))
		}
		limited := limitToolResult(encode(t, map[string]any{"results": hits}))
		require.LessOrEqual(t, len(limited), maxToolResultBytes)
		results := gjson.GetBytes(limited, "results").Array()
		require.NotEmpty(t, results)
		require.Less(t, len(results), len(hits))
		require.Equal(t, "https://example.test/0", results[0].Get("url").String())
		require.Equal(t, `"Hit 0"`, results[0].Get("title").Raw)
	})

	t.Run("one oversized hit keeps its address and shortened text", func(t *testing.T) {
		body := encode(t, map[string]any{"results": []any{hit(0, 200<<10)}})
		limited := limitToolResult(body)
		require.LessOrEqual(t, len(limited), maxToolResultBytes)
		result := gjson.GetBytes(limited, "results.0")
		require.Equal(t, "https://example.test/0", result.Get("url").String())
		require.NotEmpty(t, result.Get("content").String())
		require.Less(t, len(result.Get("content").String()), 200<<10)
		require.True(t, utf8.Valid(limited))
	})

	t.Run("fetch keeps the head of the page", func(t *testing.T) {
		body := encode(t, map[string]any{"title": "Page", "content": strings.Repeat("x", 200<<10)})
		limited := limitToolResult(body)
		require.LessOrEqual(t, len(limited), maxToolResultBytes)
		require.Equal(t, "Page", gjson.GetBytes(limited, "title").String())
		require.NotEmpty(t, gjson.GetBytes(limited, "content").String())
	})

	t.Run("a body that is not JSON degrades to the old error", func(t *testing.T) {
		limited := limitToolResult(bytes.Repeat([]byte("x"), maxToolResultBytes+1))
		require.Equal(t, tooLargeToolResult, string(limited))
	})
}

func TestMistralServerSearchTruncatesOversizedResult(t *testing.T) {
	fixture := newServerSearchFixture(t, func(round int) string {
		if round == 0 {
			return serverSearchToolReply(t, round, 1, false)
		}
		return serverSearchFinalReply(round)
	})
	*fixture.toolReply = fmt.Sprintf(`{"results":[{"url":"https://weather.example/","title":"Forecast","content":%q}]}`,
		strings.Repeat("long page body ", 8<<10))
	_, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}]}`)
	require.Nil(t, apiErr)
	require.Len(t, fixture.chatRequests, 2)
	_ = <-fixture.chatRequests
	var content string
	for _, message := range gjson.Get(<-fixture.chatRequests, "messages").Array() {
		if message.Get("role").String() == "tool" {
			content = message.Get("content").String()
		}
	}
	require.LessOrEqual(t, len(content), maxToolResultBytes)
	require.NotContains(t, content, "too large")
	require.Equal(t, "https://weather.example/", gjson.Get(content, "results.0.url").String())
	require.NotEmpty(t, gjson.Get(content, "results.0.content").String())
}

func testMistralServerSearch(t *testing.T, stream, includeUsage bool) {
	fixture := newServerSearchFixture(t, func(round int) string {
		if round == 0 {
			return `{"id":"hidden-id","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"abc123def","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"weather tomorrow at the test site\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`
		}
		return `{"id":"final-id","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":"Final forecast"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":7,"total_tokens":37}}`
	})
	db, chatRequests, toolRequests := fixture.db, fixture.chatRequests, fixture.toolRequests
	body := `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}],"tools":[{"type":"web_search"}],"web_search_options":{},"stream":false}`
	if stream {
		options := `"stream":true,"stream_options":{"include_usage":false}`
		if includeUsage {
			options = `"stream":true,"stream_options":{"include_usage":true}`
		}
		body = strings.Replace(body, `"stream":false`, options, 1)
	}
	client, info, apiErr := fixture.run(t, body)
	require.Nil(t, apiErr)
	settlement := info.Billing.(*recordedSettlement)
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
	require.NotContains(t, client.Body.String(), "newapi_server_tools")
	require.NotContains(t, client.Body.String(), "tool_calls")
	if stream {
		checkSearchSSE(t, client, includeUsage)
	}
	var logs []model.Log
	require.NoError(t, db.Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, 40, logs[0].PromptTokens)
	require.Equal(t, 10, logs[0].CompletionTokens)
	require.Equal(t, []int{5050}, settlement.settled)
	require.Equal(t, 5050, logs[0].Quota)
}

type serverSearchFixture struct {
	db            *gorm.DB
	channelType   int
	searchMode    string
	chatURL       string
	chatPaths     chan string
	chatRequests  chan string
	toolRequests  chan string
	paramOverride map[string]any
	configure     func(*relaycommon.RelayInfo)
	// toolReply overrides the search answer the tool upstream returns, so a test
	// can hand the loop a body larger than the tool result budget.
	toolReply *string
}

func newServerSearchFixture(t *testing.T, reply func(int) string) serverSearchFixture {
	t.Helper()
	initLegacyWebsearchTest(t)
	db := setupRelayChannelDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Log{}, &model.User{}))
	oldLogDB, oldRedis := model.LOG_DB, common.RedisEnabled
	model.LOG_DB, common.RedisEnabled = db, false
	common.LogConsumeEnabled = true
	t.Cleanup(func() { model.LOG_DB, common.RedisEnabled = oldLogDB, oldRedis })
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "search-test"}).Error)
	toolReply := new(string)
	toolRequests := make(chan string, 10)
	toolUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		toolRequests <- r.URL.Path + ":" + r.Header.Get("Authorization") + ":" + string(body)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/tools/fetch" {
			_, _ = io.WriteString(w, `{"title":"","content":"Fetched page body."}`)
			return
		}
		if *toolReply != "" {
			_, _ = io.WriteString(w, *toolReply)
			return
		}
		_, _ = io.WriteString(w, `{"results":[{"url":"https://weather.example/","title":"Forecast"}]}`)
	}))
	t.Cleanup(toolUpstream.Close)
	toolChannel := &model.Channel{Id: 52, Type: constant.ChannelTypeDeepSeek, Status: common.ChannelStatusEnabled,
		Name: "search test", BaseURL: &toolUpstream.URL, Key: "search-test-key", Group: "default",
		Models: constant.ToolsSearchModel + "," + constant.ToolsFetchModel}
	require.NoError(t, db.Create(toolChannel).Error)
	for _, toolModel := range []string{constant.ToolsSearchModel, constant.ToolsFetchModel} {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: toolModel, ChannelId: toolChannel.Id, Enabled: true}).Error)
	}

	chatRequests := make(chan string, 4)
	chatPaths := make(chan string, cap(chatRequests))
	chatUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		round := len(chatRequests)
		chatPaths <- r.URL.RequestURI()
		chatRequests <- string(body)
		w.Header().Set("Content-Type", "application/json")
		if gjson.GetBytes(body, "stream").Bool() {
			w.Header().Set("Content-Type", "text/event-stream")
			data := reply(round)
			message := gjson.Get(data, "choices.0.message")
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"third-round\",\"model\":\"mistral-test\",\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":\"stop\"}],\"usage\":%s}\n\ndata: [DONE]\n\n", message.Raw, gjson.Get(data, "usage").Raw)
			return
		}
		_, _ = io.WriteString(w, reply(round))
	}))
	t.Cleanup(chatUpstream.Close)
	return serverSearchFixture{db: db, channelType: constant.ChannelTypeMistral, searchMode: dto.ServerSearchFallback, chatURL: chatUpstream.URL, chatPaths: chatPaths, chatRequests: chatRequests, toolRequests: toolRequests, toolReply: toolReply}
}

func (fixture serverSearchFixture) run(t *testing.T, body string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *types.NewAPIError) {
	t.Helper()
	client := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(client)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, gjson.Get(body, "model").String())
	common.SetContextKey(c, constant.ContextKeyUserId, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyChannelType, fixture.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, fixture.chatURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "chat-test-key")
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{ServerSearch: fixture.searchMode})
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, fixture.paramOverride)
	chatRequest, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAI)
	require.NoError(t, err)
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, chatRequest, nil)
	require.NoError(t, err)
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.Billing = &recordedSettlement{}
	if fixture.configure != nil {
		fixture.configure(info)
	}
	return client, info, TextHelper(c, info)
}

func checkSearchSSE(t *testing.T, client *httptest.ResponseRecorder, includeUsage bool) {
	t.Helper()
	require.Equal(t, "text/event-stream", client.Header().Get("Content-Type"))
	frames := strings.Split(strings.TrimSpace(client.Body.String()), "\n\n")
	count := 4
	if includeUsage {
		count++
	}
	require.Len(t, frames, count)
	checkSearchSSEFrames(t, frames, includeUsage)
}

// checkSearchSSEFrames asserts the answer frames themselves, so a caller that
// also sends a tool trace can strip its frames first and reuse the checks.
func checkSearchSSEFrames(t *testing.T, frames []string, includeUsage bool) {
	t.Helper()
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

// splitServerTrace removes the tool trace frames and returns them, so the
// remaining frames can be checked as an ordinary answer.
func splitServerTrace(frames []string) ([]string, []gjson.Result) {
	answer := make([]string, 0, len(frames))
	var traces []gjson.Result
	for _, frame := range frames {
		payload := strings.TrimPrefix(frame, "data: ")
		if trace := gjson.Get(payload, "newapi_server_tools"); trace.Exists() {
			traces = append(traces, trace)
			continue
		}
		answer = append(answer, frame)
	}
	return answer, traces
}

func serverSearchToolReply(t *testing.T, round, count int, usage bool) string {
	t.Helper()
	calls := make([]dto.ToolCallRequest, count)
	for index := range calls {
		calls[index] = dto.ToolCallRequest{ID: fmt.Sprintf("r%04dt%03d", round, index), Type: "function",
			Function: dto.FunctionRequest{Name: "web_search", Arguments: fmt.Sprintf(`{"query":"weather round %d query %d"}`, round, index)}}
	}
	encoded, err := json.Marshal(calls)
	require.NoError(t, err)
	usageJSON := ""
	if usage {
		usageJSON = `,"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}`
	}
	return fmt.Sprintf(`{"id":"hidden-id","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":%s},"finish_reason":"tool_calls"}]%s}`, encoded, usageJSON)
}

// refusingSSEWriter accepts the headers and refuses the body, the way a
// connection the client already closed looks to the writer that sends the
// streamed search answer.
type refusingSSEWriter struct {
	gin.ResponseWriter
}

func (w *refusingSSEWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// firstWriteRefusingSSEWriter refuses the trace frame and then accepts the
// answer, so the answer can still be delivered after the diagnostic is lost.
type firstWriteRefusingSSEWriter struct {
	gin.ResponseWriter
	refused bool
}

func (w *firstWriteRefusingSSEWriter) Write(body []byte) (int, error) {
	if !w.refused {
		w.refused = true
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(body)
}

// flushRefusingSSEWriter accepts every write and records the failure on the
// flush, the way a connection that broke after the bytes were buffered by the
// transport does. Gin's bare Flush discards that error.
type flushRefusingSSEWriter struct {
	gin.ResponseWriter
}

func (w *flushRefusingSSEWriter) Flush() {}

func (w *flushRefusingSSEWriter) FlushError() error { return io.ErrClosedPipe }

// newSearchReplyUnderWriter builds the streamed reply the round hands to
// writeSearchReply, so each test only chooses the writer and the request state.
func newSearchReplyUnderWriter(t *testing.T, c *gin.Context) *searchReply {
	t.Helper()
	reply := newSearchReply(c.Writer)
	_, err := reply.Write([]byte(`{"id":"final-id","choices":[{"index":0,"message":{"role":"assistant","content":"Final forecast"},"finish_reason":"stop"}]}`))
	require.NoError(t, err, "the round writes into its buffer, not the client")
	return reply
}

func streamedSearchInfo() *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{}
	info.IsStream = true
	return info
}

// TestServerSearchStreamReportsTheWriteThatFailed pins the streamed answer. The
// round buffers the upstream reply and hands it to the client through the one
// write in writeSearchReply, so a refused write leaves the client with nothing;
// the round must report it instead of settling as delivered and charging for
// it. The buffered writer the round installs is already restored to the client
// writer by the time this write runs, so the error is the client writer's.
func TestServerSearchStreamReportsTheWriteThatFailed(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &refusingSSEWriter{ResponseWriter: c.Writer}
	reply := newSearchReplyUnderWriter(t, c)

	apiErr := writeSearchReply(c, streamedSearchInfo(), reply, nil)

	require.NotNil(t, apiErr, "a refused write must be reported, not settled as delivered")
	require.Zero(t, recorder.Body.Len(), "nothing reached the client")
}

// TestServerSearchStreamKeepsTheAnswerWhenTheTraceFails pins the trace frame as
// a diagnostic. The rounds of this search are already charged by the time the
// reply is written, and the answer has not been attempted yet, so a refused
// trace must not be reported as a failure of the search.
func TestServerSearchStreamKeepsTheAnswerWhenTheTraceFails(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &firstWriteRefusingSSEWriter{ResponseWriter: c.Writer}
	reply := newSearchReplyUnderWriter(t, c)
	trace := []serverToolTraceEntry{{Tool: "web_search", Query: "weather", Status: "ok", ResultsCount: 1}}

	apiErr := writeSearchReply(c, streamedSearchInfo(), reply, trace)

	require.Nil(t, apiErr, "a lost trace is not a failed search")
	require.Contains(t, recorder.Body.String(), "Final forecast", "the answer still went out")
}

// TestServerSearchStreamReportsTheFlushThatFailed pins the flush error a bare
// gin Flush discards: the answer is only delivered once the bytes are flushed.
func TestServerSearchStreamReportsTheFlushThatFailed(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &flushRefusingSSEWriter{ResponseWriter: c.Writer}
	reply := newSearchReplyUnderWriter(t, c)

	apiErr := writeSearchReply(c, streamedSearchInfo(), reply, nil)

	require.NotNil(t, apiErr, "a refused flush must be reported, not settled as delivered")
}

// TestServerSearchStreamSettlesWhenTheClientAlreadyLeft pins the difference
// between a failed write and an answer nobody is waiting for: a client that
// cancelled the request is settled as delivered, so the search is not refunded
// after its rounds were charged.
func TestServerSearchStreamSettlesWhenTheClientAlreadyLeft(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	requestContext, cancel := context.WithCancel(request.Context())
	cancel()
	c.Request = request.WithContext(requestContext)
	c.Writer = &refusingSSEWriter{ResponseWriter: c.Writer}
	reply := newSearchReplyUnderWriter(t, c)

	apiErr := writeSearchReply(c, streamedSearchInfo(), reply, nil)

	require.Nil(t, apiErr, "a client that left is not a failed search")
	require.Zero(t, recorder.Body.Len(), "nothing reached the client")
}

// TestServerFetchToolResultCarriesTheBlockReason pins the sentence a refused
// fetch leaves for the model. The target answers 200 with a bot gate, which the
// detector reads as an empty page rather than a page, and the answer used to be
// the empty document alone: a model reading it could not tell a gate from a blank
// page and fetched the same URL again. The reason the detector reported now
// travels in the content, in the same title/content shape, and the call is still
// not billed.
func TestServerFetchToolResultCarriesTheBlockReason(t *testing.T) {
	target := startBlockedFetchTarget(t)
	fixture := serveFetchThroughTheBuiltinFallback(t, func(round int) string {
		if round == 0 {
			return serverFetchToolReply(t, target)
		}
		return serverSearchFinalReply(round)
	})

	_, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Read that page?"}]}`)
	require.Nil(t, apiErr, "a refused fetch is not a failed request")
	require.Empty(t, fixture.toolRequests, "the builtin fallback serves the fetch, so no channel is called")

	_ = <-fixture.chatRequests
	content := toolResultContent(t, <-fixture.chatRequests)
	require.Equal(t, "", gjson.Get(content, "title").String(), "a refused fetch names no page")
	note := gjson.Get(content, "content").String()
	require.NotEmpty(t, note, "the model reads an empty page again")
	require.Contains(t, note, "the page is a bot gate", "the reason the detector reported is missing")
	require.Contains(t, note, "Fetching the same URL again returns the same answer", "the model is not told the retry is wasted")
	require.Contains(t, note, "search result summary", "the model is not told what to read instead")

	var logs []model.Log
	require.NoError(t, fixture.db.Find(&logs).Error)
	require.NotEmpty(t, logs)
	require.Equal(t, "null", gjson.Get(logs[0].Other, "server_tool_charges").Raw,
		"a refused fetch was charged as a tool call")
	rounds := int64(0)
	for _, round := range gjson.Get(logs[0].Other, "server_search_rounds.#.quota").Array() {
		rounds += round.Int()
	}
	require.EqualValues(t, rounds, logs[0].Quota, "a refused fetch added a charge beside the rounds it ran")
}

// TestServerFetchBlockReasonNamesTheKindOfBlock pins the other two kinds of
// block. The note quotes the detector's own sentence, so each kind reaches the
// model under the name the detector gave it instead of one generic sentence that
// would hide which one happened.
func TestServerFetchBlockReasonNamesTheKindOfBlock(t *testing.T) {
	for _, test := range []struct{ name, page, kind string }{
		{
			name: "login wall",
			page: `<html><head><title>Sign in to GitHub</title></head><body><main>` +
				`<h1>Sign in to GitHub</h1><form><input type="text" name="login">` +
				`<input type="password" name="password"></form></main></body></html>`,
			kind: "the page is a login wall",
		},
		{
			name: "waf refusal",
			page: `<html><head><title>Request blocked</title></head><body>` +
				`<p>This request was blocked by the Web Application Firewall.</p>` +
				`<p>Request ID: 1234567890</p></body></html>`,
			kind: "the page is a refusal page",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := startHTMLTarget(t, test.page)
			fixture := serveFetchThroughTheBuiltinFallback(t, func(round int) string {
				if round == 0 {
					return serverFetchToolReply(t, target)
				}
				return serverSearchFinalReply(round)
			})

			_, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Read that page?"}]}`)
			require.Nil(t, apiErr)
			_ = <-fixture.chatRequests
			note := gjson.Get(toolResultContent(t, <-fixture.chatRequests), "content").String()
			require.Contains(t, note, test.kind, "the note does not name the block the detector found")
		})
	}
}

// TestServerToolResultKeepsMarkupWhenShortened pins the escaping on the two
// paths a short result never reaches. encoding/json writes "<", ">" and "&" as
// \u003c, \u003e and \u0026 by default, so a result large enough to be trimmed
// used to reach the model that way: bytes spent on escapes, and a page whose
// markup differs from the one the fetch rendered. A result that already fits is
// forwarded as it arrived, which is why the loss was invisible on short answers.
func TestServerToolResultKeepsMarkupWhenShortened(t *testing.T) {
	t.Run("one long hit is cut to fit", func(t *testing.T) {
		page := "a <b>bold</b> & <i>x</i> " + strings.Repeat("page text ", 20_000)
		fixture := newServerSearchFixture(t, func(round int) string {
			if round == 0 {
				return serverSearchToolReply(t, round, 1, false)
			}
			return serverSearchFinalReply(round)
		})
		*fixture.toolReply = `{"results":[{"url":"https://weather.example/",` +
			`"title":"Forecast <em>today</em>","content":` + quoteJSON(page) + `}]}`

		_, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}]}`)
		require.Nil(t, apiErr)
		_ = <-fixture.chatRequests

		content := toolResultContent(t, <-fixture.chatRequests)
		require.LessOrEqual(t, len(content), maxToolResultBytes, "the result was not shortened")
		require.NotContains(t, content, `\u003c`, "a shortened result escaped its markup")
		require.NotContains(t, content, `\u0026`, "a shortened result escaped its markup")
		require.Contains(t, content, "Forecast <em>today</em>", "the model does not read the title the search returned")
		require.Contains(t, content, "a <b>bold</b> & <i>x</i>",
			"the model does not read the markup the page carried")
	})

	t.Run("the hits that fit keep their markup", func(t *testing.T) {
		kept := `{"url":"https://weather.example/0","title":"First <em>hit</em>",` +
			`"content":"a <b>bold</b> & <i>x</i> lead paragraph"}`
		dropped := `{"url":"https://weather.example/1","title":"Second","content":` +
			quoteJSON(strings.Repeat("page text ", 20_000)) + `}`
		fixture := newServerSearchFixture(t, func(round int) string {
			if round == 0 {
				return serverSearchToolReply(t, round, 1, false)
			}
			return serverSearchFinalReply(round)
		})
		*fixture.toolReply = `{"results":[` + kept + `,` + dropped + `]}`

		_, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Forecast?"}]}`)
		require.Nil(t, apiErr)
		_ = <-fixture.chatRequests

		content := toolResultContent(t, <-fixture.chatRequests)
		require.LessOrEqual(t, len(content), maxToolResultBytes, "the result was not shortened")
		require.Equal(t, `["https://weather.example/0"]`, gjson.Get(content, "results.#.url").Raw,
			"the hit that fits was not the one kept")
		require.NotContains(t, content, `\u003c`, "a trimmed result escaped its markup")
		require.NotContains(t, content, `\u0026`, "a trimmed result escaped its markup")
		require.Contains(t, content, "First <em>hit</em>", "the model does not read the title the search returned")
		require.Contains(t, content, "a <b>bold</b> & <i>x</i>",
			"the model does not read the markup the page carried")
	})
}

// toolResultContent is the content of the last tool message the model was sent.
func toolResultContent(t *testing.T, outbound string) string {
	t.Helper()
	content := ""
	for _, message := range gjson.Get(outbound, "messages").Array() {
		if message.Get("role").String() == "tool" {
			content = message.Get("content").String()
		}
	}
	require.NotEmpty(t, content, "the model was sent no tool result")
	return content
}

func serverFetchToolReply(t *testing.T, target string) string {
	t.Helper()
	arguments, err := json.Marshal(struct {
		URL string `json:"url"`
	}{URL: target})
	require.NoError(t, err)
	return `{"id":"fetch-id","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":null,` +
		`"tool_calls":[{"id":"f0001","type":"function","function":{"name":"web_fetch","arguments":` +
		quoteJSON(string(arguments)) + `}}]},"finish_reason":"tool_calls"}]}`
}

// quoteJSON writes a string as the JSON literal an upstream would send. It
// leaves "<", ">" and "&" as themselves, so a test's own input does not arrive
// already escaped and hide what the code under test does with it.
func quoteJSON(value string) string {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return `""`
	}
	return string(bytes.TrimSuffix(body.Bytes(), []byte("\n")))
}

// serveFetchThroughTheBuiltinFallback leaves the fetch to the in-process
// fetcher, so the target a test starts on a loopback address is what answers.
func serveFetchThroughTheBuiltinFallback(t *testing.T, reply func(int) string) serverSearchFixture {
	t.Helper()
	fixture := newServerSearchFixture(t, reply)
	require.NoError(t, fixture.db.Where("model = ?", constant.ToolsFetchModel).Delete(&model.Ability{}).Error)
	settings := config.GlobalConfig.Get("websearch_setting").(*websearch_setting.WebSearchSetting)
	previous := *settings
	t.Cleanup(func() {
		*settings = previous
		require.NoError(t, websearch_setting.UpdateAndSync())
	})
	settings.BuiltinFallbackEnabled = true
	settings.ExaAPIKey = ""
	require.NoError(t, websearch_setting.UpdateAndSync())
	fetchSetting := system_setting.GetFetchSetting()
	previousSSRF := fetchSetting.EnableSSRFProtection
	fetchSetting.EnableSSRFProtection = false
	t.Cleanup(func() { fetchSetting.EnableSSRFProtection = previousSSRF })
	return fixture
}

// startBlockedFetchTarget answers with the Cloudflare interstitial a bot gate is.
func startBlockedFetchTarget(t *testing.T) string {
	t.Helper()
	return startHTMLTarget(t, `<html><head><title>Just a moment...</title></head>`+
		`<body><h1>Checking your browser before accessing the site.</h1></body></html>`)
}

func startHTMLTarget(t *testing.T, page string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(writer, page)
	}))
	t.Cleanup(server.Close)
	return server.URL
}
