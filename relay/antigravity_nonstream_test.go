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
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Antigravity upstream answers every request as an SSE stream. A client
// that sent stream:false must still receive one JSON document on each of the
// three entry points, not the frames the upstream wrote.
func TestAntigravityNonStreamEntrypointsReturnJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	const modelName = "gemini-4-hydrogen-medium"
	const upstream = "data: " + `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"pong"}]}}],"usageMetadata":{"promptTokenCount":38,"candidatesTokenCount":1,"totalTokenCount":39},"modelVersion":"gemini-4-hydrogen"}}` + "\n\n" +
		"data: " + `{"response":{"candidates":[{"content":{"role":"model","parts":[{"thoughtSignature":"signature","text":""}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":38,"candidatesTokenCount":1,"totalTokenCount":39},"modelVersion":"gemini-4-hydrogen"}}` + "\n\n"

	entries := []struct {
		name    string
		path    string
		format  types.RelayFormat
		request func() dto.Request
		relay   func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	}{
		{
			name:   "/v1/chat/completions",
			path:   "/v1/chat/completions",
			format: types.RelayFormatOpenAI,
			request: func() dto.Request {
				return &dto.GeneralOpenAIRequest{
					Model:    modelName,
					Stream:   common.GetPointer(false),
					Messages: []dto.Message{{Role: "user", Content: "ping"}},
				}
			},
			relay: TextHelper,
		},
		{
			name:   "/v1/messages",
			path:   "/v1/messages",
			format: types.RelayFormatClaude,
			request: func() dto.Request {
				return &dto.ClaudeRequest{
					Model:    modelName,
					Messages: []dto.ClaudeMessage{{Role: "user", Content: "ping"}},
				}
			},
			relay: ClaudeHelper,
		},
		{
			name:   "/v1beta/models/{model}:generateContent",
			path:   "/v1beta/models/" + modelName + ":generateContent",
			format: types.RelayFormatGemini,
			request: func() dto.Request {
				return &dto.GeminiChatRequest{
					Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}},
				}
			},
			relay: GeminiHelper,
		},
	}

	for _, entry := range entries {
		t.Run(entry.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Content-Disposition", "attachment")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, upstream)
			}))
			defer server.Close()

			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, entry.path, nil)
			ctx.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeAntigravity)
			common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(ctx, constant.ContextKeyOriginalModel, modelName)
			common.SetContextKey(ctx, constant.ContextKeyChannelKey, `{"access_token":"test-access","refresh_token":"test-refresh","project_id":"test-project","expired":"2099-01-01T00:00:00Z"}`)

			info, err := relaycommon.GenRelayInfo(ctx, entry.format, entry.request(), nil)
			require.NoError(t, err)
			require.False(t, info.IsStream, "a stream:false request must not start as a stream")
			require.Nil(t, entry.relay(ctx, info))
			require.False(t, info.IsStream, "the Antigravity media type must not raise the client's stream flag")

			body := recorder.Body.Bytes()
			assert.True(t, json.Valid(body), "client received a non-JSON body: %q", string(body))
			assert.NotContains(t, string(body), "data: ")
			assert.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
			assert.Empty(t, recorder.Header().Get("Content-Disposition"))
			assert.Contains(t, string(body), "pong")
		})
	}
}

// antigravityGroundedUpstream splits one grounded answer over two frames, the
// way the upstream streams it: the text in the first, the finishReason and the
// grounding metadata for the whole answer in the second.
const antigravityGroundedUpstream = "data: " + `{"response":{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"pong"}]}}],"modelVersion":"gemini-4-hydrogen"}}` + "\n\n" +
	"data: " + `{"response":{"candidates":[{"index":0,"content":{"parts":[{"text":" from the docs"}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["pong docs"],"groundingChunks":[{"web":{"uri":"https://docs.example/pong","title":"Pong docs"}}],"groundingSupports":[{"segment":{"partIndex":0,"startIndex":0,"endIndex":4,"text":"pong"},"groundingChunkIndices":[0]}]}}],"usageMetadata":{"promptTokenCount":38,"candidatesTokenCount":3,"totalTokenCount":41}}}` + "\n\n"

func antigravityGroundedServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, antigravityGroundedUpstream)
	}))
}

func newAntigravityRelayContext(t *testing.T, recorder *httptest.ResponseRecorder, path string, server *httptest.Server, modelName string, format types.RelayFormat, request dto.Request) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeAntigravity)
	common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, server.URL)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, modelName)
	common.SetContextKey(ctx, constant.ContextKeyChannelKey, `{"access_token":"test-access","refresh_token":"test-refresh","project_id":"test-project","expired":"2099-01-01T00:00:00Z"}`)
	info, err := relaycommon.GenRelayInfo(ctx, format, request, nil)
	require.NoError(t, err)
	return ctx, info
}

// settlementReplay records what the handler settled, so a test can tell
// "settled at zero" from "never settled at all". Refunds are recorded by the
// embedded recorder the package's other billing tests use.
type settlementReplay struct {
	*recordingBillingSettler
	settleCalls  int
	settledQuota int
}

func (s *settlementReplay) Settle(actualQuota int) error {
	s.settleCalls++
	s.settledQuota = actualQuota
	return nil
}

var _ relaycommon.BillingSettler = (*settlementReplay)(nil)

// A grounded non-streaming answer keeps the citations the upstream sent on a
// later frame, and the grounding that produced them is billed.
func TestAntigravityNonStreamAnswerKeepsGroundingCitations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	const modelName = "gemini-4-hydrogen-medium"
	server := antigravityGroundedServer(t)
	defer server.Close()

	recorder := httptest.NewRecorder()
	request := &dto.GeneralOpenAIRequest{
		Model:    modelName,
		Stream:   common.GetPointer(false),
		Messages: []dto.Message{{Role: "user", Content: "ping"}},
	}
	ctx, info := newAntigravityRelayContext(t, recorder, "/v1/chat/completions", server, modelName, types.RelayFormatOpenAI, request)
	// Price the model the way the controller's price helper would, so a
	// delivered answer is billed a positive amount rather than zero.
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	settler := &settlementReplay{recordingBillingSettler: &recordingBillingSettler{quota: 120}}
	info.Billing = settler

	require.Nil(t, TextHelper(ctx, info))

	require.Equal(t, 1, settler.settleCalls, "a delivered answer is settled exactly once")
	require.Positive(t, settler.settledQuota, "the answer and its grounding are charged")
	require.False(t, settler.refunded, "a delivered answer is not refunded")

	body := recorder.Body.Bytes()
	require.True(t, json.Valid(body), "client received a non-JSON body: %q", string(body))

	var response struct {
		Choices []struct {
			Message struct {
				Content     string          `json:"content"`
				Annotations json.RawMessage `json:"annotations"`
			} `json:"message"`
		} `json:"choices"`
	}
	require.NoError(t, json.Unmarshal(body, &response))
	require.Len(t, response.Choices, 1)
	assert.Equal(t, "pong from the docs", response.Choices[0].Message.Content, "the split answer is joined")
	assert.Contains(t, string(response.Choices[0].Message.Annotations), "url_citation")
	assert.Contains(t, string(response.Choices[0].Message.Annotations), "https://docs.example/pong")

	require.NotNil(t, info.ResponsesUsageInfo)
	googleSearch := info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolGoogleSearch]
	require.NotNil(t, googleSearch, "grounding is billed as a hosted Google Search")
	assert.Equal(t, 1, googleSearch.CallCount, "one distinct search query")
	groundedPrompt := info.ResponsesUsageInfo.BuiltInTools[relaycommon.GoogleSearchGroundedPromptTool]
	require.NotNil(t, groundedPrompt)
	assert.Equal(t, 1, groundedPrompt.CallCount)
}

// A thought that arrives on one frame and two text parts that arrive on the
// next stay three parts, and the citation the second frame writes against its
// own position reaches the client. The merge used to join alpha and beta,
// which moved beta and left its citation pointing at text it does not quote,
// so the converter dropped it.
func TestAntigravityNonStreamKeepsCitationsOfASecondFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	const upstream = "data: " + `{"response":{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"thinking","thought":true,"thoughtSignature":"sig"}]}}]}}` + "\n\n" +
		"data: " + `{"response":{"candidates":[{"index":0,"content":{"parts":[{"text":"alpha"},{"text":"beta"}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["beta docs"],"groundingChunks":[{"web":{"uri":"https://beta.example","title":"Beta docs"}}],"groundingSupports":[{"segment":{"partIndex":1,"startIndex":0,"endIndex":4,"text":"beta"},"groundingChunkIndices":[0]}]}},{"index":1,"content":{"parts":[{"text":"other!"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"totalTokenCount":14}}}` + "\n\n" +
		"data: [DONE]\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, upstream)
	}))
	defer server.Close()

	const modelName = "gemini-4-hydrogen-medium"
	recorder := httptest.NewRecorder()
	request := &dto.GeneralOpenAIRequest{
		Model:    modelName,
		Stream:   common.GetPointer(false),
		Messages: []dto.Message{{Role: "user", Content: "ping"}},
	}
	ctx, info := newAntigravityRelayContext(t, recorder, "/v1/chat/completions", server, modelName, types.RelayFormatOpenAI, request)
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.Billing = &settlementReplay{recordingBillingSettler: &recordingBillingSettler{quota: 120}}

	require.Nil(t, TextHelper(ctx, info))

	var response struct {
		Choices []struct {
			Message struct {
				Content          string          `json:"content"`
				ReasoningContent *string         `json:"reasoning_content"`
				Annotations      json.RawMessage `json:"annotations"`
			} `json:"message"`
		} `json:"choices"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Choices, 2, "both choices reach the client")
	assert.Equal(t, "alphabeta", response.Choices[0].Message.Content)
	require.NotNil(t, response.Choices[0].Message.ReasoningContent)
	assert.Equal(t, "thinking", *response.Choices[0].Message.ReasoningContent)
	assert.Equal(t, "other!", response.Choices[1].Message.Content)
	assert.Contains(t, string(response.Choices[0].Message.Annotations), "https://beta.example",
		"the citation of the second frame follows the part it quotes")
}

// The Claude entry point reads the same grounding through the conversion and
// answers with citations on the content block.
func TestAntigravityNonStreamClaudeAnswerKeepsGroundingCitations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	const modelName = "claude-sonnet-5-5"
	server := antigravityGroundedServer(t)
	defer server.Close()

	recorder := httptest.NewRecorder()
	request := &dto.ClaudeRequest{
		Model:    modelName,
		Messages: []dto.ClaudeMessage{{Role: "user", Content: "ping"}},
	}
	ctx, info := newAntigravityRelayContext(t, recorder, "/v1/messages", server, modelName, types.RelayFormatClaude, request)

	require.Nil(t, ClaudeHelper(ctx, info))

	body := recorder.Body.String()
	assert.True(t, json.Valid([]byte(body)), "client received a non-JSON body: %q", body)
	assert.Contains(t, body, "citations", "the Claude answer carries citations")
	assert.Contains(t, body, "https://docs.example/pong")
	assert.Contains(t, body, "pong from the docs")
}

// A stream that delivered part of its answer and then lost a frame is still
// billed for what the client read: the handler settles once and does not
// refund, the client reads exactly one error frame, and the consume log records
// the request as an error. This is the replay of the reviewer's first finding
// through the real handler and the real settlement path.
func TestAntigravityStreamKeepsTheErrorOfAPartlyDeliveredAnswer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	const upstream = "data: " + `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}}` + "\n\n" +
		"data: " + `{"response":{"candidates":[` + "\n\n" +
		"data: [DONE]\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, upstream)
	}))
	defer server.Close()

	const modelName = "gemini-4-hydrogen-medium"
	recorder := httptest.NewRecorder()
	request := &dto.GeneralOpenAIRequest{
		Model:    modelName,
		Stream:   common.GetPointer(true),
		Messages: []dto.Message{{Role: "user", Content: "ping"}},
	}
	ctx, info := newAntigravityRelayContext(t, recorder, "/v1/chat/completions", server, modelName, types.RelayFormatOpenAI, request)
	require.True(t, info.IsStream, "the client asked for a stream")
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	settler := &settlementReplay{recordingBillingSettler: &recordingBillingSettler{quota: 120}}
	info.Billing = settler

	require.Nil(t, TextHelper(ctx, info), "the delivered prefix is billed, not reported as a failed request")

	assert.Equal(t, 1, settler.settleCalls, "the delivered prefix is settled exactly once")
	assert.Positive(t, settler.settledQuota, "the answer the client read is charged")
	assert.False(t, settler.refunded, "a delivered answer is not refunded")

	body := recorder.Body.String()
	assert.Contains(t, body, "hello", "the frame before the corruption reaches the client")
	assert.Equal(t, 1, strings.Count(body, `data: {"error"`), "the client reads exactly one error frame")
	assert.Contains(t, body, "invalid frame", "the error frame names the corruption")
	assert.NotContains(t, body, `"finish_reason":"stop"`, "a failed stream does not end on a success conclusion")
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"), "one terminal closes the failed stream")
	errorAt := strings.LastIndex(body, `data: {"error"`)
	require.GreaterOrEqual(t, errorAt, 0)
	assert.NotContains(t, strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(body[errorAt:]), "data: [DONE]")), "\n\n",
		"the client reads the error as the last frame of the answer, followed only by its terminal")

	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.ResponseFailed(), "the stream is marked failed")
	streamStatus := service.GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"].(map[string]any)
	assert.Equal(t, "error", streamStatus["status"], "the consume log counts the request as an error")
}

// The heartbeat is held back until the first frame is known good. Without that
// hold the keepalive commits a 200 and writes a ping before the look-ahead
// reads a frame, so a stream whose only frame is unreadable reaches the client
// as a successful start instead of the 502 it is.
func TestAntigravityStreamHoldsTheHeartbeatUntilTheFirstFrameIsRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := operation_setting.GetGeneralSetting()
	previousEnabled, previousSeconds := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = true, 1
	t.Cleanup(func() {
		settings.PingIntervalEnabled, settings.PingIntervalSeconds = previousEnabled, previousSeconds
	})
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: "+`{"response":{"candidates":[`+"\n\n"+"data: [DONE]\n\n")
	}))
	defer server.Close()

	const modelName = "gemini-4-hydrogen-medium"
	recorder := httptest.NewRecorder()
	request := &dto.GeneralOpenAIRequest{
		Model:    modelName,
		Stream:   common.GetPointer(true),
		Messages: []dto.Message{{Role: "user", Content: "ping"}},
	}
	ctx, info := newAntigravityRelayContext(t, recorder, "/v1/chat/completions", server, modelName, types.RelayFormatOpenAI, request)

	apiErr := TextHelper(ctx, info)
	require.NotNil(t, apiErr, "a stream whose only frame is unreadable produced nothing")
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.NotContains(t, recorder.Body.String(), ": PING",
		"the heartbeat must not commit the response before the first frame is validated")
	assert.Empty(t, recorder.Body.String(), "no chunk reaches the client")
}

// An answer whose only frames are unreadable produced nothing, so the handler
// fails the request and the pre-consumed quota is refunded instead of settled.
func TestAntigravityNonStreamRefundsACorruptUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: "+`{"response":{"candidates":[`+"\n\n"+"data: [DONE]\n\n")
	}))
	defer server.Close()

	const modelName = "gemini-4-hydrogen-medium"
	request := &dto.GeneralOpenAIRequest{
		Model:    modelName,
		Stream:   common.GetPointer(false),
		Messages: []dto.Message{{Role: "user", Content: "ping"}},
	}
	ctx, info := newAntigravityRelayContext(t, httptest.NewRecorder(), "/v1/chat/completions", server, modelName, types.RelayFormatOpenAI, request)
	settler := &settlementReplay{recordingBillingSettler: &recordingBillingSettler{quota: 120}}
	info.Billing = settler

	apiErr := TextHelper(ctx, info)
	require.NotNil(t, apiErr, "a body with no readable frame is a failure")
	assert.Zero(t, settler.settleCalls, "nothing was delivered, so nothing is settled")

	RefundFailedRequestBilling(ctx, info, apiErr)
	assert.True(t, settler.refunded, "the pre-consumed quota is returned")
}

// A stream whose only data frame is [DONE] states an empty completion itself.
// The client reads one terminal chunk and one [DONE], the request settles once
// at zero, and none of the reserved quota is refunded or charged. This is the
// behaviour that separates such a stream from one that wrote no frame at all.
func TestAntigravityStreamSettlesAnEmptyCompletionAtZero(t *testing.T) {
	gin.SetMode(gin.TestMode)
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	const modelName = "gemini-4-hydrogen-medium"
	recorder := httptest.NewRecorder()
	request := &dto.GeneralOpenAIRequest{
		Model:    modelName,
		Stream:   common.GetPointer(true),
		Messages: []dto.Message{{Role: "user", Content: "ping"}},
	}
	ctx, info := newAntigravityRelayContext(t, recorder, "/v1/chat/completions", server, modelName, types.RelayFormatOpenAI, request)
	require.True(t, info.IsStream)
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	settler := &settlementReplay{recordingBillingSettler: &recordingBillingSettler{quota: 120}}
	info.Billing = settler

	require.Nil(t, TextHelper(ctx, info), "an empty completion the upstream stated is not a failed request")

	body := recorder.Body.String()
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"), "the client reads exactly one terminal marker")
	assert.Equal(t, 1, strings.Count(body, `"finish_reason":"stop"`), "the empty answer is closed once")
	assert.Equal(t, 1, settler.settleCalls, "the empty answer settles once")
	assert.Zero(t, settler.settledQuota, "an answer with no usage is billed nothing")
	assert.False(t, settler.refunded, "an empty completion is not refunded")
}

// An upstream that accepts the request and closes without writing one data
// frame answered nothing. The request fails before any byte reaches the client,
// so nothing settles and the pre-consumed quota goes back through the refund
// path the controller uses for a failed attempt.
func TestAntigravityStreamRefusesAStreamThatWroteNoFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	const modelName = "gemini-4-hydrogen-medium"
	recorder := httptest.NewRecorder()
	request := &dto.GeneralOpenAIRequest{
		Model:    modelName,
		Stream:   common.GetPointer(true),
		Messages: []dto.Message{{Role: "user", Content: "ping"}},
	}
	ctx, info := newAntigravityRelayContext(t, recorder, "/v1/chat/completions", server, modelName, types.RelayFormatOpenAI, request)
	settler := &settlementReplay{recordingBillingSettler: &recordingBillingSettler{quota: 120}}
	info.Billing = settler

	apiErr := TextHelper(ctx, info)
	require.NotNil(t, apiErr, "a stream that wrote no frame produced nothing")
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Empty(t, recorder.Body.String(), "no fabricated terminal reaches the client")
	assert.Zero(t, settler.settleCalls, "nothing was answered, so nothing settles")

	RefundFailedRequestBilling(ctx, info, apiErr)
	assert.True(t, settler.refunded, "the pre-consumed quota is returned")
}
