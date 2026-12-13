package gemini_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// claudeStopFrameWriter delivers every frame up to and including the one
// carrying the Claude conclusion, then refuses every write after it, the way a
// client that read the answer and closed the connection behaves. The boundary
// is the flushed payload rather than a frame count, because an SSE event is
// rendered as several writes and becomes visible to the client only on flush.
type claudeStopFrameWriter struct {
	gin.ResponseWriter
	refusing bool
	pending  bool
}

func (w *claudeStopFrameWriter) Write(p []byte) (int, error) {
	if w.refusing {
		return 0, io.ErrClosedPipe
	}
	if strings.Contains(string(p), `"stop_reason":"`) {
		w.pending = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *claudeStopFrameWriter) WriteString(s string) (int, error) {
	if w.refusing {
		return 0, io.ErrClosedPipe
	}
	if strings.Contains(s, `"stop_reason":"`) {
		w.pending = true
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *claudeStopFrameWriter) Flush() {
	w.ResponseWriter.Flush()
	if w.pending {
		w.refusing = true
	}
}

// claudeChatStreamCase runs GeminiChatStreamHandler for a Claude client.
type claudeChatStreamCase struct {
	ctx      *gin.Context
	info     *relaycommon.RelayInfo
	recorder *httptest.ResponseRecorder
}

// newClaudeChatStreamCase drives the Gemini chat lane with a Claude client
// format. wrap installs the response writer the test supplies; nil leaves the
// recorder in place.
func newClaudeChatStreamCase(t *testing.T, wrap func(gin.ResponseWriter) gin.ResponseWriter, upstream string) (*claudeChatStreamCase, *types.NewAPIError) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	if wrap != nil {
		c.Writer = wrap(c.Writer)
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat:       types.RelayFormatClaude,
		IsStream:          true,
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone},
		ChannelMeta:       &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	info.SetEstimatePromptTokens(9)
	_, apiErr := gemini.GeminiChatStreamHandler(c, info, resp)
	return &claudeChatStreamCase{ctx: c, info: info, recorder: recorder}, apiErr
}

// charged reports whether the request was charged: the controller refunds only
// a request whose handler returned an error, so nothing refunded means charged.
func (s *claudeChatStreamCase) charged(apiErr *types.NewAPIError) bool {
	settler := &trackingBillingSettler{quota: 120}
	s.info.Billing = settler
	relay.RefundFailedRequestBilling(s.ctx, s.info, apiErr)
	return !settler.refunded
}

// claudeConclusionUpstream is a native Gemini answer whose STOP frame arrives
// after a text frame, so the conversion has to emit message_delta and
// message_stop after the answer.
func claudeConclusionUpstream() string {
	return geminiChatUpstream(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"the whole answer"}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":4,"totalTokenCount":13}}`,
	)
}

// TestGeminiChatStreamClaudeTerminalFrameIsCharged covers the Gemini chat lane
// serving a Claude client: the conclusion that client reads is the
// message_delta.delta.stop_reason the conversion emits, not the finish_reason of
// the chat chunk the conversion reads. The delivery mark must therefore follow
// the write of that converted frame. Without it, a failed message_stop write is
// reported as a failure and refunds an answer the client already read.
func TestGeminiChatStreamClaudeTerminalFrameIsCharged(t *testing.T) {
	c2, apiErr := newClaudeChatStreamCase(t, func(w gin.ResponseWriter) gin.ResponseWriter {
		return &claudeStopFrameWriter{ResponseWriter: w}
	}, claudeConclusionUpstream())

	body := c2.recorder.Body.String()
	t.Logf("apiErr=%v body=%q status=%s", apiErr, body, c2.info.StreamStatus.Summary())
	require.Contains(t, body, `"stop_reason":"end_turn"`,
		"the delivered frame carried the conclusion the Claude client reads")

	assert.True(t, c2.info.StreamStatus.DeliveredTerminal(),
		"the conclusion frame that reached the client is recorded as delivered")
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), c2.info.StreamStatus.ResponseOutcome())
	assert.Nil(t, apiErr, "the frame that ended the answer reached the client")
	assert.True(t, c2.charged(apiErr), "a delivered answer is charged, not refunded")
	assert.True(t, c2.info.StreamStatus.Complete(),
		"the request policy event reads the same verdict as the billing decision")
	assert.Zero(t, c2.info.StreamStatus.TotalErrorCount(),
		"the consume log records no error for a delivered answer")
	assert.Equal(t, perfmetrics.OutcomeSuccess,
		perfmetrics.ClassifyRelayOutcome(c2.ctx.Request.Context(), c2.info, apiErr),
		"a delivered answer is a health sample of success")
}

// TestChatToClaudeConversionMarksTheConvertedFrame drives the Chat-to-Claude
// conversion the way the OpenAI adaptor calls it: the upstream chunk carries
// finish_reason, the client reads a message_delta. It is the same probe shape
// as the Gemini chat lane, and it reaches the same verdict — the delivery mark
// follows the converted frame's write, not the chat chunk's reason.
func TestChatToClaudeConversionMarksTheConvertedFrame(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Writer = &claudeStopFrameWriter{ResponseWriter: c.Writer}
	info := &relaycommon.RelayInfo{
		RelayFormat:       types.RelayFormatClaude,
		IsStream:          true,
		StreamStatus:      relaycommon.NewStreamStatus(),
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone},
		ChannelMeta:       &relaycommon.ChannelMeta{UpstreamModelName: "gpt-to-claude"},
	}
	// The adaptor observes the chat chunk's finish_reason with
	// observeStreamChoices, which is the completion this probe represents.
	info.StreamStatus.MarkCompleted()

	textChunk := `{"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-to-claude","choices":[{"index":0,"delta":{"content":"the whole answer"}}]}`
	require.NoError(t, openai.HandleStreamFormat(c, info, textChunk, false, false))

	stopChunk := `{"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-to-claude","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":4,"total_tokens":13}}`
	apiErr := openai.HandleStreamFormat(c, info, stopChunk, false, false)

	body := recorder.Body.String()
	t.Logf("apiErr=%v body=%q", apiErr, body)
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	require.Contains(t, body, `"stop_reason":"end_turn"`,
		"the frame the Claude client ends the answer on was written")
	assert.Error(t, apiErr, "the message_stop after the conclusion could not be written")
	assert.True(t, info.StreamStatus.DeliveredTerminal(),
		"the converted message_delta is recorded as delivered")
	assert.True(t, info.StreamStatus.Complete(),
		"a delivered answer stays complete even though the next frame failed")
}

// TestGeminiChatStreamClaudeRefusedTerminalFrameIsNotDelivered is the
// counter-case: the writer refuses the message_delta carrying stop_reason
// itself, so nothing concluded reached the client and the request is refunded.
func TestGeminiChatStreamClaudeRefusedTerminalFrameIsNotDelivered(t *testing.T) {
	c2, apiErr := newClaudeChatStreamCase(t, func(w gin.ResponseWriter) gin.ResponseWriter {
		return &refuseAllWriter{ResponseWriter: w}
	}, claudeConclusionUpstream())

	require.NotNil(t, apiErr, "a conclusion frame the writer refused is not a delivered answer")
	assert.False(t, c2.info.StreamStatus.DeliveredTerminal(),
		"the frame the client never received must not be counted as delivered")
	assert.True(t, c2.info.StreamStatus.HandlingFailed(), "the refused write is a handling failure")
	assert.False(t, c2.charged(apiErr), "an answer the client never received is refunded")
}
