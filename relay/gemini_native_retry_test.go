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
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A failed attempt whose error carried an event-stream media type must not turn
// the request into a stream: the relay keeps one RelayInfo across retries, so
// the raised flag would make the next attempt build a streaming URL for a
// client that asked for one JSON document.
func TestGeminiFailedAttemptKeepsTheClientStreamMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	const modelName = "gemini-2.5-pro"
	const path = "/v1beta/models/" + modelName + ":generateContent"

	firstRequestURI := make(chan string, 1)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstRequestURI <- r.URL.RequestURI()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":{"code":502,"message":"upstream unavailable","status":"UNAVAILABLE"}}`)
	}))
	defer first.Close()

	secondRequestURI := make(chan string, 1)
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondRequestURI <- r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"pong"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"totalTokenCount":4}}`)
	}))
	defer second.Close()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
	common.SetContextKey(ctx, constant.ContextKeyChannelId, 1)
	common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, first.URL)
	common.SetContextKey(ctx, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, modelName)

	info := relaycommon.GenRelayInfoGemini(ctx, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}},
	})
	require.False(t, info.IsStream, "a generateContent request must not start as a stream")

	apiErr := GeminiHelper(ctx, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.False(t, info.IsStream, "an event-stream error answer must not raise the stream flag")
	assert.Zero(t, recorder.Body.Len(), "a failed attempt writes its error outside the handler")
	select {
	case uri := <-firstRequestURI:
		assert.Equal(t, path, uri)
	default:
		t.Fatal("no request reached the first upstream")
	}

	decision := service.DecideRelayRetry(ctx, apiErr, 1)
	require.Equal(t, "retry", decision.Action, "502 is retryable: %s", decision.Reason)

	// The retry loop keeps one RelayInfo and rewrites the channel keys of the
	// same context before the next attempt.
	common.SetContextKey(ctx, constant.ContextKeyChannelId, 2)
	common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, second.URL)
	recorder.Body.Reset()

	require.Nil(t, GeminiHelper(ctx, info))
	assert.False(t, info.IsStream)
	select {
	case uri := <-secondRequestURI:
		assert.Equal(t, path, uri, "the retried attempt must not ask the upstream for a stream")
	default:
		t.Fatal("no request reached the second upstream")
	}
	assert.Contains(t, recorder.Body.String(), "pong")
}
