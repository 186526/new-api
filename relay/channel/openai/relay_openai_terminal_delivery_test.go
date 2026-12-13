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

// TestOaiStreamHandlerFailsWhenTheClientLeavesBeforeTheTerminalFrame is the
// counter-case of the test above: the connection is gone before the answer
// finished, so the stream must still report the write failure.
func TestOaiStreamHandlerFailsWhenTheClientLeavesBeforeTheTerminalFrame(t *testing.T) {
	stream := openAITextChunk("the answer the client never finished") + openAITerminalChunk("stop") + openAIEvent("[DONE]")

	_, info, apiErr, _ := newTerminalDeliveryCase(t, stream, func(w gin.ResponseWriter, cancel context.CancelFunc) gin.ResponseWriter {
		return &hangupWriter{ResponseWriter: w, cancel: cancel, cancelOnFirst: true}
	})

	require.NotNil(t, apiErr, "a stream the client left before its terminal frame is a broken stream")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	_ = info
}
