package relay

import (
	"encoding/json"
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
