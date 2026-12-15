package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// upstreamUsageOnlyChunk is the chunk an upstream sends under include_usage
// after the answer's own last chunk: no choices, the numbers alone.
func upstreamUsageOnlyChunk(prompt, completion, total int) string {
	return openAIEvent(`{"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[],"usage":{"prompt_tokens":` +
		strconv.Itoa(prompt) + `,"completion_tokens":` + strconv.Itoa(completion) + `,"total_tokens":` + strconv.Itoa(total) + `}}`)
}

// upstreamConcludingChunkWithUsage is a chunk that both ends the answer and
// carries the numbers.
func upstreamConcludingChunkWithUsage(prompt, completion, total int) string {
	return openAIEvent(`{"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":` +
		strconv.Itoa(prompt) + `,"completion_tokens":` + strconv.Itoa(completion) + `,"total_tokens":` + strconv.Itoa(total) + `}}`)
}

// runStreamingAttempt drives OaiStreamHandler over the given upstream stream.
// includeUsage is what the Chat lane decided from the client's own
// stream_options; bridge marks the attempt as one the protocol bridge converts
// into a Gemini answer.
func runStreamingAttempt(t *testing.T, stream string, includeUsage, bridge bool) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat:           types.RelayFormatOpenAI,
		IsStream:              true,
		ShouldIncludeUsage:    includeUsage,
		ChannelMeta:           &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
		ProtocolBridgeApplied: "",
	}
	if bridge {
		info.ProtocolBridgeApplied = types.RelayFormatGemini
	}
	// The estimate is what the bridge used to report when it never saw usage.
	// It is deliberately distinct from every number the upstream sends, so a
	// frame carrying it is recognisable.
	info.SetEstimatePromptTokens(6)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}

	_, apiErr := OaiStreamHandler(c, info, resp)
	require.Nil(t, apiErr, "the attempt must finish: %s", recorder.Body.String())
	return recorder
}

// TestBridgeKeepsTheUpstreamUsageOnTheHeldBackChunk covers the chunk the Chat
// lane holds back and forwards at the end. For a client that did not ask for
// usage, the lane strips the numbers from that chunk before writing it, which
// left the Gemini bridge nothing to report. The bridge rebuilds its own frames
// from the usage instead of forwarding these chunks, so the numbers have to
// survive the strip.
func TestBridgeKeepsTheUpstreamUsageOnTheHeldBackChunk(t *testing.T) {
	stream := openAITextChunk("the answer") + upstreamConcludingChunkWithUsage(41, 7, 48) + openAIEvent("[DONE]")

	bridgeRecorder := runStreamingAttempt(t, stream, false, true)
	assert.Contains(t, bridgeRecorder.Body.String(), `"completion_tokens":7`,
		"the bridge decodes the usage, so the numbers must reach it")
	assert.Contains(t, bridgeRecorder.Body.String(), `"prompt_tokens":41`)

	plainRecorder := runStreamingAttempt(t, stream, false, false)
	assert.NotContains(t, plainRecorder.Body.String(), `"usage"`,
		"a chat client that did not ask for usage must still read none")
	assert.Contains(t, plainRecorder.Body.String(), `"finish_reason":"stop"`,
		"the conclusion the same chunk carried must still reach that client")
}

// TestBridgeKeepsTheUsageOnlyTrailingChunk covers the chunk an upstream sends
// after the answer ended: no choices, the numbers alone. It is not a conclusion,
// so the Chat lane drops it for a client that never asked for usage. The bridge
// is that client's decoder, and this chunk is where the upstream reports what
// the request cost.
func TestBridgeKeepsTheUsageOnlyTrailingChunk(t *testing.T) {
	stream := openAITextChunk("the answer") + openAITerminalChunk("stop") + upstreamUsageOnlyChunk(52, 9, 61) + openAIEvent("[DONE]")

	bridgeRecorder := runStreamingAttempt(t, stream, false, true)
	assert.Contains(t, bridgeRecorder.Body.String(), `"prompt_tokens":52`,
		"the usage-only chunk must reach the bridge decoder")
	assert.Contains(t, bridgeRecorder.Body.String(), `"completion_tokens":9`)

	plainRecorder := runStreamingAttempt(t, stream, false, false)
	assert.NotContains(t, plainRecorder.Body.String(), `"prompt_tokens":52`,
		"a chat client that did not ask for usage must still read none")
}

// TestBridgeThatDecodesUsageReportsTheUpstreamNumbersNotTheEstimate is the
// boundary the change turns on: the numbers the decoder receives are the
// upstream's, not the relay's request estimate. A decoder that received the
// estimate instead would be indistinguishable from a fabricated report, which
// is the defect this mission exists to remove.
func TestBridgeThatDecodesUsageReportsTheUpstreamNumbersNotTheEstimate(t *testing.T) {
	stream := openAITextChunk("the answer") + openAITerminalChunk("stop") + upstreamUsageOnlyChunk(52, 9, 61) + openAIEvent("[DONE]")

	recorder := runStreamingAttempt(t, stream, false, true)

	assert.Contains(t, recorder.Body.String(), `"prompt_tokens":52`)
	assert.NotContains(t, recorder.Body.String(), `"prompt_tokens":6`,
		"the request estimate must not stand in for the upstream's report")
}
