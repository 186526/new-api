package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	openaichannel "github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The bridge only covers a direction LegacyEndpointSupportFor leaves false. The
// fixtures below use channels on which that holds:
//
//   - SiliconFlow serves only chat through its own converter, so a Responses
//     request is bridged to a chat body and the answer back to Responses.
//   - Moonshot serves chat, Responses and Messages itself, so the bridge takes
//     only the Gemini direction.
//   - xAI serves chat and Responses, so Claude and Gemini are bridged.
//
// Anthropic, Gemini and OpenAI serve all four directions on their own, which is
// why the handler tests in handler_endpoint_reject_test.go assert that the
// bridge leaves them alone.

const bridgeModel = "Qwen/Qwen3-8B"

// nativeChatResponse is one complete chat completions answer.
const nativeChatResponse = `{"id":"chatcmpl_1","object":"chat.completion","model":"Qwen/Qwen3-8B","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`

// nativeChatStream is a chat completions event stream with its [DONE] marker.
const nativeChatStream = `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n" +
	`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"ok"}}]}` + "\n\n" +
	`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
	"data: [DONE]\n\n"

// bridgeTestContext builds the context and relay info the bridge reads, and the
// recorder the client's answer lands in.
func bridgeTestContext(t *testing.T, channelType int, inbound types.RelayFormat, model string) (*gin.Context, *relaycommon.RelayInfo, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	c.Request.Header.Set("Content-Type", "application/json")

	info := &relaycommon.RelayInfo{
		OriginModelName: model,
		RequestURLPath:  "/v1/chat/completions",
		RelayFormat:     inbound,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       channelType,
			ChannelBaseUrl:    "https://upstream.invalid",
			ApiKey:            "fixture-key",
			UpstreamModelName: model,
		},
	}
	return c, info, recorder
}

// writeNativeChatAnswer writes a chat completions answer through the OpenAI
// adaptor's own response handler, which is the handler the SiliconFlow adaptor
// delegates to.
func writeNativeChatAnswer(t *testing.T, c *gin.Context, info *relaycommon.RelayInfo, body string, stream bool) {
	t.Helper()
	contentType := "application/json"
	if stream {
		contentType = "text/event-stream"
	}
	info.IsStream = stream
	httpResponse := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	adaptor := &openaichannel.Adaptor{}
	_, apiErr := adaptor.DoResponse(c, httpResponse, info)
	require.Nil(t, apiErr)
}

// TestProtocolBridgeConvertsTheNativeAnswerIntoTheInboundProtocol covers the
// response half: the SiliconFlow adaptor answers with chat completions, and a
// client that asked for Responses reads a Responses document.
func TestProtocolBridgeConvertsTheNativeAnswerIntoTheInboundProtocol(t *testing.T) {
	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	restore := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, restore, "SiliconFlow has no Responses converter, so the bridge must take over")

	writeNativeChatAnswer(t, c, info, nativeChatResponse, false)
	// The bridge buffers a whole document and converts it when the caller
	// restores the writer, which is what a handler's deferred restore does.
	restore()

	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.Contains(t, body, `"object":"response"`)
	assert.Contains(t, body, "ok")
	assert.NotContains(t, body, `"object":"chat.completion"`,
		"the chat envelope must not reach a client that asked for Responses")
	assert.Equal(t, string(types.RelayFormatOpenAIResponses), string(info.RelayFormat),
		"the bridge must restore the inbound format for the caller")
}

// TestProtocolBridgeConvertsTheNativeStreamIntoTheInboundProtocol covers the
// streaming half, frame by frame.
func TestProtocolBridgeConvertsTheNativeStreamIntoTheInboundProtocol(t *testing.T) {
	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	restore := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, restore)

	writeNativeChatAnswer(t, c, info, nativeChatStream, true)
	restore()

	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.Contains(t, body, "event: response.output_text.delta")
	assert.Contains(t, body, `"delta":"ok"`)
	assert.NotContains(t, body, "chat.completion.chunk",
		"a chat chunk must not reach a client that asked for Responses")
	assert.NotContains(t, body, "data: [DONE]",
		"the Responses protocol ends with its own event, not [DONE]")
}

// TestProtocolBridgePassesAFailedAnswerThrough keeps a refusal readable by the
// caller: the bridge must not rewrite the body or the status, because the error
// envelope belongs to the protocol the client speaks and the caller forwards it.
func TestProtocolBridgePassesAFailedAnswerThrough(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	restore := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, restore)
	bridge, ok := c.Writer.(*bridgeResponseWriter)
	require.True(t, ok)

	const refusal = `{"error":{"message":"slow down","type":"rate_limit_error"}}`
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(http.StatusTooManyRequests)
	_, _ = c.Writer.Write([]byte(refusal))

	assert.Equal(t, http.StatusTooManyRequests, bridge.status)
	assert.Equal(t, refusal, bridge.buffer.String(),
		"a failed answer is buffered verbatim, for the caller to forward")
	restore()
}

// TestProtocolBridgeDeclinesTheDirectionsItMustNotTake covers every reason the
// bridge steps aside.
func TestProtocolBridgeDeclinesTheDirectionsItMustNotTake(t *testing.T) {
	t.Run("switch off", func(t *testing.T) {
		settings := model_setting.GetGlobalSettings()
		previous := settings.ProtocolBridgeEnabled
		settings.ProtocolBridgeEnabled = false
		t.Cleanup(func() { settings.ProtocolBridgeEnabled = previous })

		c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses))
		assert.Equal(t, string(types.RelayFormatOpenAIResponses), string(info.RelayFormat), "a declined bridge changes nothing")
	})
	t.Run("global pass-through", func(t *testing.T) {
		settings := model_setting.GetGlobalSettings()
		previous := settings.PassThroughRequestEnabled
		settings.PassThroughRequestEnabled = true
		t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })

		c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses))
	})
	t.Run("channel pass-through", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
		info.ChannelSetting.PassThroughBodyEnabled = true
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses))
	})
	t.Run("direction the adaptor serves itself", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeMoonshot, types.RelayFormatClaude, "kimi-k2")
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatClaude),
			"Moonshot delegates Messages to the Claude adaptor")
		c, info, _ = bridgeTestContext(t, constant.ChannelTypeMoonshot, types.RelayFormatOpenAI, "kimi-k2")
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAI),
			"Chat is the format the Moonshot adaptor writes itself")
	})
	t.Run("channel without a native format", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeMokaAI, types.RelayFormatOpenAI, "m3e-base")
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAI))
	})
	t.Run("inbound already is the native format", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeGemini, types.RelayFormatGemini, "gemini-2.5-flash")
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatGemini))
	})
}

// TestBridgeTargetNamesTheNativeFormat proves the target the bridge converts to
// is the format the channel's adaptor writes, and that each listed direction is
// one the adaptor does not serve itself.
func TestBridgeTargetNamesTheNativeFormat(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType int
		inbound     types.RelayFormat
		want        types.RelayFormat
	}{
		{name: "siliconflow responses", channelType: constant.ChannelTypeSiliconFlow, inbound: types.RelayFormatOpenAIResponses, want: types.RelayFormatOpenAI},
		{name: "moonshot gemini", channelType: constant.ChannelTypeMoonshot, inbound: types.RelayFormatGemini, want: types.RelayFormatOpenAI},
		{name: "xai claude", channelType: constant.ChannelTypeXai, inbound: types.RelayFormatClaude, want: types.RelayFormatOpenAI},
		{name: "aws responses", channelType: constant.ChannelTypeAws, inbound: types.RelayFormatOpenAIResponses, want: types.RelayFormatClaude},
		{name: "vertex responses", channelType: constant.ChannelTypeVertexAi, inbound: types.RelayFormatOpenAIResponses, want: types.RelayFormatGemini},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, info, _ := bridgeTestContext(t, tc.channelType, tc.inbound, "model")
			native, ok := bridgeTarget(info, tc.inbound)
			assert.True(t, ok, "channel %d must bridge %s", tc.channelType, tc.inbound)
			assert.Equal(t, tc.want, native)
		})
	}
}

// TestBridgeRequestConvertsIntoTheAdaptorsOwnBody covers the request half: a chat
// request on an AWS channel leaves the bridge as a Messages body, which is what
// that channel's adaptor sends upstream. The Claude adaptor's own converter is
// the one that builds it.
func TestBridgeRequestConvertsIntoTheAdaptorsOwnBody(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeAws, types.RelayFormatOpenAIResponses, bridgeModel)
	request := &dto.OpenAIResponsesRequest{Model: bridgeModel, Input: []byte(`"ping"`)}

	converted, apiErr := bridgeRequest(c, info, &claude.Adaptor{}, types.RelayFormatOpenAIResponses, request)

	require.Nil(t, apiErr)
	claudeRequest, ok := converted.(*dto.ClaudeRequest)
	require.Truef(t, ok, "the adaptor's Messages converter must build the body, got %T", converted)
	require.Len(t, claudeRequest.Messages, 1)
	prompt, ok := claudeRequest.Messages[0].Content.([]dto.ClaudeMediaMessage)
	require.Truef(t, ok, "the user turn must be a text block, got %T", claudeRequest.Messages[0].Content)
	require.Len(t, prompt, 1)
	require.NotNil(t, prompt[0].Text)
	assert.Equal(t, "ping", *prompt[0].Text)
}

// TestBridgeRequestDeclinesForAServedDirection proves the caller keeps its own
// conversion: a nil result means the bridge did not touch the request.
func TestBridgeRequestDeclinesForAServedDirection(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeOpenAI, types.RelayFormatOpenAI, "gpt-4o")
	request := &dto.GeneralOpenAIRequest{Model: "gpt-4o", Messages: []dto.Message{{Role: "user", Content: "ping"}}}

	converted, apiErr := bridgeRequest(c, info, &openaichannel.Adaptor{}, types.RelayFormatOpenAI, request)

	assert.Nil(t, apiErr)
	assert.Nil(t, converted, "the adaptor's own Chat converter must stay on its existing path")
}

// TestBridgeSplitsAnEventStreamIntoWholeFrames proves the frame cutter only
// hands over a frame once its blank-line terminator arrived, so a payload split
// across two writes is never converted half-read.
func TestBridgeSplitsAnEventStreamIntoWholeFrames(t *testing.T) {
	frame, rest, ok := cutSSEFrame([]byte("data: one\n\ndata: two"))
	require.True(t, ok)
	assert.Equal(t, "data: one", string(frame))
	assert.Equal(t, "data: two", string(rest))

	_, _, ok = cutSSEFrame([]byte("data: one\n"))
	assert.False(t, ok, "a frame without its blank line is still incomplete")
}

// TestBridgeReadsEveryDataLineOfAFrame proves a multi-line frame keeps all of
// its payloads.
func TestBridgeReadsEveryDataLineOfAFrame(t *testing.T) {
	payloads := sseDataPayloads([]byte("event: x\ndata: {\"a\":1}\ndata: {\"b\":2}\n: keepalive"))
	assert.Equal(t, []string{`{"a":1}`, `{"b":2}`}, payloads)
}

// TestBridgedGeminiRequestReachesTheChannelsChatEndpoint runs the Gemini
// handler against a real chat-only adaptor and records the path the adaptor
// asked the upstream for. The bridge rewrites RelayMode and RequestURLPath
// before DoRequest, and this is the invariant the earlier round got wrong:
// installed afterwards, the adaptor receives the Gemini relay mode, which
// VolcEngine's GetRequestURL answers with "unsupported relay mode", and
// Moonshot's with a path that only looks right by accident.
func TestBridgedGeminiRequestReachesTheChannelsChatEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	for _, tc := range []struct {
		name        string
		channelType int
		wantPath    string
	}{
		{name: "moonshot", channelType: constant.ChannelTypeMoonshot, wantPath: "/v1/chat/completions"},
		{name: "volcengine", channelType: constant.ChannelTypeVolcEngine, wantPath: "/api/v3/chat/completions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type upstreamCall struct{ path, body string }
			calls := make(chan upstreamCall, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				calls <- upstreamCall{path: r.URL.Path, body: string(body)}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, nativeChatResponse)
			}))
			defer server.Close()

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/"+bridgeModel+":generateContent", nil)
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, bridgeModel)
			common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")

			request := &dto.GeminiChatRequest{
				Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}},
			}
			info := relaycommon.GenRelayInfoGemini(c, request)
			info.InitChannelMeta(c)
			info.RequestURLPath = c.Request.URL.Path

			require.Nil(t, GeminiHelper(c, info), "the bridged request must finish")

			call := <-calls
			assert.Equal(t, tc.wantPath, call.path,
				"the bridge must rewrite the URL before DoRequest, so the adaptor asks for its own chat endpoint")
			assert.Contains(t, call.body, `"messages"`, "the upstream must receive the channel's own chat body")
			assert.NotContains(t, call.body, `"contents"`)

			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"candidates"`,
				"the client asked for Gemini and must read Gemini frames")
		})
	}
}

// bridgingAdaptor is the Claude adaptor with DoRequest replaced by a recorder:
// AWS InvokeModel sends through the AWS SDK, so a real request cannot reach an
// httptest server, but the path the handler handed it is exactly what the
// ordering bug corrupted. DoResponse stays the Claude adaptor's own, so the
// bridged answer converts as it does in production.
type bridgingAdaptor struct {
	claude.Adaptor
	path  string
	relay int
}

func (a *bridgingAdaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return "https://upstream.invalid" + info.RequestURLPath, nil
}

func (a *bridgingAdaptor) DoRequest(_ *gin.Context, info *relaycommon.RelayInfo, _ io.Reader) (any, error) {
	a.path = info.RequestURLPath
	a.relay = info.RelayMode
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"id":"msg_1","type":"message","role":"assistant","model":"claude-3-5-sonnet","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`)),
	}, nil
}

// TestBridgedResponsesRequestReachesTheChannelsMessagesEndpoint runs the
// Responses handler on an AWS channel, whose adaptor serves Messages but not
// Responses, and asserts the relay info the adaptor sees at DoRequest is the
// Messages one. PrepareResponsesRequest converts the body and records the
// decision on ProtocolBridgeApplied; the handler has to install the bridge from
// that value before DoRequest.
func TestBridgedResponsesRequestReachesTheChannelsMessagesEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	adaptor := &bridgingAdaptor{}
	previous := adaptorFor
	adaptorFor = func(int) relaychannel.Adaptor { return adaptor }
	t.Cleanup(func() { adaptorFor = previous })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAws)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://upstream.invalid")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-3-5-sonnet")
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key|us-east-1")

	request := &dto.OpenAIResponsesRequest{Model: "claude-3-5-sonnet", Input: []byte(`"ping"`)}
	info := relaycommon.GenRelayInfoResponses(c, request)
	info.RequestURLPath = c.Request.URL.Path

	require.Nil(t, ResponsesHelper(c, info), "the bridged request must finish")

	assert.Equal(t, "/v1/messages", adaptor.path,
		"the bridge must rewrite the URL before DoRequest, so the adaptor asks for its own messages endpoint")
	assert.Equal(t, relayconstant.RelayModeChatCompletions, adaptor.relay)

	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.Contains(t, body, `"object":"response"`, "the client asked for Responses and must read a Responses document")
	assert.Contains(t, body, `"type":"output_text"`, "the Claude text block must arrive as a Responses output text")
	assert.NotContains(t, body, `"stop_reason"`, "the Claude envelope must not reach a Responses client")
}
