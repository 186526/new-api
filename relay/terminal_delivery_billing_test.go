package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hangupWriter delivers every frame to the recorder and cancels the request
// once the frame holding the terminal payload was flushed.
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

// oversizedWriter refuses every write after the first frame reached it, the way
// a client that left mid-answer behaves.
type oversizedWriter struct {
	gin.ResponseWriter
}

func (w *oversizedWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func (w *oversizedWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }

// billingOutcome pays the request the way the controller does once the handler
// returned: a failure is refunded, a success is settled by the caller with the
// usage the handler reported.
func billingOutcome(t *testing.T, apiErr *types.NewAPIError, usage *dto.Usage) (*recordingBillingSettler, int) {
	t.Helper()
	settler := &recordingBillingSettler{quota: 120}
	info := &relaycommon.RelayInfo{Billing: settler}
	RefundFailedRequestBilling(refundTestContext(), info, apiErr)
	if usage == nil || usage.TotalTokens == 0 {
		return settler, 0
	}
	return settler, usage.TotalTokens
}

// TestOpenAITerminalDeliveryIsCharged covers the client that read the chunk
// carrying finish_reason and then hung up. The stream delivered its answer, so
// the request must be charged: no refund, and a usage the controller settles.
func TestOpenAITerminalDeliveryIsCharged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := `data: {"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{"content":"the whole answer"}}]}` + "\n\n" +
		`data: {"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
		"data: [DONE]\n\n"

	recorder := httptest.NewRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
	c.Writer = &hangupWriter{ResponseWriter: c.Writer, cancel: cancel, terminalPayload: `"finish_reason":"stop"`}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)

	usage, apiErr := openai.OaiStreamHandler(c, info, resp)
	settler, billedTokens := billingOutcome(t, apiErr, usage)

	require.Nil(t, apiErr, "a delivered terminal frame is not a failure")
	assert.Equal(t, perfmetrics.OutcomeSuccess, perfmetrics.ClassifyRelayOutcome(c.Request.Context(), info, apiErr),
		"the health sample of a delivered answer is a success")
	assert.False(t, settler.refunded, "a delivered answer is not refunded")
	assert.Positive(t, billedTokens, "the controller settles the usage the handler reported")
}

// TestClaudeTerminalDeliveryIsCharged is the same case for the Anthropic
// adaptor in the format it was asked to answer in.
func TestClaudeTerminalDeliveryIsCharged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg-1\",\"model\":\"claude-opus-4-8\",\"usage\":{\"input_tokens\":9,\"output_tokens\":0}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"the whole answer\"}}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":4}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	recorder := httptest.NewRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
	c.Writer = &hangupWriter{ResponseWriter: c.Writer, cancel: cancel, terminalPayload: `"stop_reason":"end_turn"`}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	info.SetEstimatePromptTokens(10)

	usage, apiErr := claude.ClaudeStreamHandler(c, resp, info)
	settler, billedTokens := billingOutcome(t, apiErr, usage)

	require.Nil(t, apiErr, "a delivered terminal frame is not a failure")
	assert.Equal(t, perfmetrics.OutcomeSuccess, perfmetrics.ClassifyRelayOutcome(c.Request.Context(), info, apiErr),
		"the health sample of a delivered answer is a success")
	assert.False(t, settler.refunded, "a delivered answer is not refunded")
	assert.Positive(t, billedTokens, "the controller settles the usage the handler reported")
}

// halfClosedWriter accepts every frame until the one holding the terminal
// payload was written and flushed, then refuses every later write without
// cancelling the request. It is the client that closed the connection after
// reading the answer while the request context stays alive, the shape of a
// write deadline that expires between two frames.
type halfClosedWriter struct {
	gin.ResponseWriter
	terminalPayload string
	pending         bool
	closed          bool
}

func (w *halfClosedWriter) Write(p []byte) (int, error) {
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	if strings.Contains(string(p), w.terminalPayload) {
		w.pending = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *halfClosedWriter) WriteString(s string) (int, error) {
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	if strings.Contains(s, w.terminalPayload) {
		w.pending = true
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *halfClosedWriter) Flush() {
	w.ResponseWriter.Flush()
	if w.pending {
		w.pending = false
		w.closed = true
	}
}

// TestOpenAITerminalDeliverySurvivesAWriteFailure is the same delivered answer
// with a writer that refuses everything after it instead of cancelling the
// request. The write failure is recorded on the stream, but the client already
// read the answer, so neither the request nor its health sample may fail.
func TestOpenAITerminalDeliverySurvivesAWriteFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := `data: {"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{"content":"the whole answer"}}]}` + "\n\n" +
		`data: {"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
		"data: [DONE]\n\n"

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &halfClosedWriter{ResponseWriter: c.Writer, terminalPayload: `"finish_reason":"stop"`}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)

	usage, apiErr := openai.OaiStreamHandler(c, info, resp)
	settler, billedTokens := billingOutcome(t, apiErr, usage)

	require.Nil(t, apiErr, "a delivered terminal frame is not a failure")
	assert.Equal(t, perfmetrics.OutcomeSuccess, perfmetrics.ClassifyRelayOutcome(c.Request.Context(), info, apiErr),
		"the health sample of a delivered answer is a success")
	assert.False(t, settler.refunded, "a delivered answer is not refunded")
	assert.Positive(t, billedTokens, "the controller settles the usage the handler reported")
}

// TestBrokenStreamIsRefunded is the counter-case: the client left before the
// answer finished, so the request is refunded.
func TestBrokenStreamIsRefunded(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := `data: {"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{"content":"cut off"}}]}` + "\n\n"

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &oversizedWriter{ResponseWriter: c.Writer}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)

	usage, apiErr := openai.OaiStreamHandler(c, info, resp)
	settler, _ := billingOutcome(t, apiErr, usage)

	require.NotNil(t, apiErr, "a stream the client left is a failure")
	assert.True(t, settler.refunded, "a broken stream is refunded")
}
