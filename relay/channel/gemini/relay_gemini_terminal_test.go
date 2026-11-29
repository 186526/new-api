package gemini

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// geminiFilterBlockedFrame is the frame Antigravity answered with when its
// content filter replaced a whole request: HTTP 200, one frame, a candidate
// holding the refusal text, and neither finishReason nor usageMetadata. A
// client that requires a chunk carrying finish_reason reads that as a stream
// cut short.
const geminiFilterBlockedFrame = `{"candidates":[{"content":{"role":"model","parts":[{"text":"This request was blocked by Gemini's filters."}]}}]}`

// geminiNormalStopFrame is the last frame of a normal Antigravity answer.
const geminiNormalStopFrame = `{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11},"modelVersion":"gemini-4-hydrogen"}`

func newGeminiChatStreamCase(t *testing.T, format types.RelayFormat) (*gin.Context, *relaycommon.RelayInfo, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		RelayFormat: format,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-4-hydrogen",
		},
	}
	return c, info, recorder
}

// geminiChatStreamFrames reads the recorder body the way an SSE client does:
// one JSON document per data line, [DONE] excluded.
func geminiChatStreamFrames(t *testing.T, body string) []string {
	t.Helper()
	frames := make([]string, 0)
	for line := range strings.SplitSeq(body, "\n") {
		payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		frames = append(frames, payload)
	}
	return frames
}

// geminiChatFinishedFrames applies the predicate a calling proxy applies: a
// chunk counts as terminal when one of its choices carries a finish_reason that
// exists, is not null, and is not empty.
func geminiChatFinishedFrames(frames []string) []string {
	finished := make([]string, 0, 1)
	for _, frame := range frames {
		for _, choice := range gjson.Get(frame, "choices").Array() {
			reason := choice.Get("finish_reason")
			if reason.Exists() && reason.Type != gjson.Null && reason.String() != "" {
				finished = append(finished, frame)
				break
			}
		}
	}
	return finished
}

func geminiChatStreamBody(frames ...string) *http.Response {
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: ")
		body.WriteString(frame)
		body.WriteString("\n\n")
	}
	body.WriteString("data: [DONE]\n\n")
	return &http.Response{Body: io.NopCloser(strings.NewReader(body.String()))}
}

// TestGeminiChatStreamHandlerEndsWithFinishReason covers the shapes an upstream
// answer takes, all through the stateless handler the chat relay runs.
func TestGeminiChatStreamHandlerEndsWithFinishReason(t *testing.T) {
	tests := []struct {
		name             string
		frames           []string
		wantFinishReason string
		// wantFrames pins the whole frame count, so a run that emits the
		// terminal chunk twice fails here rather than passing on the last frame.
		wantFrames int
	}{
		{
			name:             "content filter replaced the whole answer",
			frames:           []string{geminiFilterBlockedFrame},
			wantFinishReason: types.FinishReasonStop,
			// start chunk, the filtered frame, the terminal chunk.
			wantFrames: 3,
		},
		{
			name: "content then end without a finish reason",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"Partial answer"}]}}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"text":" that stopped early."}]}}]}`,
			},
			wantFinishReason: types.FinishReasonStop,
			wantFrames:       4,
		},
		{
			name: "STOP frame carries the finish reason itself",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}`,
				geminiNormalStopFrame,
			},
			wantFinishReason: types.FinishReasonStop,
			// start chunk, the text frame, the STOP frame; no extra terminal.
			wantFrames: 3,
		},
		{
			name: "max output tokens",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"Cut off"}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11}}`,
			},
			wantFinishReason: types.FinishReasonLength,
			wantFrames:       2,
		},
		{
			name: "safety block",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"SAFETY"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":0,"totalTokenCount":9}}`,
			},
			wantFinishReason: types.FinishReasonContentFilter,
			wantFrames:       2,
		},
		{
			name: "usage only frame",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}`,
				`{"candidates":[],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11}}`,
			},
			wantFinishReason: types.FinishReasonStop,
			wantFrames:       4,
		},
		{
			name: "tool call then STOP",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"q":"x"}}}]}}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11}}`,
			},
			wantFinishReason: types.FinishReasonToolCalls,
			// start chunk (carrying the call), the call frame, the STOP frame.
			wantFrames: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
			_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(tt.frames...))
			require.Nil(t, apiErr)

			frames := geminiChatStreamFrames(t, recorder.Body.String())
			require.Len(t, frames, tt.wantFrames, "frames: %v", frames)
			finished := geminiChatFinishedFrames(frames)
			require.Len(t, finished, 1, "frames carrying finish_reason: %v", frames)
			// The terminal chunk comes last; an earlier one would mean the
			// stream carried two.
			assert.Equal(t, frames[len(frames)-1], finished[0])
			assert.Equal(t, tt.wantFinishReason, gjson.Get(finished[0], "choices.0.finish_reason").String(), finished[0])
		})
	}
}

// TestGeminiChatStreamHandlerTerminalChunkCarriesUsage keeps the usage on the
// terminal chunk, so the client reads it there and no empty-choices usage block
// follows.
func TestGeminiChatStreamHandlerTerminalChunkCarriesUsage(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
	info.SetEstimatePromptTokens(12)
	_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(geminiFilterBlockedFrame))
	require.Nil(t, apiErr)

	frames := geminiChatStreamFrames(t, recorder.Body.String())
	require.NotEmpty(t, frames)
	terminal := frames[len(frames)-1]
	assert.Equal(t, types.FinishReasonStop, gjson.Get(terminal, "choices.0.finish_reason").String())
	assert.False(t, gjson.Get(terminal, "choices.0.delta.content").Exists())
	// The filtered frame carries no usageMetadata, so the handler estimates the
	// prompt tokens; the terminal chunk is where the client reads them, and no
	// empty-choices usage block follows it.
	assert.Equal(t, int64(12), gjson.Get(terminal, "usage.prompt_tokens").Int(), terminal)
	assert.Positive(t, gjson.Get(terminal, "usage.completion_tokens").Int(), terminal)

	// Every frame before the terminal one still carries a choice.
	for _, frame := range frames[:len(frames)-1] {
		assert.NotZero(t, gjson.Get(frame, "choices.#").Int(), frame)
	}
}

// TestGeminiChatStreamHandlerKeepsAssistantText guards the terminal chunk from
// replacing the answer: the refusal text the upstream sent must still reach the
// client.
func TestGeminiChatStreamHandlerKeepsAssistantText(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
	_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(geminiFilterBlockedFrame))
	require.Nil(t, apiErr)

	var text strings.Builder
	for _, frame := range geminiChatStreamFrames(t, recorder.Body.String()) {
		text.WriteString(gjson.Get(frame, "choices.0.delta.content").String())
	}
	assert.Equal(t, "This request was blocked by Gemini's filters.", text.String())
}

// TestGeminiChatStreamHandlerSkipsChatTerminalChunkForClaude pins the format
// split: a Claude client ends on message_delta.delta.stop_reason, so the handler
// must not add an OpenAI chat terminal chunk.
func TestGeminiChatStreamHandlerSkipsChatTerminalChunkForClaude(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatClaude)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}

	_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(geminiFilterBlockedFrame))
	require.Nil(t, apiErr)

	var stopReasons []string
	events := make([]string, 0)
	for line := range strings.SplitSeq(recorder.Body.String(), "\n") {
		line = strings.TrimSpace(line)
		if event, ok := strings.CutPrefix(line, "event:"); ok {
			events = append(events, strings.TrimSpace(event))
			continue
		}
		payload, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		assert.NotEqual(t, "chat.completion.chunk", gjson.Get(payload, "object").String(), payload)
		if reason := gjson.Get(payload, "delta.stop_reason"); reason.Exists() && reason.String() != "" {
			stopReasons = append(stopReasons, reason.String())
		}
	}

	require.Contains(t, events, "message_start")
	require.Contains(t, events, "message_stop")
	require.Len(t, stopReasons, 1)
	assert.Equal(t, "end_turn", stopReasons[0])
}
