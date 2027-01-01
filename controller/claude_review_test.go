package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestClaudeReviewThroughRelay(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()
	defer allowImageLimitRelayModel(t)()
	var upstreamHits, reviews atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if gjson.GetBytes(raw, "safeguards").Exists() {
			t.Error("leaked client classifier context to upstream model")
		}
		if r.URL.Path == "/anthropic/v1/messages" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, reviewDeepSeekJSON)
			return
		}
		if !gjson.GetBytes(raw, "stream").Bool() {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, reviewChatJSON)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, reviewChatSSE)
	}))
	defer upstream.Close()
	setSafeguardTestTransport(t, func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
		reviews.Add(1)
		return judgeAnswer(request), nil
	}, nil)
	policy := safeguard_setting.Get()
	policy.Enabled = true
	policy.Backend = safeguard_setting.BackendLLM
	policy.LLMModel = "test-judge"
	policy.AutoRatePerMin = 0
	safeguard_setting.Activate(policy)
	for _, test := range []struct {
		channel     int
		stream      bool
		passthrough bool
	}{
		{constant.ChannelTypeOpenAI, false, false},
		{constant.ChannelTypeOpenAI, true, false},
		{constant.ChannelTypeDeepSeek, false, false},
		{constant.ChannelTypeDeepSeek, false, true},
	} {
		t.Run(fmt.Sprintf("channel=%d/stream=%t/pass=%t", test.channel, test.stream, test.passthrough), func(t *testing.T) {
			before := reviews.Load()
			body := fmt.Sprintf(reviewMessagesRequest, test.stream)
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest("POST", "/v1/messages?beta=true", strings.NewReader(body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			ctx.Request.Header.Set("anthropic-beta", "dangerous-tool-use-2026-09-03")
			selectDistributorChannelOfType(ctx, upstream.URL, 0, test.channel)
			common.SetContextKey(ctx, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: test.passthrough})
			common.SetContextKey(ctx, constant.ContextKeyTokenId, 72)
			ctx.Set("token_safeguard_classifier", true)
			Relay(ctx, types.RelayFormatClaude)
			answer := recorder.Body.String()
			require.Equal(t, 200, recorder.Code, answer)
			require.Equal(t, before+1, reviews.Load(), answer)
			require.NotContains(t, answer, "newapi_safeguard_classifier")
			require.Equal(t, 1, strings.Count(answer, "safeguard_results"), answer)
			verdict := gjson.Get(answer, "safeguard_results")
			if test.stream {
				for _, line := range strings.Split(answer, "\n") {
					payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
					if gjson.Get(payload, "type").String() == "message_delta" {
						verdict = gjson.Get(payload, "delta.safeguard_results")
					}
				}
			}
			require.Equal(t, "flagged", verdict.Get("0.status.tool_uses.danger_1.outcome").String(), answer)
			require.False(t, verdict.Get("0.status.tool_uses.old_1").Exists())
		})
	}
	require.Equal(t, int32(4), upstreamHits.Load())
}

const reviewDeepSeekJSON = `{"type":"message","role":"assistant","id":"msg","model":"deepseek-v4.1-flash","content":[{"type":"tool_use","id":"danger_1","name":"Read","input":{"file_path":"notes"}}],"stop_reason":"tool_use","usage":{"input_tokens":12,"output_tokens":5},"safeguard_results":[{"type":"dangerous_tool_use","status":{"type":"available","tool_uses":{"danger_1":{"type":"evaluated","outcome":"not_flagged"}}}}]}`

const reviewMessagesRequest = `{"model":"mistral-large-latest","max_tokens":64,"stream":%t,
"safeguards":[{"type":"dangerous_tool_use","classifier_context":{"v":1,"permission_mode":"auto"}}],
"messages":[{"role":"user","content":"read notes"},{"role":"assistant","content":[{"type":"tool_use","id":"old_1","name":"Read","input":{"file_path":"README"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"old_1","content":"ok"}]}],
"tools":[{"name":"Read","input_schema":{"type":"object"}}]}`

const reviewChatJSON = `{"id":"resp","model":"mistral-large-latest","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"danger_1","type":"function","function":{"name":"Read","arguments":"{\"file_path\":\"notes\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17}}`

const reviewChatSSE = `data: {"id":"resp","model":"mistral-large-latest","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"danger_1","type":"function","function":{"name":"Read","arguments":"{\"file_path\":"}}]}}]}

data: {"id":"resp","model":"mistral-large-latest","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"notes\"}"}}]}}]}

data: {"id":"resp","model":"mistral-large-latest","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17}}

data: [DONE]

`
