package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bridgedResponsesPayload is the Responses document a client sends to a Custom
// channel. The bridge converts it into a chat body before the OpenAI adaptor
// sends it.
func bridgedResponsesPayload() []byte {
	return []byte(`{"model":"test-model","stream":true,"input":"hello"}`)
}

// bridgedChatStreamServer answers with one chat completions stream, the native
// format the bridge converts back into Responses events. The pause after
// reading the body lets the transport's body-written callback land before the
// response reaches doRequest, as it does against an upstream that takes longer
// to answer than to read.
func bridgedChatStreamServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.Contains(t, string(body), `"messages"`,
			"the bridge must convert the Responses body into the channel's chat one")
		time.Sleep(5 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"test-model","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
}

// newBridgedResponsesContext builds the context a /v1/responses attempt runs on
// a Custom channel. The client body is recorded exactly as GetRequestBody does,
// so the release point sees the same anchors a live request has.
func newBridgedResponsesContext(t *testing.T, payload []byte, baseURL string) (*gin.Context, common.BodyStorage, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(payload)))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeCustom)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, baseURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "test-model")
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	return c, storage, recorder
}

// TestBridgedResponsesStreamKeepsTheClientBody drives a Custom channel's
// /v1/responses stream through ResponsesHelper with the heartbeat on. The
// bridge rewrites RelayMode to RelayModeChatCompletions, the Custom channel's
// ApiType falls back to APITypeOpenAI, and the heartbeat commits the response,
// so every condition the release point tests held on this lane before the
// bridge check existed. The client body must still be readable afterwards: the
// bridge writer converts the answer, so a commit there is not proof the client
// reads the upstream's own frames.
func TestBridgedResponsesStreamKeepsTheClientBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	settings := operation_setting.GetGeneralSetting()
	previousPing := settings.PingIntervalEnabled
	settings.PingIntervalEnabled = true
	t.Cleanup(func() { settings.PingIntervalEnabled = previousPing })

	payload := bridgedResponsesPayload()
	upstream := bridgedChatStreamServer(t)
	defer upstream.Close()

	c, storage, recorder := newBridgedResponsesContext(t, payload, upstream.URL)

	request := &dto.OpenAIResponsesRequest{
		Model:  "test-model",
		Stream: lo.ToPtr(true),
		Input:  json.RawMessage(`"hello"`),
	}
	info := relaycommon.GenRelayInfoResponses(c, request)
	require.Nil(t, ResponsesHelper(c, info), "the bridged request must finish")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "response.",
		"the client asked for Responses and must read Responses events")
	assert.NotContains(t, recorder.Body.String(), "chat.completion.chunk",
		"the channel's own chat frames must not reach a Responses client")
	assert.Equal(t, types.RelayFormat(types.RelayFormatOpenAIResponses), info.ProtocolBridgeApplied,
		"the attempt must have gone through the bridge; without it this test proves nothing")

	kept, err := storage.Bytes()
	require.NoError(t, err, "a bridged lane must keep the client body readable after the answer")
	assert.Equal(t, payload, kept)

	viaContext, err := common.GetBodyStorage(c)
	require.NoError(t, err, "the context must still resolve the client body")
	assert.Equal(t, common.BodyStorage(storage), viaContext)
}
