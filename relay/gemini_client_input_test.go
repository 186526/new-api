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
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Gemini generateContent body whose tools or response schema the conversion
// cannot read is the client's own mistake, so the lane answers 400 with the type
// both protocols spell invalid_request_error instead of a 500 that blames the
// channel.
//
// Every row is written as the JSON a Gemini client would send and is driven
// through GeminiHelper on an advanced-custom route that converts the body into
// an OpenAI Chat one, so each row proves the status a client reads rather than
// only that a function returns a marked error. The lane answers two layers: the
// conversion registry reads the tools member before any converter runs, and the
// Gemini-to-Chat converter reads the response schema itself.
//
// The route addresses a closed port: a body the conversion rejects never
// reaches it, so a row that stopped being refused would fail on the connection
// instead of passing silently.
func TestGeminiInboundToChatMarksClientBodyErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		payload  string
		wantText string
	}{
		{
			// Gemini accepts a single tool object wherever it accepts a list, and
			// the converter reads that shape; anything else is the client's.
			name:     "tools member that is neither an object nor an array",
			payload:  `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":"lookup"}`,
			wantText: "invalid Gemini tools",
		},
		{
			name:     "tool entry that is not an object",
			payload:  `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[123]}`,
			wantText: "tools[0]: ",
		},
		{
			name: "function declaring both schema members",
			payload: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[` +
				`{"name":"lookup","parameters":{"type":"object"},"parametersJsonSchema":{"type":"object"}}]}]}`,
			wantText: `function "lookup" declares both parameters and parametersJsonSchema`,
		},
		{
			// The schema's type is a typed enum spelled in uppercase; a value
			// naming no JSON Schema type cannot be passed on, and only the
			// converter sees it.
			name: "response schema whose type names no JSON Schema type",
			payload: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
				`"generationConfig":{"responseMimeType":"application/json","responseSchema":{"type":"OBJECT","properties":{"wrong":{"type":"BLANK"}}}}}`,
			wantText: "generationConfig.responseSchema",
		},
		{
			name: "responseJsonSchema whose type list holds a non-string entry",
			payload: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
				`"generationConfig":{"responseMimeType":"application/json","responseJsonSchema":{"type":"OBJECT","properties":{"value":{"type":["STRING",7]}}}}}`,
			wantText: "generationConfig.responseJsonSchema",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := geminiToChatRequestError(t, tc.payload)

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

// The contrast that keeps the classification honest: a Gemini body the converter
// reads is carried all the way to the channel, so a failure from there is the
// upstream's and keeps its own status. The upstream is a real test server, and
// the call drives GeminiHelper, so the chain under test includes DoRequest.
func TestReadableGeminiBodyUpstreamFailureStaysUpstream(t *testing.T) {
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

	const payload = `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
		`"tools":[{"functionDeclarations":[{"name":"lookup","parameters":{"type":"OBJECT","properties":{"q":{"type":"STRING"}}}}]}],` +
		`"generationConfig":{"responseMimeType":"application/json","responseSchema":{"type":"OBJECT","properties":{"answer":{"type":"STRING"}}}}}`
	c, info := geminiToChatContext(t, upstream.URL)
	info.Request = geminiRequestBody(t, payload)

	apiErr := GeminiHelper(c, info)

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

// geminiToChatRequestError runs one Gemini payload through GeminiHelper on a
// route that converts it into an OpenAI Chat body, and returns the error it
// refused with.
func geminiToChatRequestError(t *testing.T, payload string) *types.NewAPIError {
	t.Helper()
	service.InitHttpClient()
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	c, info := geminiToChatContext(t, "http://127.0.0.1:1")
	info.Request = geminiRequestBody(t, payload)
	return GeminiHelper(c, info)
}

// geminiToChatContext builds the context and relay info of a generateContent
// request whose advanced-custom route converts the Gemini body into an OpenAI
// Chat one, which is the lane GeminiGenerateContentRequestToOpenAIChat serves.
func geminiToChatContext(t *testing.T, baseURL string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/fixture-model:generateContent", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAdvancedCustom)
	common.SetContextKey(c, constant.ContextKeyChannelId, 7611)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, baseURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "fixture-model")
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
			IncomingPath: "/v1beta/models/{model}:generateContent",
			UpstreamPath: "/v1/chat/completions",
			Converter:    relayconvert.ConverterGeminiContentToOpenAIChat,
		}}},
	})

	info := relaycommon.GenRelayInfoGemini(c, geminiRequestBody(t, `{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`))
	info.RequestURLPath = c.Request.URL.Path
	return c, info
}

// geminiRequestBody decodes one payload the way the host decodes a client body.
func geminiRequestBody(t *testing.T, payload string) *dto.GeminiChatRequest {
	t.Helper()
	var request dto.GeminiChatRequest
	require.NoError(t, common.UnmarshalJsonStr(payload, &request), fmt.Sprintf("fixture payload must decode: %s", payload))
	return &request
}
