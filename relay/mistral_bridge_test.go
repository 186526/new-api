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
// Both tests drive the real handler and the real bridge writer against a real
// *mistral.Adaptor, so the client's answer is converted by the production code
// rather than by a stand-in.

const mistralBridgeModel = "mistral-large-latest"

const mistralBridgeChatAnswer = `{"id":"chatcmpl_1","object":"chat.completion","model":"` + mistralBridgeModel + `","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`

// mistralBridgeUpstream answers one chat completions request and records the
// path and body the adaptor sent.
type mistralBridgeUpstream struct {
	server *httptest.Server
	path   string
	body   string
}

func newMistralBridgeUpstream(t *testing.T) *mistralBridgeUpstream {
	t.Helper()
	upstream := &mistralBridgeUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		upstream.path = r.URL.Path
		upstream.body = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, mistralBridgeChatAnswer)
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
