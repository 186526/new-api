package relay

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const upgradedClaudeUpstreamAnswer = `{"id":"resp_1","object":"response","status":"completed","model":"%s","output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`

type upstreamClaudeRequest struct {
	path          string
	authorization string
	body          []byte
}

// driveClaudeEndpoint runs a real POST /v1/messages through ClaudeHelper against
// an httptest upstream that answers either a Responses or a Messages body, and
// returns the request the upstream received together with the client's answer.
func driveClaudeEndpoint(t *testing.T, channelType int, upstreamModel, answer string) (upstreamClaudeRequest, *httptest.ResponseRecorder) {
	t.Helper()
	captured := make(chan upstreamClaudeRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		captured <- upstreamClaudeRequest{path: r.URL.Path, authorization: r.Header.Get("Authorization"), body: body}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, answer, upstreamModel)
	}))
	t.Cleanup(server.Close)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, upstreamModel)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "test-key")

	request := &dto.ClaudeRequest{
		Model:     upstreamModel,
		MaxTokens: common.GetPointer(uint(64)),
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "ping"}},
	}
	info := relaycommon.GenRelayInfoClaude(c, request)

	require.Nil(t, ClaudeHelper(c, info))
	require.Equal(t, http.StatusOK, recorder.Code)
	return <-captured, recorder
}

// The upgrade changes what the upstream serves, so the endpoint has to follow
// the body: every one of these channels would otherwise address the Responses
// body to the endpoint its own protocol names.
func TestUpgradedClaudeRequestReachesTheResponsesEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreBatch, restoreLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = restoreBatch, restoreLog })

	for _, tc := range []struct {
		name          string
		channelType   int
		upstreamModel string
		wantPath      string
	}{
		{"Moonshot", constant.ChannelTypeMoonshot, "kimi-k3", "/v1/responses"},
		{"DeepSeek", constant.ChannelTypeDeepSeek, "deepseek-chat", "/responses"},
		{"VolcEngine", constant.ChannelTypeVolcEngine, "doubao-seed-1-6", "/api/v3/responses"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setChatResponsesPolicy(t, model_setting.ChatCompletionsToResponsesPolicy{
				Enabled:       true,
				AllChannels:   true,
				ModelPatterns: []string{tc.upstreamModel},
			})

			upstream, recorder := driveClaudeEndpoint(t, tc.channelType, tc.upstreamModel, upgradedClaudeUpstreamAnswer)

			assert.Equal(t, tc.wantPath, upstream.path)
			assert.Equal(t, "Bearer test-key", upstream.authorization)
			var body map[string]any
			require.NoError(t, common.Unmarshal(upstream.body, &body))
			assert.Contains(t, body, "input")
			assert.NotContains(t, body, "messages")

			// The client still speaks the Messages protocol and still receives it.
			var response dto.ClaudeResponse
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			require.Len(t, response.Content, 1)
			assert.Equal(t, "ok", response.Content[0].GetText())
		})
	}
}

// Without the policy the same route keeps the endpoint its own protocol names,
// and the answer still arrives in the client's shape.
func TestNonUpgradedClaudeRequestKeepsTheClientProtocol(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreBatch, restoreLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = restoreBatch, restoreLog })
	setChatResponsesPolicy(t, model_setting.ChatCompletionsToResponsesPolicy{})

	claudeAnswer := `{"id":"msg_1","type":"message","role":"assistant","model":"%s","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":3,"output_tokens":2}}`
	chatAnswer := `{"id":"chat_1","object":"chat.completion","model":"%s","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`
	for _, tc := range []struct {
		name          string
		channelType   int
		upstreamModel string
		answer        string
		wantPath      string
	}{
		{"Moonshot", constant.ChannelTypeMoonshot, "kimi-k3", claudeAnswer, "/anthropic/v1/messages"},
		{"DeepSeek", constant.ChannelTypeDeepSeek, "deepseek-chat", claudeAnswer, "/anthropic/v1/messages"},
		// VolcEngine converts a Claude request into a chat body on a channel
		// without a plan, so its answer is read as a chat completion.
		{"VolcEngine", constant.ChannelTypeVolcEngine, "doubao-seed-1-6", chatAnswer, "/api/v3/chat/completions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream, recorder := driveClaudeEndpoint(t, tc.channelType, tc.upstreamModel, tc.answer)

			assert.Equal(t, tc.wantPath, upstream.path)
			var body map[string]any
			require.NoError(t, common.Unmarshal(upstream.body, &body))
			assert.NotContains(t, body, "input")

			var response dto.ClaudeResponse
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			require.Len(t, response.Content, 1)
			assert.Equal(t, "ok", response.Content[0].GetText())
		})
	}
}
