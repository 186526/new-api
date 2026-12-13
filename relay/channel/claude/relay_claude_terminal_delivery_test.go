package claude

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// claudeStreamPrefix is the event sequence before the answer, written the way
// the Anthropic upstream writes it.
func claudeStreamPrefix() string {
	return claudeEvent("message_start", `{"type":"message_start","message":{"id":"msg-1","model":"claude-opus-4-8","usage":{"input_tokens":9,"output_tokens":0}}}`)
}

// claudeStreamFooter is the terminal sequence: the message_delta that names the
// stop reason and the message_stop that ends the protocol.
func claudeStreamFooter(stopReason string) string {
	return claudeEvent("message_delta", fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":4}}`, stopReason)) +
		claudeEvent("message_stop", `{"type":"message_stop"}`)
}

// hangupWriter delivers every frame to the recorder and cancels the request
// once the frame holding the terminal payload was flushed. The cancel lives in
// Flush because FlushWriter reads the request context before it flushes, so a
// cancel issued inside Write would fail the terminal frame itself.
type hangupWriter struct {
	gin.ResponseWriter
	cancel          context.CancelFunc
	terminalPayload string
	pending         bool
	canceled        bool
}

func (w *hangupWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.terminalPayload) {
		w.pending = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *hangupWriter) WriteString(s string) (int, error) {
	if strings.Contains(s, w.terminalPayload) {
		w.pending = true
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *hangupWriter) Flush() {
	w.ResponseWriter.Flush()
	if w.pending && !w.canceled {
		w.canceled = true
		w.cancel()
	}
}

// claudeTerminalStream is what the client reads after a hangup on the event
// that names the stop reason.
func claudeTerminalStream() string {
	return claudeStreamPrefix() +
		claudeTextChunk("the whole answer") +
		claudeStreamFooter("end_turn")
}

// newHangupStreamContext runs ClaudeStreamHandler on a stub upstream with the
// writer the test supplies.
func newHangupStreamContext(t *testing.T, format types.RelayFormat, stream string, terminalPayload string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *relaycommon.StreamStatus, *types.NewAPIError, *dto.Usage) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
	c.Writer = &hangupWriter{ResponseWriter: c.Writer, cancel: cancel, terminalPayload: terminalPayload}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: format,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	info.SetEstimatePromptTokens(10)
	usage, apiErr := ClaudeStreamHandler(c, resp, info)
	return recorder, info, info.StreamStatus, apiErr, usage
}

// claudeTerminalPayload is the text the writer of each format writes for the
// frame that ends the answer. The hangup fires on the flush of that frame, so a
// format whose marker never matches would never hang up and the test would
// pass without exercising the delivery at all.
func claudeTerminalPayload(format types.RelayFormat) string {
	switch format {
	case types.RelayFormatGemini:
		return `"finishReason":"STOP"`
	case types.RelayFormatOpenAI:
		return `"finish_reason":"stop"`
	default:
		return `"stop_reason":"end_turn"`
	}
}

// TestClaudeStreamHandlerDoesNotFailATerminalFrameItDelivered covers the client
// that reads the event naming the stop reason and then closes the connection.
// The writes the handler still owes it fail, but the answer was delivered, so
// the handler must report a success: a failure here refunds the request.
func TestClaudeStreamHandlerDoesNotFailATerminalFrameItDelivered(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI, types.RelayFormatGemini} {
		t.Run(string(format), func(t *testing.T) {
			_, _, status, apiErr, usage := newHangupStreamContext(t, format, claudeTerminalStream(), claudeTerminalPayload(format))

			assert.Nil(t, apiErr, "the terminal frame reached the client, so the stream is a success")
			require.NotNil(t, usage, "a delivered answer reports its usage")
			assert.Positive(t, usage.TotalTokens)
			assert.True(t, status.DeliveredTerminal(),
				"the client read the frame ending the answer, so the delivery is recorded")
		})
	}
}

// TestClaudeStreamHandlerDoesNotCallARefusedTerminalDelivered is the counter-case
// of the same events: the writer refuses every frame, so nothing reached the
// client and no format may claim a delivery. Each of the three formats writes the
// terminal through its own path, and all three must report the failed write so
// the controller refunds the request it could not answer.
func TestClaudeStreamHandlerDoesNotCallARefusedTerminalDelivered(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI, types.RelayFormatGemini} {
		t.Run(string(format), func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			previousTimeout := constant.StreamingTimeout
			constant.StreamingTimeout = 30
			t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			c.Writer = &rejectedWriter{ResponseWriter: c.Writer}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(claudeTerminalStream())),
			}
			info := &relaycommon.RelayInfo{
				RelayFormat: format,
				IsStream:    true,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
			}
			info.SetEstimatePromptTokens(10)

			_, apiErr := ClaudeStreamHandler(c, resp, info)

			require.NotNil(t, apiErr, "a refused terminal write reaches the controller")
			assert.True(t, types.IsSkipRetryError(apiErr))
			assert.Zero(t, recorder.Body.Len(), "the client received nothing")
			assert.False(t, info.StreamStatus.DeliveredTerminal(),
				"a refused write is not a delivery, whatever format asked for it")
			assert.False(t, info.StreamStatus.Complete())
			assert.True(t, info.StreamStatus.HandlingFailed())
		})
	}
}

// bedrockEventStream is the Claude event sequence the Bedrock invocation stream
// delivers, one HandleStreamResponseData call per event.
func bedrockEventStream() []string {
	return []string{
		`{"type":"message_start","message":{"id":"msg-1","model":"claude-opus-4-8","usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the whole answer"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
	}
}

// TestClaudeEventHelperDoesNotFailATerminalFrameItDelivered drives the Bedrock
// invocation stream pattern: the caller runs HandleStreamResponseData once per
// event and has no scanner callback, so the helper itself has to tell a write
// failure past the delivered answer from one that cut it short. The client hangs
// up as the event naming the stop reason is flushed; the message_stop write that
// follows fails, and the helper must report no error.
func TestClaudeEventHelperDoesNotFailATerminalFrameItDelivered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
	c.Writer = &hangupWriter{ResponseWriter: c.Writer, cancel: cancel, terminalPayload: `"stop_reason":"end_turn"`}

	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
		// awsStreamHandler creates the status this lane records its events in;
		// the test hands it over the way that function does.
		StreamStatus: relaycommon.NewStreamStatus(),
	}
	info.SetEstimatePromptTokens(10)
	claudeInfo := &ClaudeResponseInfo{ResponseId: "msg-1", Created: 1, Model: "claude-opus-4-8", Usage: &dto.Usage{}}

	for i, event := range bedrockEventStream() {
		require.Nil(t, HandleStreamResponseData(c, info, claudeInfo, event, nil),
			"event %d must not fail after the client read the answer", i)
	}

	assert.True(t, c.Writer.(*hangupWriter).canceled, "the client hung up after reading the stop reason")
	assert.True(t, info.StreamStatus.DeliveredTerminal())
}

// TestClaudeStreamHandlerStopsWhenEveryWriteIsRefused keeps the ordinary broken
// stream: the client is gone from the first write on, so the stream fails.
func TestClaudeStreamHandlerStopsWhenEveryWriteIsRefused(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	var stream strings.Builder
	for range 200 {
		stream.WriteString(claudeTextChunk(strings.Repeat("z", 1000)))
	}
	stream.WriteString(claudeStreamFooter("end_turn"))

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Writer = &rejectedWriter{ResponseWriter: c.Writer}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream.String())),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	info.SetEstimatePromptTokens(10)

	_, apiErr := ClaudeStreamHandler(c, resp, info)

	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
}

// rejectedWriter refuses every write while still flushing.
type rejectedWriter struct {
	gin.ResponseWriter
}

func (w *rejectedWriter) Write([]byte) (int, error) { return 0, errClientGone }

func (w *rejectedWriter) WriteString(string) (int, error) { return 0, errClientGone }
