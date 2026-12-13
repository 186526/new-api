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

// nativeStopFrame is the frame that ends a native Gemini answer.
const nativeStopFrame = `{"candidates":[{"content":{"role":"model","parts":[{"text":"the whole answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":4,"totalTokenCount":13},"modelVersion":"gemini-4-hydrogen"}`

// usageOnlyFrame follows the answer. The native lane writes every upstream
// frame, so this one is written after the STOP frame and is where a client that
// left shows itself.
const usageOnlyFrame = `{"candidates":[],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":4,"totalTokenCount":13}}`

// nativeStreamCase runs the native passthrough handler against a stub upstream
// and the writer the test supplies.
type nativeStreamCase struct {
	ctx  *gin.Context
	info *relaycommon.RelayInfo
}

// leaveAfterWriter delivers the first frames and refuses every write after
// them, the way a client that read part of the stream and closed the connection
// behaves. The boundary counts flushed frames, not write calls: an SSE event is
// rendered as several writes and becomes a frame only when it is flushed, so a
// frame the client read is exactly one flush.
type leaveAfterWriter struct {
	gin.ResponseWriter
	deliverFrames int
	flushed       int
	refusing      bool
}

func (w *leaveAfterWriter) Write(p []byte) (int, error) {
	if w.refusing {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(p)
}

func (w *leaveAfterWriter) WriteString(s string) (int, error) {
	if w.refusing {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *leaveAfterWriter) Flush() {
	w.ResponseWriter.Flush()
	w.flushed++
	if w.flushed >= w.deliverFrames {
		w.refusing = true
	}
}

// newNativeStreamCase streams upstream to GeminiTextGenerationStreamHandler.
// deliverFrames is how many frames reach the writer before it starts refusing.
// The terminal assertions read the status the handler filled in, and the billing
// assertion applies the controller's own final-failure policy to the error the
// handler returned, so a charged request is one nothing refunded.
func newNativeStreamCase(t *testing.T, upstream string, deliverFrames int) (*nativeStreamCase, *types.NewAPIError) {
	t.Helper()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-hydrogen:streamGenerateContent", nil)
	c.Writer = &leaveAfterWriter{ResponseWriter: c.Writer, deliverFrames: deliverFrames}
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

	_, apiErr := gemini.GeminiTextGenerationStreamHandler(c, info, resp)
	return &nativeStreamCase{ctx: c, info: info}, apiErr
}

// nativeUpstream writes frames the way an SSE upstream does.
func nativeUpstream(frames ...string) string {
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: ")
		body.WriteString(frame)
		body.WriteString("\n\n")
	}
	return body.String()
}

// charged reports whether the request was charged: the controller refunds only
// a request whose handler returned an error, so nothing refunded means charged.
func (s *nativeStreamCase) charged(apiErr *types.NewAPIError) bool {
	settler := &trackingBillingSettler{quota: 120}
	s.info.Billing = settler
	relay.RefundFailedRequestBilling(s.ctx, s.info, apiErr)
	return !settler.refunded
}

type trackingBillingSettler struct {
	quota    int
	refunded bool
}

func (s *trackingBillingSettler) Settle(int) error    { return nil }
func (s *trackingBillingSettler) Refund(*gin.Context) { s.refunded = true }
func (s *trackingBillingSettler) NeedsRefund() bool   { return true }
func (s *trackingBillingSettler) GetPreConsumedQuota() int {
	return s.quota
}
func (s *trackingBillingSettler) Reserve(int) error             { return nil }
func (s *trackingBillingSettler) ReserveBeforeSubmit(int) error { return nil }

// TestGeminiNativeTerminalFrameIsCharged covers the client that read the frame
// carrying the native finishReason and then closed the connection, so the frame
// after it cannot be written. A native frame has no event name, so nothing but
// this lane can record that the answer reached the client; without it the write
// failure is reported as a failure and the request is refunded.
func TestGeminiNativeTerminalFrameIsCharged(t *testing.T) {
	c, apiErr := newNativeStreamCase(t, nativeUpstream(nativeStopFrame, usageOnlyFrame), 1)

	// Every assertion reports, so a lane that lost the delivery record shows
	// both symptoms at once: the returned failure and the refund it causes.
	assert.Nil(t, apiErr, "the frame that ended the answer was delivered, so the stream is a success")
	assert.True(t, c.info.StreamStatus.DeliveredTerminal(),
		"the native conclusion frame reached the client")
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), c.info.StreamStatus.ResponseOutcome())
	assert.True(t, c.info.StreamStatus.Observation().DownstreamTerminalFlushed)
	assert.True(t, c.charged(apiErr), "a delivered answer is charged, not refunded")

	// The write failure after the delivered terminal must not reach any other
	// reader of the stream status as a failure. The health sample counts a
	// channel failure, the request policy event records a stopped request and
	// the consume log adds an error entry, each from the status alone; a charged
	// request that all three call failed is the split this lane must not have.
	assert.Equal(t, perfmetrics.OutcomeSuccess,
		perfmetrics.ClassifyRelayOutcome(c.ctx.Request.Context(), c.info, apiErr),
		"a delivered answer is a health sample of success")
	assert.True(t, c.info.StreamStatus.Complete(),
		"the request policy event reads the same verdict as the billing decision")
	assert.Zero(t, c.info.StreamStatus.TotalErrorCount(),
		"the consume log records no error for a delivered answer")
}

// TestGeminiNativeStreamWithoutAConclusionIsRefunded keeps the other half: an
// upstream that closes before any frame carries a finishReason delivers nothing,
// so the write failure stays a failure and the request is refunded.
func TestGeminiNativeStreamWithoutAConclusionIsRefunded(t *testing.T) {
	c, apiErr := newNativeStreamCase(t, nativeUpstream(usageOnlyFrame, usageOnlyFrame), 1)

	require.NotNil(t, apiErr, "no frame ended the answer, so the failed write is a failure")
	assert.False(t, c.info.StreamStatus.DeliveredTerminal())
	assert.False(t, c.charged(apiErr), "an answer that never concluded is refunded")
}

// TestGeminiNativeTerminalSurvivesALaterStreamFailure pins the shared handler's
// failure mark against the delivery record, which is the only place the two
// still meet: a written frame can no longer reach it, because a dropped frame
// after a delivered terminal ends the stream normally. A frame that does not
// parse is the upstream's own defect, so it keeps its entry and its failure
// sample; what it must not do is rewrite the outcome the client already
// received, because MarkFailed overwrites a completed outcome unconditionally
// and that turns the refund back on for an answer the client read.
func TestGeminiNativeTerminalSurvivesALaterStreamFailure(t *testing.T) {
	c, apiErr := newNativeStreamCase(t, nativeUpstream(nativeStopFrame, "{not a frame"), 1)

	assert.Nil(t, apiErr, "the frame that ended the answer reached the client, so nothing is refunded")
	assert.True(t, c.info.StreamStatus.DeliveredTerminal())
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), c.info.StreamStatus.ResponseOutcome(),
		"a failure after the delivered terminal does not rewrite the outcome it recorded")
	assert.True(t, c.charged(apiErr), "a delivered answer is charged, not refunded")
}

// TestGeminiNativeUnspecifiedFinishReasonIsNotAConclusion pins the predicate:
// a candidate whose reason is empty or FINISH_REASON_UNSPECIFIED reports no
// conclusion, so it is never counted as the delivered terminal frame.
func TestGeminiNativeUnspecifiedFinishReasonIsNotAConclusion(t *testing.T) {
	for _, reason := range []string{"", "FINISH_REASON_UNSPECIFIED"} {
		frame := strings.Replace(nativeStopFrame, `"finishReason":"STOP"`, `"finishReason":"`+reason+`"`, 1)
		c, _ := newNativeStreamCase(t, nativeUpstream(frame), 1)

		assert.False(t, c.info.StreamStatus.DeliveredTerminal(),
			"a frame with reason %q concludes nothing", reason)
	}
}
