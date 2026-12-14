package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errTerminalClientGone = errors.New("client connection is gone")

// rejectAllWriter refuses every write the way a disconnected client does. It
// still flushes, so a helper that only read the flush error would report the
// frame as sent.
type rejectAllWriter struct {
	gin.ResponseWriter
}

func (w *rejectAllWriter) Write([]byte) (int, error) { return 0, errTerminalClientGone }

func (w *rejectAllWriter) WriteString(string) (int, error) { return 0, errTerminalClientGone }

// hangupWriter delivers every frame to the recorder and cancels the request
// once the frame holding the terminal payload was flushed. The cancel lives in
// Flush rather than Write because FlushWriter reads the request context before
// it flushes: cancelling inside Write would make the terminal frame itself
// fail, which is not the case under test.
type hangupWriter struct {
	gin.ResponseWriter
	cancel          context.CancelFunc
	terminalPayload string
	cancelOnFirst   bool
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
	if w.canceled {
		return
	}
	if w.cancelOnFirst || w.pending {
		w.canceled = true
		w.cancel()
	}
}

// countingReadCloser counts what the scanner took from the upstream, so a test
// can tell whether a stopped stream left the rest of it unread.
type countingReadCloser struct {
	reader io.Reader
	read   atomic.Int64
}

func (b *countingReadCloser) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.read.Add(int64(n))
	return n, err
}

func (b *countingReadCloser) Close() error { return nil }

// openAITerminalChunk is the chunk that carries finish_reason.
func openAITerminalChunk(reason string) string {
	return openAIEvent(fmt.Sprintf(`{"id":"chunk-1","object":"chat.completion.chunk","model":"deepseek-v4.1-flash-dedicated","choices":[{"index":0,"delta":{},"finish_reason":%q}]}`, reason))
}

// newTerminalDeliveryCase runs OaiStreamHandler on a stub upstream with the
// writer the test supplies.
func newTerminalDeliveryCase(t *testing.T, stream string, writer func(gin.ResponseWriter, context.CancelFunc) gin.ResponseWriter) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *types.NewAPIError, *dto.Usage) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
	c.Writer = writer(c.Writer, cancel)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "deepseek-v4.1-flash-dedicated"},
	}
	info.SetEstimatePromptTokens(10)
	usage, apiErr := OaiStreamHandler(c, info, resp)
	return recorder, info, apiErr, usage
}

// TestOaiStreamHandlerStopsWhenEveryWriteIsRefused is the acceptance case of the
// OpenAI adaptor write path: the client is gone, so the first refused write must
// stop the stream instead of leaving the handler to read the whole upstream.
func TestOaiStreamHandlerStopsWhenEveryWriteIsRefused(t *testing.T) {
	var stream strings.Builder
	for range 200 {
		stream.WriteString(openAITextChunk(strings.Repeat("y", 1000)))
	}
	stream.WriteString(openAITerminalChunk("stop"))
	stream.WriteString(openAIEvent("[DONE]"))

	upstream := &countingReadCloser{reader: strings.NewReader(stream.String())}
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &rejectAllWriter{ResponseWriter: c.Writer}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       upstream,
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "deepseek-v4.1-flash-dedicated"},
	}
	info.SetEstimatePromptTokens(10)

	_, apiErr := OaiStreamHandler(c, info, resp)

	require.NotNil(t, apiErr, "a refused write must reach the controller instead of ending as a success")
	assert.Less(t, upstream.read.Load(), int64(stream.Len())/2,
		"the upstream stops being read once the client is gone")
	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.HandlingFailed(), "the refused write is recorded as a handling failure")
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource)
}

// TestOaiStreamHandlerDoesNotFailATerminalFrameItDelivered covers the client
// that reads the chunk carrying finish_reason and then closes the connection.
// The [DONE] write that follows fails, but the answer the client asked for was
// already delivered, so the handler must report the stream as a success: a
// failure here refunds a request the client read to the end.
func TestOaiStreamHandlerDoesNotFailATerminalFrameItDelivered(t *testing.T) {
	stream := openAITextChunk("the whole answer") + openAITerminalChunk("stop") + openAIEvent("[DONE]")

	recorder, info, apiErr, usage := newTerminalDeliveryCase(t, stream, func(w gin.ResponseWriter, cancel context.CancelFunc) gin.ResponseWriter {
		return &hangupWriter{ResponseWriter: w, cancel: cancel, terminalPayload: `"finish_reason":"stop"`}
	})

	require.Nil(t, apiErr, "the terminal frame reached the client, so the stream is a success")
	require.NotNil(t, usage, "a delivered answer reports its usage")
	assert.Positive(t, usage.TotalTokens)
	assert.Contains(t, recorder.Body.String(), `"finish_reason":"stop"`, "the client reads the terminal frame")
	_ = info
}

// TestOaiStreamHandlerRepairsABareEOFIntoAFailure pins the line between the
// repair frame and a protocol completion. An upstream that closed after content
// without [DONE] and without finish_reason still gets one fabricated terminal
// chunk, so the client reads a conclusion, but the stream's outcome stays
// unknown: the upstream never said it was finished, so the cut is still a
// failure and Complete() stays false. The delivered finish_reason case above is
// the other side of that line, and it stays charged.
func TestOaiStreamHandlerRepairsABareEOFIntoAFailure(t *testing.T) {
	// The stream carries content and then the upstream closes.
	recorder, info, apiErr, _ := newTerminalDeliveryCase(t, openAITextChunk("the answer that was cut"),
		func(w gin.ResponseWriter, _ context.CancelFunc) gin.ResponseWriter { return w })

	require.Nil(t, apiErr, "the repair frame is written to a live client: %s", recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"finish_reason":"stop"`,
		"the client still reads a terminal chunk:\n%s", recorder.Body.String())
	assert.False(t, info.StreamStatus.DeliveredTerminal(),
		"a fabricated frame is not a protocol completion")
	assert.False(t, info.StreamStatus.Complete(),
		"the upstream never said it finished")
	assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(context.Background(), info, apiErr),
		"a bare EOF is still the cut")
}

// TestOaiStreamHandlerSettlesAConclusionFrameTheClientLeftFor is the case of a
// client that hangs up on the chunk carrying finish_reason itself. The chunk
// held no answer text — every text chunk before it flushed — so the refused
// write lost nothing the client still needed, and the request settles instead
// of being refunded. The refusal is recorded as a closing one, so the consume
// log, the request policy and the health sample read the same departure the
// bank reads. A frame that did carry text keeps the rule below, where the
// request is refunded.
func TestOaiStreamHandlerSettlesAConclusionFrameTheClientLeftFor(t *testing.T) {
	stream := openAITextChunk("the answer the client read") + openAITerminalChunk("stop") + openAIEvent("[DONE]")

	_, info, apiErr, usage := newTerminalDeliveryCase(t, stream, func(w gin.ResponseWriter, cancel context.CancelFunc) gin.ResponseWriter {
		return &hangupWriter{ResponseWriter: w, cancel: cancel, terminalPayload: `"finish_reason":"stop"`}
	})

	require.Nil(t, apiErr, "the conclusion frame held no text, so the departure refunds nothing")
	require.NotNil(t, usage, "an answer the client read to its conclusion settles at the upstream usage")
	assert.False(t, info.StreamStatus.HandlingFailed(),
		"a departure the frame's own shape caused is not this relay's failure")
	assert.False(t, info.StreamStatus.IncompleteEnd(),
		"every text chunk flushed before the frame the client hung up on")
}

// TestOaiStreamHandlerFailsWhenTheClientLeavesBeforeTheTerminalFrame is the
// counter-case: the connection is gone while answer text is still being
// written, so the stream must report the write failure and refund. The client
// leaves after the first text chunk was flushed, which leaves the second text
// chunk refused — a frame carrying answer content, not a conclusion.
func TestOaiStreamHandlerFailsWhenTheClientLeavesBeforeTheTerminalFrame(t *testing.T) {
	stream := openAITextChunk("the answer the client read") +
		openAITextChunk("the answer the client never finished") +
		openAITerminalChunk("stop") + openAIEvent("[DONE]")

	_, info, apiErr, _ := newTerminalDeliveryCase(t, stream, func(w gin.ResponseWriter, cancel context.CancelFunc) gin.ResponseWriter {
		return &hangupWriter{ResponseWriter: w, cancel: cancel, cancelOnFirst: true}
	})

	require.NotNil(t, apiErr, "a stream the client left before its terminal frame is a broken stream")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	_ = info
}

// refuseAfterTheTerminalWriter delivers frames until one of them carries the
// conclusion the client reads, then refuses every write after it, the way a
// client that closed the connection right after reading the answer does. The
// refused payloads are kept so a test can tell how many frames the handler
// still tried to send into the dead connection.
type refuseAfterTheTerminalWriter struct {
	gin.ResponseWriter
	ended   bool
	pending bool
	refused []string
}

func (w *refuseAfterTheTerminalWriter) Write(p []byte) (int, error) {
	return w.write(string(p))
}

func (w *refuseAfterTheTerminalWriter) WriteString(s string) (int, error) {
	return w.write(s)
}

func (w *refuseAfterTheTerminalWriter) write(s string) (int, error) {
	if w.ended {
		w.refused = append(w.refused, s)
		return 0, errTerminalClientGone
	}
	if strings.Contains(s, `"finish_reason":"stop"`) {
		w.pending = true
	}
	return w.ResponseWriter.WriteString(s)
}

// Flush ends the connection once the frame holding the conclusion was flushed,
// not inside its own write: a client reads a frame whole, so the newline that
// terminates the event is part of it.
func (w *refuseAfterTheTerminalWriter) Flush() {
	w.ResponseWriter.Flush()
	if w.pending {
		w.pending = false
		w.ended = true
	}
}

// TestOaiStreamHandlerDoesNotRefundAUsageWriteAfterTheRepairFrame covers an
// upstream that closed without any finish_reason. HandleFinalResponse writes
// the repair chunk, then the usage frame and [DONE]; a client that closed after
// reading the repair chunk refuses both. The client read the whole answer, so
// neither refusal may refund the request — and the repair chunk must still not
// be a protocol completion: the upstream never said it was finished, so the
// stream stays the cut.
func TestOaiStreamHandlerDoesNotRefundAUsageWriteAfterTheRepairFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	writer := &refuseAfterTheTerminalWriter{ResponseWriter: c.Writer}
	c.Writer = writer
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(openAITextChunk("the answer that was cut"))),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat:        types.RelayFormatOpenAI,
		IsStream:           true,
		ShouldIncludeUsage: true,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "deepseek-v4.1-flash-dedicated"},
	}
	info.SetEstimatePromptTokens(10)

	_, apiErr := OaiStreamHandler(c, info, resp)

	require.Nil(t, apiErr,
		"the repair chunk reached the client, so a refused usage frame must not refund the request")
	assert.Contains(t, recorder.Body.String(), `"finish_reason":"stop"`,
		"the client reads the repair chunk:\n%s", recorder.Body.String())
	assert.NotContains(t, recorder.Body.String(), `"prompt_tokens"`,
		"the refused usage frame never reached the client")
	assert.NotContains(t, recorder.Body.String(), "[DONE]",
		"the refused end marker never reached the client")
	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.ClosingFrameDelivered(),
		"the repair chunk is the frame that ended the answer the client read")
	assert.False(t, info.StreamStatus.DeliveredTerminal(),
		"a repair chunk is not a protocol completion")
	assert.Equal(t, "", info.StreamStatus.ResponseOutcome(),
		"the upstream never said it finished, so no outcome is recorded")
	assert.False(t, info.StreamStatus.Complete(),
		"a bare EOF repaired into a concluding chunk is still the cut")
}

// TestOaiStreamHandlerStopsWritingOnceAWriteAfterTheDeliveredTerminalFails
// covers a client that reads the chunk carrying finish_reason and leaves. The
// next held-back chunk cannot be written, and the handler must stop there
// instead of writing the remaining chunk, the usage frame and [DONE] into the
// dead connection.
func TestOaiStreamHandlerStopsWritingOnceAWriteAfterTheDeliveredTerminalFails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := openAITextChunk("the whole answer") +
		openAITerminalChunk("stop") +
		openAITextChunk("after the answer") +
		openAITextChunk("still after the answer") +
		openAIEvent("[DONE]")

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	writer := &refuseAfterTheTerminalWriter{ResponseWriter: c.Writer}
	c.Writer = writer
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat:        types.RelayFormatOpenAI,
		IsStream:           true,
		ShouldIncludeUsage: true,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "deepseek-v4.1-flash-dedicated"},
	}
	info.SetEstimatePromptTokens(10)

	_, apiErr := OaiStreamHandler(c, info, resp)

	require.Nil(t, apiErr,
		"the terminal frame reached the client, so the stream is a delivered success")
	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.DeliveredTerminal())
	assert.Len(t, writer.refused, 1,
		"only the chunk held back when the connection died is attempted: %q", writer.refused)
	assert.NotContains(t, strings.Join(writer.refused, "\n"), "still after the answer")
	assert.NotContains(t, recorder.Body.String(), "[DONE]",
		"no end marker is written into a connection that refused the previous write")
}
