package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const compactionChatModel = "mistral-large-latest"

const compactionChatSummary = "目标：修复登录超时。已改 relay/login.go:42。下一步补回归测试。"

func compactionChatAnswer() string {
	return `{"id":"chatcmpl_c1","object":"chat.completion","model":"` + compactionChatModel + `",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":"` + compactionChatSummary + `"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":120,"completion_tokens":30,"total_tokens":150}}`
}

type compactionUpstream struct {
	server *httptest.Server
	path   string
	body   string
	hits   int
	status int
	answer string
}

func newCompactionUpstream(t *testing.T) *compactionUpstream {
	t.Helper()
	upstream := &compactionUpstream{status: http.StatusOK, answer: compactionChatAnswer()}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		upstream.hits++
		upstream.path = r.URL.Path
		upstream.body = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(upstream.status)
		_, _ = io.WriteString(w, upstream.answer)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func newCompactionChatContext(t *testing.T, upstream *compactionUpstream, clientBody string, setting dto.ChannelSettings) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
	c.Request.Header.Set("Content-Type", "application/json")

	storage, err := common.CreateBodyStorage([]byte(clientBody))
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	c.Set(common.KeyBodyStorage, storage)

	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMistral)
	common.SetContextKey(c, constant.ContextKeyChannelId, 4242)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.server.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "mstrl_test_key_123")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, compactionChatModel)
	c.Set(string(constant.ContextKeyChannelSetting), setting)
	return c, recorder
}

func newCompactionChatRequest(input string) *dto.OpenAIResponsesCompactionRequest {
	return &dto.OpenAIResponsesCompactionRequest{
		Model: compactionChatModel,
		Input: json.RawMessage(input),
	}
}

func TestCompactionViaChatOnAMistralChannelAnswersACompactEnvelope(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newCompactionUpstream(t)

	clientBody := `{"model":"` + compactionChatModel + `","input":[{"role":"user","content":[{"type":"input_text","text":"帮我看下登录超时"}]}]}`
	request := newCompactionChatRequest(`[{"role":"user","content":[{"type":"input_text","text":"帮我看下登录超时"}]}]`)
	c, recorder := newCompactionChatContext(t, upstream, clientBody, dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
	info := relaycommon.GenRelayInfoResponsesCompaction(c, request)

	apiErr := ResponsesHelper(c, info)
	require.Nil(t, apiErr)

	assert.Equal(t, "/v1/chat/completions", upstream.path,
		"the fallback summarizes through the channel's chat endpoint")
	assert.Contains(t, upstream.body, `"messages"`)
	assert.Contains(t, upstream.body, "Summarize the conversation",
		"the summary instruction must lead the request")
	assert.Contains(t, upstream.body, "帮我看下登录超时",
		"the conversation must reach the upstream")
	assert.NotContains(t, upstream.body, `"input"`,
		"the Responses input must not reach a chat upstream")

	require.Equal(t, http.StatusOK, recorder.Code)
	var envelope struct {
		ID        string           `json:"id"`
		Object    string           `json:"object"`
		CreatedAt int64            `json:"created_at"`
		Output    []map[string]any `json:"output"`
		Usage     *dto.Usage       `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, "response.compaction", envelope.Object)
	assert.True(t, strings.HasPrefix(envelope.ID, "resp_"))
	assert.NotZero(t, envelope.CreatedAt)

	require.Len(t, envelope.Output, 2)
	message, compaction := envelope.Output[0], envelope.Output[1]
	assert.Equal(t, "message", message["type"], "the readable summary comes first")
	assert.Equal(t, "compaction", compaction["type"], "the compaction item comes last")
	assert.Equal(t, message["id"], compaction["id"], "both items share one id")

	encrypted, ok := compaction["encrypted_content"].(string)
	require.True(t, ok)
	decoded, ok := dto.DecodeCompactionContent(encrypted)
	require.True(t, ok)
	assert.Equal(t, compactionChatSummary, decoded)

	// The envelope reports the usage the chat call returned, not an estimate.
	require.NotNil(t, envelope.Usage)
	assert.Equal(t, 120, envelope.Usage.PromptTokens)
	assert.Equal(t, 30, envelope.Usage.CompletionTokens)
}

func TestCompactionViaChatRejectsMissingInput(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newCompactionUpstream(t)
	request := newCompactionChatRequest("")
	c, _ := newCompactionChatContext(t, upstream, `{"model":"`+compactionChatModel+`"}`, dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
	info := relaycommon.GenRelayInfoResponsesCompaction(c, request)

	apiErr := ResponsesHelper(c, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Zero(t, upstream.hits, "a request without input must not reach the upstream")
}

func TestCompactionStaysNativeByDefault(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newCompactionUpstream(t)
	request := newCompactionChatRequest(`[{"role":"user","content":"hi"}]`)
	c, _ := newCompactionChatContext(t, upstream, `{"model":"`+compactionChatModel+`","input":[{"role":"user","content":"hi"}]}`, dto.ChannelSettings{})
	info := relaycommon.GenRelayInfoResponsesCompaction(c, request)

	apiErr := ResponsesHelper(c, info)
	require.NotNil(t, apiErr, "a native channel without a compact endpoint keeps its refusal")
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Contains(t, apiErr.Error(), "unsupported endpoint")
	assert.Zero(t, upstream.hits, "the fallback must not run unless the channel opted in")
}

func TestCompactionViaChatSurfacesAnUpstreamFailure(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.status = http.StatusInternalServerError
	upstream.answer = `{"error":{"message":"upstream broke","type":"server_error"}}`

	request := newCompactionChatRequest(`[{"role":"user","content":"hi"}]`)
	c, _ := newCompactionChatContext(t, upstream, `{"model":"`+compactionChatModel+`","input":[{"role":"user","content":"hi"}]}`, dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
	info := relaycommon.GenRelayInfoResponsesCompaction(c, request)

	apiErr := ResponsesHelper(c, info)
	require.NotNil(t, apiErr, "an upstream failure must not be reported as a summary")
	require.Equal(t, 1, upstream.hits)
}

func TestCompactionViaChatRejectsAnEmptySummary(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.answer = `{"id":"chatcmpl_c2","object":"chat.completion","model":"` + compactionChatModel + `",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":0,"total_tokens":10}}`

	request := newCompactionChatRequest(`[{"role":"user","content":"hi"}]`)
	c, _ := newCompactionChatContext(t, upstream, `{"model":"`+compactionChatModel+`","input":[{"role":"user","content":"hi"}]}`, dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
	info := relaycommon.GenRelayInfoResponsesCompaction(c, request)

	apiErr := ResponsesHelper(c, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
}

func TestExpandResponsesInputReachesTheWebSocketUpstream(t *testing.T) {
	stored := dto.EncodeCompactionContent("WebSocket 上一轮的摘要")
	message := `{"type":"response.create","model":"` + compactionChatModel + `","input":[{"role":"user","content":"next question"},` +
		`{"type":"compaction","id":"cmp_1","encrypted_content":"` + stored + `"}]}`

	create, _, err := normalizeResponsesWSTestMessage([]byte(message))
	require.NoError(t, err)

	assert.NotContains(t, string(create.Body), "newapi:v1:",
		"the private blob must be expanded before the body is forwarded")
	assert.Contains(t, string(create.Body), "WebSocket 上一轮的摘要",
		"the forwarded body carries the summary as text")
	assert.Contains(t, string(create.Request.Input), "WebSocket 上一轮的摘要",
		"the typed request carries the same summary")
}

func TestExpandResponsesInputReachesTheChatUpstream(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newMistralBridgeUpstream(t)

	stored := dto.EncodeCompactionContent("上一轮压缩出来的摘要文本")
	clientBody := `{"model":"` + mistralBridgeModel + `","input":[{"role":"user","content":"next question"},` +
		`{"type":"compaction","id":"cmp_1","encrypted_content":"` + stored + `"}]}`
	c, recorder := newMistralBridgeContext(t, upstream, "/v1/responses", clientBody)

	// The validator is the entry every Responses request passes, and it is what
	// replaces the stored compaction item with its summary.
	request, err := helper.GetAndValidateResponsesRequest(c)
	require.NoError(t, err)
	info := relaycommon.GenRelayInfoResponses(c, request)

	apiErr := ResponsesHelper(c, info)
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, upstream.body, "上一轮压缩出来的摘要文本",
		"the summary must reach the upstream as text, not as a compaction item")
	assert.NotContains(t, upstream.body, "newapi:v1:",
		"the private blob must never reach an upstream")
}
