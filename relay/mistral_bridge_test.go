package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Mistral channel serves chat through its own converter, so Responses and
// Gemini are bridged onto a chat body. The bridged body is built from the
// converted chat request, never from the stored client body: on /v1/responses
// the storage holds a Responses document and on the Gemini path a Gemini one,
// and reading either as a chat request leaves no messages array to send.
//
// Bridge tests drive the real handler and writer against a Mistral adaptor, so
// the client's answer is converted by production code.

const mistralBridgeModel = "mistral-large-latest"

const mistralBridgeChatAnswer = `{"id":"chatcmpl_1","object":"chat.completion","model":"` + mistralBridgeModel + `","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`

// mistralBridgeUpstream answers one chat completions request and records the
// path and body the adaptor sent.
type mistralBridgeUpstream struct {
	server  *httptest.Server
	path    string
	body    string
	method  string
	headers http.Header
	calls   int
}

func newMistralBridgeUpstream(t *testing.T) *mistralBridgeUpstream {
	t.Helper()
	upstream := &mistralBridgeUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		upstream.path = r.URL.Path
		upstream.body = string(body)
		upstream.method = r.Method
		upstream.headers = r.Header.Clone()
		upstream.calls++
		w.Header().Set("Content-Type", "application/json")
		answer := mistralBridgeChatAnswer
		if r.URL.Path == "/v1/responses" {
			answer = `{"id":"resp_bridge","object":"response","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// newMistralBridgeContext builds the context a Mistral request reaches its
// handler with. The client body is stored the way the relay stores it, so a
// conversion that reads the client body sees the document the client sent.
func newMistralBridgeContext(t *testing.T, upstream *mistralBridgeUpstream, path, clientBody string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	c.Request.Header.Set("Content-Type", "application/json")

	storage, err := common.CreateBodyStorage([]byte(clientBody))
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	c.Set(common.KeyBodyStorage, storage)

	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMistral)
	common.SetContextKey(c, constant.ContextKeyChannelId, 4242)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.server.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "mstrl_test_key_123")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, mistralBridgeModel)
	c.Set(string(constant.ContextKeyChannelSetting), dto.ChannelSettings{MistralBillingLedger: "api"})
	return c, recorder
}

func mistralVibeResponsesSample(input string) (string, *dto.OpenAIResponsesRequest) {
	clientBody := `{"model":"` + mistralBridgeModel + `","metadata":{"call_source":"vibe_code"},"input":` + input + `}`
	request := &dto.OpenAIResponsesRequest{
		Model:    mistralBridgeModel,
		Metadata: []byte(`{"call_source":"vibe_code"}`),
		Input:    []byte(input),
	}
	return clientBody, request
}

func assertMistralToolTurn(t *testing.T, body string, callType string, hasUser bool) {
	t.Helper()
	var chat struct {
		Metadata map[string]string `json:"metadata"`
		Messages []dto.Message     `json:"messages"`
	}
	require.NoError(t, common.Unmarshal([]byte(body), &chat))
	assert.Equal(t, "vibe_code", chat.Metadata["call_source"])
	assert.Equal(t, callType, chat.Metadata["call_type"])
	messages := chat.Messages
	if hasUser {
		require.NotEmpty(t, messages)
		assert.Equal(t, "user", messages[0].Role)
		assert.Equal(t, "run tool", messages[0].Content)
		messages = messages[1:]
	} else {
		assert.NotContains(t, chat.Metadata, "message_id")
	}
	if callType == "secondary_call" {
		require.Len(t, messages, 2)
		assert.Equal(t, "assistant", messages[0].Role)
		calls := messages[0].ParseToolCalls()
		require.Len(t, calls, 1)
		assert.Equal(t, "lookup", calls[0].Function.Name)
		assert.JSONEq(t, `{"query":"one"}`, calls[0].Function.Arguments)
		assert.Equal(t, calls[0].ID, messages[1].ToolCallId)
		messages = messages[1:]
	}
	require.Len(t, messages, 1)
	assert.Equal(t, "tool", messages[0].Role)
	assert.NotEmpty(t, messages[0].ToolCallId)
	assert.Equal(t, "found it", messages[0].Content)
}

func TestBridgedResponsesMistralToolOutputs(t *testing.T) {
	const user = `{"type":"message","role":"user","content":[{"type":"input_text","text":"run tool"}]},`
	const call = `{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"query\":\"one\"}"},`
	const result = `{"type":"function_call_output","call_id":"call_1","output":"found it"}`
	for _, test := range []struct {
		name, items, wantCallType string
		hasUser                   bool
	}{
		{"paired after user", user + call + result, "secondary_call", true},
		{"orphan after user", user + result, "main_call", true},
		{"paired without user", call + result, "secondary_call", false},
		{"orphan without user", result, "main_call", false},
		{"missing function name", `{"type":"function_call","call_id":"call_1","arguments":"{}"},` + result, "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			bridgeTestBilling(t)
			upstream := newMistralBridgeUpstream(t)
			clientBody, request := mistralVibeResponsesSample("[" + test.items + "]")
			ctx, recorder := newMistralBridgeContext(t, upstream, "/v1/responses", clientBody)
			ctx.Request.Header.Set("User-Agent", constant.MistralVibeUserAgent)
			ctx.Set(string(constant.ContextKeyChannelSetting), dto.ChannelSettings{MistralBillingLedger: "vibe"})
			info := relaycommon.GenRelayInfoResponses(ctx, request)
			apiErr := ResponsesHelper(ctx, info)
			if test.wantCallType == "" {
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.Zero(t, upstream.calls)
				return
			}
			require.Nil(t, apiErr)
			assert.Equal(t, string(types.RelayFormatOpenAIResponses), string(info.ProtocolBridgeApplied))
			assert.Equal(t, 1, upstream.calls)
			assert.Equal(t, http.MethodPost, upstream.method)
			assert.Equal(t, "/v1/chat/completions", upstream.path)
			assert.Equal(t, constant.MistralVibeUserAgent, upstream.headers.Get("User-Agent"))
			assert.Equal(t, "Bearer mstrl_test_key_123", upstream.headers.Get("Authorization"))
			assert.Equal(t, "application/json", upstream.headers.Get("Content-Type"))
			assert.Equal(t, http.StatusOK, recorder.Code)
			assertMistralToolTurn(t, upstream.body, test.wantCallType, test.hasUser)
		})
	}
}

func TestMistralResponsesPassThroughKeepsClientBody(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newMistralBridgeUpstream(t)
	clientBody, request := mistralVibeResponsesSample(`[{"type":"function_call_output","call_id":"call_orphan","output":"literal client body"}]`)
	c, recorder := newMistralBridgeContext(t, upstream, "/v1/responses", clientBody)
	c.Request.Header.Set("User-Agent", constant.MistralVibeUserAgent)
	c.Set(string(constant.ContextKeyChannelSetting), dto.ChannelSettings{PassThroughBodyEnabled: true})
	info := relaycommon.GenRelayInfoResponses(c, request)

	apiErr := ResponsesHelper(c, info)
	require.Nil(t, apiErr, "pass-through Responses must bypass the Mistral chat converter")
	assert.Equal(t, "", string(info.ProtocolBridgeApplied))
	assert.Equal(t, 1, upstream.calls)
	assert.Equal(t, "/v1/responses", upstream.path)
	assert.Equal(t, clientBody, upstream.body)
	assert.Equal(t, constant.MistralVibeUserAgent, upstream.headers.Get("User-Agent"))
	assert.Equal(t, "Bearer mstrl_test_key_123", upstream.headers.Get("Authorization"))
	assert.Equal(t, http.StatusOK, recorder.Code)
}

// bridgeTestBilling keeps a finished request from touching the database: a test
// has none, so the charge is batched and the consume log is skipped.
func bridgeTestBilling(t *testing.T) {
	t.Helper()
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })
}

// TestBridgedResponsesRequestOnAMistralChannelSendsAChatBody covers the
// production failure: /v1/responses on a Mistral channel answered 400
// convert_request_failed with "unexpected end of JSON input", because the chat
// converter parsed the stored Responses document as a chat request.
func TestBridgedResponsesRequestOnAMistralChannelSendsAChatBody(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newMistralBridgeUpstream(t)

	clientBody := `{"model":"` + mistralBridgeModel + `","input":[{"role":"user","content":[{"type":"input_text","text":"ping"}]}]}`
	request := &dto.OpenAIResponsesRequest{
		Model: mistralBridgeModel,
		Input: []byte(`[{"role":"user","content":[{"type":"input_text","text":"ping"}]}]`),
	}
	c, recorder := newMistralBridgeContext(t, upstream, "/v1/responses", clientBody)
	info := relaycommon.GenRelayInfoResponses(c, request)

	apiErr := ResponsesHelper(c, info)
	require.Nil(t, apiErr, "a bridged Responses request must reach the channel's chat converter")
	assert.Equal(t, string(types.RelayFormatOpenAIResponses), string(info.ProtocolBridgeApplied),
		"the bridge must record that it took the attempt")

	assert.Equal(t, "/v1/chat/completions", upstream.path,
		"a bridged Responses request is sent to the chat endpoint the adaptor writes")
	assert.Contains(t, upstream.body, `"messages"`, "the upstream must receive a chat body")
	assert.NotContains(t, upstream.body, `"input"`, "the Responses input must not reach the upstream")
	assert.Contains(t, upstream.body, `"ping"`, "the converted messages must carry the client's text")

	answer := recorder.Body.String()
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, answer, `"object":"response"`,
		"the client asked for Responses and must read a Responses document")
	assert.Contains(t, answer, `"type":"output_text"`)
	assert.NotContains(t, answer, `"object":"chat.completion"`,
		"the chat answer must not reach a Responses client")
}

// TestBridgedGeminiRequestOnAMistralChannelSendsAChatBody covers the same
// failure on the Gemini entry: the stored body is a Gemini document, so a
// conversion that reads it finds no messages.
func TestBridgedGeminiRequestOnAMistralChannelSendsAChatBody(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newMistralBridgeUpstream(t)

	clientBody := `{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`
	request := &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}},
	}
	c, recorder := newMistralBridgeContext(t, upstream, "/v1beta/models/"+mistralBridgeModel+":generateContent", clientBody)
	info := relaycommon.GenRelayInfoGemini(c, request)

	apiErr := GeminiHelper(c, info)
	require.Nil(t, apiErr, "a bridged Gemini request must reach the channel's chat converter")
	assert.Equal(t, string(types.RelayFormatGemini), string(info.ProtocolBridgeApplied),
		"the bridge must record that it took the attempt")

	assert.Equal(t, "/v1/chat/completions", upstream.path,
		"a bridged Gemini request is sent to the chat endpoint the adaptor writes")
	assert.Contains(t, upstream.body, `"messages"`, "the upstream must receive a chat body")
	assert.NotContains(t, upstream.body, `"contents"`, "the Gemini contents must not reach the upstream")
	assert.Contains(t, upstream.body, `"ping"`, "the converted messages must carry the client's text")

	answer := recorder.Body.String()
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, answer, `"candidates"`,
		"the client asked for Gemini and must read Gemini frames")
	assert.NotContains(t, answer, `"object":"chat.completion"`,
		"the chat answer must not reach a Gemini client")
}
