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
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chatClientWriter delivers the first frames and refuses every write after
// them, the way a client that read the answer and closed the connection
// behaves. The boundary counts flushes: an SSE event is rendered as several
// writes and becomes one frame only when it is flushed.
type chatClientWriter struct {
	gin.ResponseWriter
	deliverFrames int
	flushed       int
	refusing      bool
}

func (w *chatClientWriter) Write(p []byte) (int, error) {
	if w.refusing {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(p)
}

func (w *chatClientWriter) WriteString(s string) (int, error) {
	if w.refusing {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *chatClientWriter) Flush() {
	w.ResponseWriter.Flush()
	w.flushed++
	if w.flushed >= w.deliverFrames {
		w.refusing = true
	}
}

// refuseAllWriter fails every write, the way a connection the client closed
// before the first frame looks to the handler.
type refuseAllWriter struct {
	gin.ResponseWriter
}

func (w *refuseAllWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (w *refuseAllWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (w *refuseAllWriter) Flush()                          {}

// geminiChatUpstream writes native Gemini frames the way an SSE upstream does.
func geminiChatUpstream(frames ...string) string {
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: ")
		body.WriteString(frame)
		body.WriteString("\n\n")
	}
	return body.String()
}

// geminiChatStopThenUsage is the upstream of a normal answer: the frame
// carrying the native finishReason, then a usage-only frame.
func geminiChatStopThenUsage() string {
	return geminiChatUpstream(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"the whole answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":4,"totalTokenCount":13}}`,
		`{"candidates":[],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":4,"totalTokenCount":13}}`,
	)
}

// chatStreamCase runs GeminiChatStreamHandler for a Gemini client format.
type chatStreamCase struct {
	ctx      *gin.Context
	info     *relaycommon.RelayInfo
	recorder *httptest.ResponseRecorder
}

// newGeminiClientChatCase drives GeminiChatStreamHandler for a Gemini client.
// deliverFrames is how many frames the writer accepts before it starts
// refusing; zero leaves the recorder as the writer.
func newGeminiClientChatCase(t *testing.T, deliverFrames int, upstream string) (*chatStreamCase, *types.NewAPIError) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	if deliverFrames > 0 {
		c.Writer = &chatClientWriter{ResponseWriter: c.Writer, deliverFrames: deliverFrames}
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatGemini,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	info.SetEstimatePromptTokens(9)
	_, apiErr := gemini.GeminiChatStreamHandler(c, info, resp)
	return &chatStreamCase{ctx: c, info: info, recorder: recorder}, apiErr
}

// charged reports whether the request was charged: the controller refunds only
// a request whose handler returned an error, so nothing refunded means charged.
func (s *chatStreamCase) charged(apiErr *types.NewAPIError) bool {
	settler := &trackingBillingSettler{quota: 120}
	s.info.Billing = settler
	relay.RefundFailedRequestBilling(s.ctx, s.info, apiErr)
	return !settler.refunded
}

// TestGeminiChatStreamTerminalFrameIsCharged covers a Gemini client whose
// connection ends right after the frame carrying its finishReason. That frame
// is the only place this client format states its conclusion, and the
// conversion emits it rather than the chat chunk the conversion reads, so the
// delivery mark has to follow the converted frame's write. Without it the later
// write failure is reported as a failure and refunds an answer the client
// already read.
func TestGeminiChatStreamTerminalFrameIsCharged(t *testing.T) {
	c, apiErr := newGeminiClientChatCase(t, 1, geminiChatStopThenUsage())

	body := c.recorder.Body.String()
	t.Logf("apiErrNil=%t body=%q", apiErr == nil, body)
	require.Contains(t, body, `"finishReason":"STOP"`,
		"the delivered frame carried the reason the client reads")
	assert.True(t, c.info.StreamStatus.DeliveredTerminal(),
		"the terminal frame that reached the client is recorded as delivered")
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), c.info.StreamStatus.ResponseOutcome())
	assert.True(t, c.info.StreamStatus.Observation().DownstreamTerminalFlushed)
	assert.True(t, c.charged(apiErr), "a delivered answer is charged, not refunded")

	assert.Nil(t, apiErr, "the frame that ended the answer reached the client")
	assert.True(t, c.info.StreamStatus.Complete(),
		"the request policy event reads the same verdict as the billing decision")
	assert.Zero(t, c.info.StreamStatus.TotalErrorCount(),
		"the consume log records no error for a delivered answer")
	assert.Equal(t, perfmetrics.OutcomeSuccess,
		perfmetrics.ClassifyRelayOutcome(c.ctx.Request.Context(), c.info, apiErr),
		"a delivered answer is a health sample of success")
}

// TestGeminiChatStreamRefusedTerminalFrameIsNotDelivered pins the order: the
// mark follows the write, so a terminal frame the writer refused is never
// counted as delivered even though the conversion produced it, and the request
// is refunded.
func TestGeminiChatStreamRefusedTerminalFrameIsNotDelivered(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &refuseAllWriter{ResponseWriter: c.Writer}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader(geminiChatUpstream(
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"the whole answer"}]},"finishReason":"STOP"}]}`,
		))),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatGemini,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	info.SetEstimatePromptTokens(9)
	_, apiErr := gemini.GeminiChatStreamHandler(c, info, resp)

	require.NotNil(t, apiErr, "a terminal frame the writer refused is not a delivered answer")
	assert.False(t, info.StreamStatus.DeliveredTerminal(),
		"the frame the client never received must not be counted as delivered")
	assert.True(t, info.StreamStatus.HandlingFailed(), "the refused write is a handling failure")
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource)
	assert.False(t, (&chatStreamCase{ctx: c, info: info}).charged(apiErr),
		"an answer the client never received is refunded")
}

// TestGeminiChatStreamUnspecifiedFinishReasonIsNotAConclusion keeps the
// boundary of the new marking: a candidate whose reason is empty or
// FINISH_REASON_UNSPECIFIED states no conclusion. The converted frame carries
// no finishReason, so it is never counted as the delivered terminal frame.
func TestGeminiChatStreamUnspecifiedFinishReasonIsNotAConclusion(t *testing.T) {
	for _, reason := range []string{"", "FINISH_REASON_UNSPECIFIED"} {
		c, apiErr := newGeminiClientChatCase(t, 1, geminiChatUpstream(
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"x"}]},"finishReason":"`+reason+`"}]}`,
			`{"candidates":[],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":1,"totalTokenCount":10}}`,
		))

		assert.NotContains(t, c.recorder.Body.String(), `"finishReason":"`+reason+`"`,
			"a reason of %q is not a conclusion any client ends the answer on", reason)
		assert.False(t, c.info.StreamStatus.DeliveredTerminal(),
			"a frame with reason %q concludes nothing", reason)
		assert.Equal(t, string(relaycommon.ResponseOutcomeIncomplete), c.info.StreamStatus.ResponseOutcome(),
			"a stream that never concluded is incomplete")
		require.Nil(t, apiErr)
	}
}
