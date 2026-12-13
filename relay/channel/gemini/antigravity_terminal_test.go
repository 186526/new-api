package gemini_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relay/channel/antigravity"
	"github.com/QuantumNous/new-api/relay/channel/vertex"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// geminiFilteredFrame reproduces what the Antigravity credential returned on
// 2026-11-29 when its content filter replaced a whole request: one frame with a
// candidate holding the refusal text, and neither finishReason nor usageMetadata.
const geminiFilteredFrame = `{"candidates":[{"content":{"role":"model","parts":[{"text":"This request was blocked by Gemini's filters."}]}}],"modelVersion":"gemini-4-hydrogen"}`

// chatFramesWithFinishReason applies the predicate a calling proxy applies: a
// chunk counts as terminal when one of its choices carries a finish_reason that
// exists, is not null, and is not empty.
func chatFramesWithFinishReason(t *testing.T, body string) []string {
	t.Helper()
	finished := make([]string, 0, 1)
	for line := range strings.SplitSeq(body, "\n") {
		payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		for _, choice := range gjson.Get(payload, "choices").Array() {
			reason := choice.Get("finish_reason")
			if reason.Exists() && reason.Type != gjson.Null && reason.String() != "" {
				finished = append(finished, payload)
				break
			}
		}
	}
	return finished
}

// TestAntigravityChatStreamKeepsTheRefusalWithoutATerminalFrame drives the
// Antigravity adaptor's own streaming entry point, so the envelope unwrapping
// the adaptor does before the shared Gemini handler runs is part of the case.
// The body is the one-frame answer the content filter replaced: HTTP 200, a
// candidate with the refusal text, and neither finishReason nor usageMetadata.
// The refusal reaches the client, and nothing closes the turn the upstream
// never finished: no chunk carries finish_reason and no [DONE] is written,
// because a calling proxy reads that as an answer that ended normally.
func TestAntigravityChatStreamKeepsTheRefusalWithoutATerminalFrame(t *testing.T) {
	upstream := "data: {\"response\":" + geminiFilteredFrame + ",\"traceId\":\"trace-1\",\"metadata\":{}}\n\n" +
		"data: [DONE]\n\n"

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-4-hydrogen",
		},
	}

	adaptor := &antigravity.Adaptor{}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}
	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr)

	var content strings.Builder
	for _, frame := range chatFrames(t, recorder.Body.String()) {
		content.WriteString(gjson.Get(frame, "choices.0.delta.content").String())
	}
	assert.Contains(t, content.String(), "This request was blocked by Gemini's filters.")

	assert.Empty(t, chatFramesWithFinishReason(t, recorder.Body.String()),
		"the truncated Antigravity stream must not carry finish_reason: %s", recorder.Body.String())
	assert.NotContains(t, recorder.Body.String(), "[DONE]")

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, string(relaycommon.ResponseOutcomeIncomplete), info.StreamStatus.ResponseOutcome())
}

// TestVertexChatStreamKeepsTheRefusalWithoutATerminalFrame covers the third
// channel on the same handler. It rests on shared-handler reasoning only: no
// Vertex frame has been captured against a real upstream, so the body below is
// the Gemini frame shape the handler parses.
func TestVertexChatStreamKeepsTheRefusalWithoutATerminalFrame(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-2.5-flash",
		},
	}

	upstream := "data: " + geminiFilteredFrame + "\n\n" + "data: [DONE]\n\n"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}

	adaptor := &vertex.Adaptor{RequestMode: vertex.RequestModeGemini}
	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr)

	var content strings.Builder
	for _, frame := range chatFrames(t, recorder.Body.String()) {
		content.WriteString(gjson.Get(frame, "choices.0.delta.content").String())
	}
	assert.Contains(t, content.String(), "This request was blocked by Gemini's filters.")

	assert.Empty(t, chatFramesWithFinishReason(t, recorder.Body.String()),
		"the truncated Vertex stream must not carry finish_reason: %s", recorder.Body.String())
	assert.NotContains(t, recorder.Body.String(), "[DONE]")

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, string(relaycommon.ResponseOutcomeIncomplete), info.StreamStatus.ResponseOutcome())
}

// chatFrames returns the SSE JSON documents of a recorder body.
func chatFrames(t *testing.T, body string) []string {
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
