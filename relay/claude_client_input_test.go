package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Claude body whose member the Responses converter cannot read is the
// client's own mistake. ClaudeHelper reaches that converter on a channel that
// speaks OpenAI Responses, through the advanced-custom route that names the
// conversion, and the rejection has to answer 400 with the type both protocols
// spell invalid_request_error instead of a 500 that blames the channel.
//
// Every row is written as the JSON a Claude client would send and is driven
// through ClaudeHelper, so each one proves the status a client reads rather
// than only that a function returns a marked error. The lane answers two layers:
// the conversion registry reads the tools, tool_choice, message content and
// block members before any converter runs, and the converter behind it reads the
// system member and the typed shape of a message block.
//
// The system and typed-block rows are the ones this table was added for: before
// the converter marked them they answered 500. The tools, tool_choice,
// content-object and block-object rows were already marked by the registry
// decoder, and are driven here so the whole lane's contract is pinned in one
// place rather than split across two test files.
func TestClaudeInboundToResponsesMarksClientBodyErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		payload  string
		wantText string
	}{
		{
			// The converter is the only reader of this member on the way to a
			// Responses body: no registry decoder looks at system.
			name:     "system that is not text or a block array",
			payload:  `{"model":"fixture-model","max_tokens":16,"system":123,"messages":[{"role":"user","content":"hi"}]}`,
			wantText: "invalid Claude system content",
		},
		{
			// extractClaudeHostedHistory decodes this member into a raw-message
			// slice, and an object fails that decode; the converter's typed
			// decode is never reached for this shape.
			name:     "message content that is neither text nor a block array",
			payload:  `{"model":"fixture-model","max_tokens":16,"messages":[{"role":"user","content":{"a":1}}]}`,
			wantText: "messages[0].content",
		},
		{
			name:     "message block that is not an object",
			payload:  `{"model":"fixture-model","max_tokens":16,"messages":[{"role":"user","content":[123]}]}`,
			wantText: "messages[0].content[0]",
		},
		{
			// toolconv accepts a block whose text is not a string, because it
			// only reads the members it recognises; the converter's typed
			// decode is the reader that refuses it.
			name:     "message block whose text is not a string",
			payload:  `{"model":"fixture-model","max_tokens":16,"messages":[{"role":"user","content":[{"type":"text","text":123}]}]}`,
			wantText: "messages[0].content",
		},
		{
			name:     "tools member that is not an array",
			payload:  `{"model":"fixture-model","max_tokens":16,"tools":{"a":1},"messages":[{"role":"user","content":"hi"}]}`,
			wantText: "invalid Claude tools",
		},
		{
			name:     "tool entry that is not an object",
			payload:  `{"model":"fixture-model","max_tokens":16,"tools":[123],"messages":[{"role":"user","content":"hi"}]}`,
			wantText: "tools[0]",
		},
		{
			name:     "tool_choice that is not an object",
			payload:  `{"model":"fixture-model","max_tokens":16,"tool_choice":123,"messages":[{"role":"user","content":"hi"}]}`,
			wantText: "invalid Claude tool_choice",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := claudeToResponsesRequestError(t, tc.payload)

			require.NotNil(t, apiErr, "the request must be refused before any channel is contacted")
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode,
				"the client's own body is what the conversion could not read")
			assert.Equal(t, clientInputErrorType, apiErr.ToOpenAIError().Type,
				"an OpenAI client reads the type")
			assert.Equal(t, clientInputErrorType, apiErr.ToClaudeError().Type,
				"a Claude client reads a type Anthropic defines")
			assert.Contains(t, apiErr.Error(), tc.wantText)
			assert.True(t, types.IsSkipRetryError(apiErr),
				"the same body fails the same way on every channel, so it must not be retried")
		})
	}
}

// The contrast that keeps the classification honest: a Claude body the converter
// reads is carried all the way to the channel, so a failure from there is the
// upstream's and keeps its own status. The upstream is a real test server, and
// the call drives ClaudeHelper, so the chain under test includes DoRequest.
func TestReadableClaudeBodyUpstreamFailureStaysUpstream(t *testing.T) {
	service.InitHttpClient()
	previousDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousDisable })
	// The settlement write needs the batch path; a direct database write would
	// fault with no initialised store.
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	var hits int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"fixture upstream failure","type":"server_error"}}`)
	}))
	t.Cleanup(upstream.Close)

	const payload = `{"model":"fixture-model","max_tokens":16,` +
		`"system":[{"type":"text","text":"be brief"}],` +
		`"tools":[{"name":"lookup","input_schema":{"type":"object"}}],` +
		`"messages":[{"role":"user","content":"hi"}]}`
	c, info := claudeToResponsesContext(t, upstream.URL)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")

	apiErr := ClaudeHelper(c, info)

	require.Equal(t, 1, hits, "a readable body must reach the channel instead of being refused here")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode,
		"an upstream failure keeps the status the upstream answered with")
	assert.NotEqual(t, http.StatusBadRequest, apiErr.StatusCode,
		"a readable body must not be refused as client input")
	assert.NotEqual(t, clientInputErrorType, apiErr.ToOpenAIError().Type,
		"the upstream's failure is not the client's request")
	assert.False(t, types.IsSkipRetryError(apiErr),
		"an upstream failure stays retryable, so the classification is not blanket-applied")
	assert.Equal(t, "retry", service.DecideRelayRetry(c, apiErr, 3).Action,
		"the retry decision reads the same classification")
}

// claudeToResponsesRequestError runs one Claude payload through ClaudeHelper on
// a route that converts it into an OpenAI Responses body, and returns the error
// it refused with. The channel address is a closed port: a body the conversion
// rejects never reaches it, so a row that stopped being refused would fail on
// the connection instead of passing silently.
func claudeToResponsesRequestError(t *testing.T, payload string) *types.NewAPIError {
	t.Helper()
	service.InitHttpClient()
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	c, info := claudeToResponsesContext(t, "http://127.0.0.1:1")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")

	var request dto.ClaudeRequest
	require.NoError(t, common.UnmarshalJsonStr(payload, &request))
	info.Request = &request
	return ClaudeHelper(c, info)
}

// claudeToResponsesContext builds the context and relay info of a /v1/messages
// request whose advanced-custom route converts the Claude body into an OpenAI
// Responses one, which is the lane ClaudeMessagesRequestToOpenAIResponses serves.
func claudeToResponsesContext(t *testing.T, baseURL string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAdvancedCustom)
	common.SetContextKey(c, constant.ContextKeyChannelId, 7601)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, baseURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "fixture-model")
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
			IncomingPath: "/v1/messages",
			UpstreamPath: "/v1/responses",
			Converter:    relayconvert.ConverterClaudeMessagesToOpenAIResponses,
		}}},
	})

	request := &dto.ClaudeRequest{
		Model:     "fixture-model",
		MaxTokens: common.GetPointer(uint(16)),
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "ping"}},
	}
	info := relaycommon.GenRelayInfoClaude(c, request)
	info.RequestURLPath = c.Request.URL.Path
	info.InitChannelMeta(c)
	return c, info
}
