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

// A Chat body the client wrote in a shape its own converter cannot read is the
// client's own mistake, so the lane answers it as a 400 that names the field
// instead of a 500 that blames the channel.
//
// These drive TextHelper rather than a format converter: the tools, tool_choice,
// function_call and web_search_options members are decoded by
// toolconv.ExtractRequest inside the conversion registry ahead of every target
// converter, so each row runs on both lanes. TextHelper is the handler
// production runs, so the chain under test includes the adaptor's
// ConvertOpenAIRequest and the error the handler turns into a response.
func TestTextHelperChatClientInputErrorsAnswer400(t *testing.T) {
	service.InitHttpClient()
	previousDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousDisable })

	for _, tc := range []struct {
		name     string
		payload  string
		wantText string
		// lanes narrows the row to the channel types whose lane reaches the
		// rejection; an empty list runs it on every lane a converter sees.
		lanes []int
	}{
		{
			name:     "legacy functions of the wrong JSON type",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"functions":123}`,
			wantText: "invalid legacy functions",
		},
		{
			name:     "tool of a type that carries no native payload",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search"}]}`,
			wantText: `tools[0] has unsupported type "web_search" without a native payload`,
		},
		{
			name:     "tool whose custom payload is not an object",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search","custom":123}]}`,
			wantText: "tools[0]: ",
		},
		{
			name:     "function tool_choice without a name",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"tool_choice":{"type":"function","function":{}}}`,
			wantText: "Chat function tool_choice requires function.name",
		},
		{
			name:     "legacy function_call of the wrong JSON type",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"function_call":123}`,
			wantText: "invalid legacy function_call",
		},
		{
			name:     "legacy function_call without a name",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"function_call":{"name":""}}`,
			wantText: "legacy function_call requires name",
		},
		{
			name:     "tool_choice of the wrong JSON type",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"tool_choice":123}`,
			wantText: "invalid Chat tool_choice",
		},
		{
			name:     "tool_choice and legacy function_call together",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"tool_choice":"auto","function_call":{"name":"lookup"}}`,
			wantText: "tool_choice and legacy function_call cannot both be converted",
		},
		{
			name:     "web_search_options.user_location of the wrong JSON type",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"web_search_options":{"user_location":123}}`,
			wantText: "invalid web_search_options.user_location",
		},
		{
			// A number too large for float64 passes the request decode, because
			// the schema is kept as raw bytes, and fails when the tool pipeline
			// reads it. Each lane refuses it at its own boundary.
			name:     "function schema that is not decodable JSON",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":1e999}}]}`,
			wantText: "tools[0].",
		},
		{
			// The choice count reaches the Responses compatibility converter
			// only where a route names it: an advanced-custom channel converts
			// the Chat body itself, while TextHelper's validator reads the model
			// and not n, so the body arrives intact and the converter refuses it.
			name:     "more than one choice on a Responses compatibility route",
			payload:  `{"model":"fixture-model","n":2,"messages":[{"role":"user","content":"hi"}]}`,
			wantText: "n>1 is not supported in responses compatibility mode",
			lanes:    []int{constant.ChannelTypeAdvancedCustom},
		},
	} {
		for _, channelType := range chatLanes(tc.lanes) {
			t.Run(tc.name+"/"+constant.ChannelTypeNames[channelType], func(t *testing.T) {
				assertChatClientInputError(t, prepareChatRequestError(t, channelType, tc.payload), tc.wantText)
			})
		}
	}
}

// chatLanes is the channel types a row runs on: the row's own list when it
// names one, every lane whose adaptor converts a Chat body otherwise.
func chatLanes(narrowed []int) []int {
	if len(narrowed) > 0 {
		return narrowed
	}
	return convertedChatLanes
}

// An image the client embedded as base64 is bytes only the body holds, so a
// body whose bytes are not base64 is the client's mistake. Every lane that
// resolves it must say so: the same request must not answer 400 on one channel
// and 500 on another merely because of which channel it was routed to.
func TestTextHelperInlineImageThatIsNotBase64Answers400OnEveryLane(t *testing.T) {
	service.InitHttpClient()
	previousDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousDisable })

	payload := `{"model":"fixture-model","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,!!!notbase64"}}]}]}`

	answers := make(map[int]*types.NewAPIError, len(convertedChatLanes))
	for _, channelType := range convertedChatLanes {
		t.Run(constant.ChannelTypeNames[channelType], func(t *testing.T) {
			apiErr := prepareChatRequestError(t, channelType, payload)
			assertChatClientInputError(t, apiErr, "failed to decode base64 data")
			answers[channelType] = apiErr
		})
	}

	require.Equal(t, len(convertedChatLanes), len(answers))
	assert.Equal(t, answers[convertedChatLanes[0]].StatusCode, answers[convertedChatLanes[1]].StatusCode,
		"the same client body must answer the same status on every lane")
	assert.Equal(t, answers[convertedChatLanes[0]].ToOpenAIError().Type, answers[convertedChatLanes[1]].ToOpenAIError().Type,
		"the same client body must answer the same error type on every lane")
}

// The Gemini converter reads more client members while it builds its body: the
// extra body object with every shape it checks inside that object, the
// arguments an assistant turn replays for a call the client recorded, and it
// decodes a markdown data URL itself. It also refuses an image MIME type it
// cannot accept, while the Anthropic converter does none of that; the base64
// read failure both lanes share is the row above.
//
// The extra body checks are listed one by one because the same block also holds
// a failure this side owns, the marshal of the image config the host assembles.
func TestTextHelperChatGeminiInputErrorsAnswer400(t *testing.T) {
	service.InitHttpClient()
	previousDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousDisable })

	for _, tc := range []struct {
		name     string
		payload  string
		wantText string
	}{
		{
			name:     "extra body that is not an object",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"extra_body":[1]}`,
			wantText: "invalid extra body",
		},
		{
			name:     "camelCase thinkingConfig instead of thinking_config",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinkingConfig":{}}}}`,
			wantText: "extra_body.google.thinkingConfig is not supported",
		},
		{
			name:     "camelCase thinkingBudget instead of thinking_budget",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinking_config":{"thinkingBudget":1}}}}`,
			wantText: "extra_body.google.thinking_config.thinkingBudget is not supported",
		},
		{
			name:     "thinking_budget that is not an integer",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinking_config":{"thinking_budget":"big"}}}}`,
			wantText: "extra_body.google.thinking_config.thinking_budget must be an integer",
		},
		{
			name:     "include_thoughts that is not a boolean",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinking_config":{"include_thoughts":"yes"}}}}`,
			wantText: "extra_body.google.thinking_config.include_thoughts must be a boolean",
		},
		{
			name:     "thinking_level that is not a string",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinking_config":{"thinking_level":5}}}}`,
			wantText: "extra_body.google.thinking_config.thinking_level must be a string",
		},
		{
			name:     "camelCase imageConfig instead of image_config",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"imageConfig":{}}}}`,
			wantText: "extra_body.google.imageConfig is not supported",
		},
		{
			name:     "camelCase aspectRatio instead of aspect_ratio",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"image_config":{"aspectRatio":"1:1"}}}}`,
			wantText: "extra_body.google.image_config.aspectRatio is not supported",
		},
		{
			name:     "camelCase imageSize instead of image_size",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"image_config":{"imageSize":"2K"}}}}`,
			wantText: "extra_body.google.image_config.imageSize is not supported",
		},
		{
			name: "replayed tool call with arguments that are not JSON",
			payload: `{"model":"fixture-model","messages":[{"role":"user","content":"hi"},` +
				`{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{bad"}}]}]}`,
			wantText: "invalid arguments for function lookup",
		},
		{
			// The data URL carries no ;base64 marker, so the resolver decodes the
			// payload instead of trusting the header and reports the failure.
			name:     "markdown data URL whose payload is not base64",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":"see ![a](data:image/png,broken)"}]}`,
			wantText: "decode markdown base64 image data failed",
		},
		{
			name:     "inline image whose declared type Gemini does not accept",
			payload:  `{"model":"fixture-model","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/svg+xml;base64,PHN2Zy8+"}}]}]}`,
			wantText: "mime type is not supported by Gemini",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertChatClientInputError(t, prepareChatRequestError(t, constant.ChannelTypeGemini, tc.payload), tc.wantText)
		})
	}
}

// assertChatClientInputError reads the answer the handler returns for a body it
// refused, in both frames a client can read it in.
func assertChatClientInputError(t *testing.T, apiErr *types.NewAPIError, wantText string) {
	t.Helper()
	require.NotNil(t, apiErr, "the request must be refused before any channel is contacted")
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, clientInputErrorType, apiErr.ToOpenAIError().Type,
		"an OpenAI client reads a request error")
	assert.Equal(t, clientInputErrorType, apiErr.ToClaudeError().Type,
		"a Claude client reads a type Anthropic defines")
	assert.Contains(t, apiErr.Error(), wantText)
	assert.True(t, types.IsSkipRetryError(apiErr),
		"the same client body fails the same way on every channel")
}

// convertedChatLanes are the channel types whose adaptor converts a Chat body
// into its own request type: Anthropic converts to Messages and Gemini to
// generateContent. A native Chat channel forwards the client's bytes untouched,
// so no converter can reject them there and nothing would be under test.
//
// An advanced-custom channel converts too, but only through the route its
// settings declare, so each row that needs that lane names it in its own lanes
// field and newChatContext installs the route for it.
var convertedChatLanes = []int{
	constant.ChannelTypeAnthropic,
	constant.ChannelTypeGemini,
}

// The contrast that keeps the classification honest: a body every lane can read
// is carried all the way to the channel, so a failure from there is the
// upstream's and keeps its own status and its retry. The upstream is a real test
// server that answers 500, and the request drives TextHelper, so the chain under
// test includes DoRequest. A converter-only funnel never sends anything, which
// is why a closed-port address proves nothing.
func TestReadableChatBodyUpstreamFailureStaysUpstream(t *testing.T) {
	service.InitHttpClient()
	previousDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousDisable })
	// The settlement write needs the batch path; a direct database write would
	// fault with no initialised store.
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	for _, channelType := range convertedChatLanes {
		t.Run(constant.ChannelTypeNames[channelType], func(t *testing.T) {
			var hits int
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":{"message":"fixture upstream failure","type":"server_error"}}`)
			}))
			t.Cleanup(upstream.Close)

			c := newChatContext(t, channelType, upstream.URL)
			request := &dto.GeneralOpenAIRequest{Model: "fixture-model", Messages: []dto.Message{{Role: "user", Content: "hi"}}}
			info := relaycommon.GenRelayInfoOpenAI(c, request)

			apiErr := TextHelper(c, info)

			require.Equal(t, 1, hits, "a readable body must reach the channel instead of being refused here")
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode,
				"an upstream failure keeps the status the upstream answered with")
			assert.NotEqual(t, clientInputErrorType, apiErr.ToOpenAIError().Type,
				"the upstream's failure is not the client's request")
			assert.False(t, types.IsSkipRetryError(apiErr),
				"an upstream failure stays retryable, so the classification is not blanket-applied")
			assert.Equal(t, "retry", service.DecideRelayRetry(c, apiErr, 3).Action,
				"the retry decision reads the same classification")
		})
	}
}

// prepareChatRequestError runs one request through the production handler and
// returns the error it refused with, or nil when the request reached a channel.
func prepareChatRequestError(t *testing.T, channelType int, payload string) *types.NewAPIError {
	t.Helper()
	c := newChatContext(t, channelType, "http://127.0.0.1:1")

	var request dto.GeneralOpenAIRequest
	require.NoError(t, common.UnmarshalJsonStr(payload, &request))
	info := relaycommon.GenRelayInfoOpenAI(c, &request)
	return TextHelper(c, info)
}

// newChatContext builds the request and channel metadata TextHelper reads,
// pointed at upstreamURL.
func newChatContext(t *testing.T, channelType int, upstreamURL string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelId, 7200+channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstreamURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, channelKeyFor(channelType))
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "fixture-model")
	// The advanced-custom row needs a route that names the Responses
	// compatibility converter; the adaptor refuses a channel with no route at
	// all before any body is read, which would prove nothing about the converter.
	if channelType == constant.ChannelTypeAdvancedCustom {
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
			AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
				IncomingPath: "/v1/chat/completions",
				UpstreamPath: "/v1/responses",
				Converter:    relayconvert.ConverterOpenAIChatToOpenAIResponses,
			}}},
		})
	}
	return c
}
