package helper

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// commonSetStatus publishes a status the way the scanner does.
func commonSetStatus(c *gin.Context, status *relaycommon.StreamStatus) {
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)
}

func contextWithCancel(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithCancel(context.Background())
}

// awaitingBody delivers its first bytes and then blocks until it is closed, so
// a test can observe a stream that is still running. Close unblocks a pending
// read the way a real upstream body does.
type awaitingBody struct {
	pending []byte
	done    chan struct{}
	once    sync.Once
}

func newAwaitingBody(first string) *awaitingBody {
	return &awaitingBody{pending: []byte(first), done: make(chan struct{})}
}

func (b *awaitingBody) Read(p []byte) (int, error) {
	if len(b.pending) == 0 {
		<-b.done
		return 0, io.EOF
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}

func (b *awaitingBody) Close() error {
	b.once.Do(func() { close(b.done) })
	return nil
}

func TestStreamScannerHandler_Observation(t *testing.T) {
	body := "data: {\"type\":\"message_start\"}\ndata: {\"type\":\"message_delta\"}\ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	var handlerSawStatus bool
	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
		status, ok := c.Get(string(constant.ContextKeyResponseStreamStatus))
		handlerSawStatus = ok && status == info.StreamStatus
	})

	require.True(t, handlerSawStatus, "the scanner must publish its status on the context before the first frame")
	observation := info.StreamStatus.Observation()
	assert.Equal(t, int64(len(body)), observation.ReceivedBytes)
	assert.Equal(t, relaycommon.StreamEventDone, observation.LastEvent)
	assert.Empty(t, observation.UpstreamTerminal, "[DONE] is not a protocol terminal")
	assert.False(t, observation.DownstreamTerminalFlushed)
}

func TestStreamScannerHandler_ObservationRecordsProtocolTerminal(t *testing.T) {
	body := "data: {\"type\":\"message_start\"}\ndata: {\"type\":\"message_stop\"}\ndata: {\"type\":\"response.output_text.delta\"}\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {})

	observation := info.StreamStatus.Observation()
	assert.Equal(t, "message_stop", observation.UpstreamTerminal)
	assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason())
	assert.False(t, info.StreamStatus.MissingTerminal(), "the scanner does not declare the strict requirement itself")
	assert.True(t, info.StreamStatus.Complete())
}

func TestStreamScannerHandler_ClientGoneRecordsCancelSource(t *testing.T) {
	// The request context is canceled before the scanner starts, so the main
	// select always takes the client-gone branch.
	requestCtx, cancelRequest := contextWithCancel(t)
	cancelRequest()
	body := newAwaitingBody("data: {\"type\":\"message_start\"}\n")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestCtx)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, DisablePing: true}
	resp := &http.Response{Body: body}

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {})

	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason())
	assert.Equal(t, relaycommon.StreamCancelSourceClientContext, info.StreamStatus.Observation().CancelSource)
}

func TestFlushWriter_ObservesFlushedBytesAndTerminal(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	SetEventStreamHeaders(c)
	status := relaycommon.NewStreamStatus()
	commonSetStatus(c, status)

	require.NoError(t, StringData(c, `{"type":"content_block_delta"}`))
	first := status.Observation()
	require.Greater(t, first.FlushedBytes, int64(0))
	assert.False(t, first.DownstreamTerminalFlushed)

	require.NoError(t, StringData(c, `{"type":"message_stop"}`))
	second := status.Observation()
	assert.Greater(t, second.FlushedBytes, first.FlushedBytes)
	assert.True(t, second.DownstreamTerminalFlushed)
}

func TestFlushWriter_MarksDoneMarkerAsDownstreamTerminal(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	SetEventStreamHeaders(c)
	status := relaycommon.NewStreamStatus()
	commonSetStatus(c, status)

	require.NoError(t, StringData(c, "[DONE]"))

	assert.True(t, status.Observation().DownstreamTerminalFlushed)
}

func TestFlushWriter_DoesNotMarkTerminalOnFailedFlush(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Writer = &flushErrorWriter{ResponseWriter: c.Writer, err: errors.New("flush failed")}
	status := relaycommon.NewStreamStatus()
	commonSetStatus(c, status)

	err := StringData(c, `{"type":"message_stop"}`)

	require.Error(t, err)
	assert.False(t, status.Observation().DownstreamTerminalFlushed)
}

// flushErrorWriter adds the FlushError member FlushWriter reads after a flush.
type flushErrorWriter struct {
	gin.ResponseWriter
	err error
}

func (w *flushErrorWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// FlushError reports a write failure the wrapper recorded. FlushWriter reads it
// after flushing, so the underlying recorder never has to fail a write.
func (w *flushErrorWriter) FlushError() error { return w.err }

func TestStreamScannerHandler_PingFailureStopsTheStream(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previousEnabled, previousInterval := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = true, 1
	t.Cleanup(func() {
		settings.PingIntervalEnabled, settings.PingIntervalSeconds = previousEnabled, previousInterval
	})

	writer := &pingFailWriter{ResponseRecorder: httptest.NewRecorder()}
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	body := newAwaitingBody("data: {\"type\":\"message_start\"}\n")
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
	resp := &http.Response{Body: body}

	done := make(chan struct{})
	go func() {
		defer close(done)
		StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {})
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a failed ping must stop the stream instead of leaving it to the timeout")
	}

	assert.Equal(t, relaycommon.StreamEndReasonPingFail, info.StreamStatus.EndReason())
	assert.Equal(t, relaycommon.StreamCancelSourcePingFailure, info.StreamStatus.Observation().CancelSource)
}

type pingFailWriter struct {
	*httptest.ResponseRecorder
}

func (w *pingFailWriter) Write(p []byte) (int, error) {
	return 0, errors.New("client connection is gone")
}

func TestStreamScannerHandler_RecordsUpstreamUsageFrames(t *testing.T) {
	body := "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":12}}}\ndata: {\"type\":\"message_delta\"}\ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {})

	observation := info.StreamStatus.Observation()
	assert.True(t, observation.UpstreamUsage, "the nested Anthropic message.usage must be observed")
	assert.Equal(t, relaycommon.StreamUsageSourceNone, observation.UsageSource,
		"an observed usage object is not by itself the billing source")
}

func TestStreamScannerHandler_EmptyUsageObjectIsNotABillingSource(t *testing.T) {
	body := "data: {\"type\":\"message_start\",\"message\":{\"usage\":{}}}\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":0}}\ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {})

	assert.False(t, info.StreamStatus.Observation().UpstreamUsage,
		"an empty usage object, or one holding only zeros, names no billed tokens")
}

func TestStreamScannerHandler_NoUsageFrameKeepsUsageSourceEmpty(t *testing.T) {
	body := "data: {\"type\":\"message_start\"}\ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {})

	assert.False(t, info.StreamStatus.Observation().UpstreamUsage)
	assert.Equal(t, relaycommon.StreamUsageSourceNone, info.StreamStatus.Observation().UsageSource)
}

// ---------- Review regressions: strict terminal, cancellation, write errors ----------

func TestStreamScannerHandler_StrictTerminalRequiredForEmptyStream(t *testing.T) {
	c, resp, info := setupStreamTest(t, strings.NewReader(""))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {},
		WithProtocolTerminalRequired())

	assert.True(t, info.StreamStatus.MissingTerminal(),
		"an empty stream that promised a typed terminal is missing it")
	assert.False(t, info.StreamStatus.Complete())
	assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason())
}

func TestStreamScannerHandler_StrictTerminalRequiredForDoneOnlyStream(t *testing.T) {
	c, resp, info := setupStreamTest(t, strings.NewReader("data: [DONE]\n"))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {},
		WithProtocolTerminalRequired())

	assert.True(t, info.StreamStatus.MissingTerminal(),
		"the chat [DONE] marker does not satisfy a typed protocol terminal")
	assert.False(t, info.StreamStatus.Complete())
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason())
}

func TestStreamScannerHandler_StrictTerminalSatisfiedByProtocolFrame(t *testing.T) {
	body := "data: {\"type\":\"message_start\"}\ndata: {\"type\":\"message_stop\"}\ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
		info.StreamStatus.MarkCompleted()
	}, WithProtocolTerminalRequired())

	assert.False(t, info.StreamStatus.MissingTerminal())
	assert.True(t, info.StreamStatus.Complete())
}

// A strict requirement declared on a status handed to the scanner must not
// leak into the stream the scanner creates; only the option declares it now.
func TestStreamScannerHandler_StrictRequirementDoesNotLeakFromPreviousStatus(t *testing.T) {
	body := "data: {\"type\":\"message_start\"}\ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireProtocolTerminal()

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {})

	assert.False(t, info.StreamStatus.MissingTerminal(),
		"a fresh status without WithProtocolTerminalRequired is not strict")
}

func TestStreamScannerHandler_CancelledStreamIsNotComplete(t *testing.T) {
	requestCtx, cancelRequest := contextWithCancel(t)
	cancelRequest()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestCtx)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, DisablePing: true}
	resp := &http.Response{Body: newAwaitingBody("data: {\"type\":\"message_start\"}\n")}

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		// The protocol completed, then the client left before the rest arrived.
		info.StreamStatus.MarkCompleted()
	}, WithProtocolTerminalRequired())

	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason())
	assert.False(t, info.StreamStatus.Complete(),
		"a cancelled stream never delivered the rest of the answer")
}

func TestStreamScannerHandler_HandlerStopIsNotComplete(t *testing.T) {
	body := "data: {\"type\":\"response.created\"}\ndata: {\"type\":\"response.output_text.delta\"}\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		sr.Stop(errors.New("the handler cannot continue"))
	}, WithProtocolTerminalRequired())

	assert.True(t, info.StreamStatus.HandlingFailed(),
		"a handler that stopped on an error failed, whichever reason was recorded first")
	assert.True(t, info.StreamStatus.MissingTerminal())
	assert.False(t, info.StreamStatus.Complete())
}

// A deliberate stop without an error is how an adapter ends a stream on a
// client abort or a translated refusal. It must not become a health failure,
// but a strict protocol still missed its terminal frame.
func TestStreamScannerHandler_DeliberateStopIsNotAHandlingFailure(t *testing.T) {
	body := "data: {\"type\":\"response.created\"}\ndata: {\"type\":\"response.output_text.delta\"}\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		sr.Stop(nil)
	}, WithProtocolTerminalRequired())

	assert.False(t, info.StreamStatus.HandlingFailed())
	assert.True(t, info.StreamStatus.MissingTerminal())
	assert.False(t, info.StreamStatus.Complete())
}

// The end marker can be recorded by the scanner while the handler that is
// still processing the frame before it panics. The panic must remain visible
// after the join, even though the end reason was already [DONE].
func TestStreamScannerHandler_HandlerPanicAfterDoneIsAFailure(t *testing.T) {
	body := "data: {\"spoken\":true}\ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
		deadline := time.Now().Add(5 * time.Second)
		for info.StreamStatus.EndReason() != relaycommon.StreamEndReasonDone {
			if time.Now().After(deadline) {
				t.Fatal("the scanner never recorded [DONE]")
			}
			time.Sleep(time.Millisecond)
		}
		panic("handler failed after the end marker")
	}, WithProtocolTerminalRequired())

	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason(),
		"the first recorded end reason keeps [DONE]")
	assert.True(t, info.StreamStatus.HandlingFailed(),
		"the handler panic is recorded independently of the end reason")
	assert.False(t, info.StreamStatus.Complete())
}

func TestStreamScannerHandler_ReceivedBytesCountsAfterJoin(t *testing.T) {
	// Close unblocks a read that then returns 10 bytes. The snapshot must be
	// taken after the reader goroutine joined, not before Close.
	requestCtx, cancelRequest := contextWithCancel(t)
	cancelRequest()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestCtx)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, DisablePing: true}

	body := newBytesOnCloseBody("0123456789\n")
	StreamScannerHandler(c, &http.Response{Body: body}, info, func(data string, _ *StreamResult) {})

	assert.Equal(t, int64(11), info.StreamStatus.Observation().ReceivedBytes,
		"bytes read after Close must be included")
}

// bytesOnCloseBody blocks on Read until Close, then returns its bytes on the
// next call together with io.EOF, the way a real upstream body can.
type bytesOnCloseBody struct {
	bytes  string
	closed chan struct{}
	once   sync.Once
}

func newBytesOnCloseBody(bytes string) *bytesOnCloseBody {
	return &bytesOnCloseBody{bytes: bytes, closed: make(chan struct{})}
}

func (b *bytesOnCloseBody) Read(p []byte) (int, error) {
	<-b.closed
	n := copy(p, b.bytes)
	b.bytes = b.bytes[n:]
	return n, io.EOF
}

func (b *bytesOnCloseBody) Close() error {
	b.once.Do(func() {
		close(b.closed)
	})
	return nil
}

// rejectWriteWriter accepts Flush but refuses every write, so a helper that
// only checked FlushError would report the frame as sent.
type rejectWriteWriter struct {
	gin.ResponseWriter
}

func (w *rejectWriteWriter) Write(p []byte) (int, error) {
	return 0, errors.New("client connection is gone")
}

func (w *rejectWriteWriter) WriteString(string) (int, error) {
	return 0, errors.New("client connection is gone")
}

func newRejectWriteContext(t *testing.T) (*gin.Context, *relaycommon.StreamStatus) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Writer = &rejectWriteWriter{ResponseWriter: c.Writer}
	status := relaycommon.NewStreamStatus()
	commonSetStatus(c, status)
	return c, status
}

func TestStreamWriteHelpers_PropagateRejectedWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		write  func(*gin.Context) error
		needed bool
	}{
		{"StringData", func(c *gin.Context) error { return StringData(c, "[DONE]") }, false},
		{"ClaudeData", func(c *gin.Context) error { return ClaudeData(c, dto.ClaudeResponse{Type: "message_stop"}) }, false},
		{"ClaudeChunkData", func(c *gin.Context) error {
			return ClaudeChunkData(c, dto.ClaudeResponse{Type: "message_stop"}, "{}")
		}, false},
		{"ResponseChunkData", func(c *gin.Context) error {
			return ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.completed"}, "{}")
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, status := newRejectWriteContext(t)
			err := tc.write(c)
			require.Error(t, err, "a rejected write must reach the caller")
			observation := status.Observation()
			assert.False(t, observation.DownstreamTerminalFlushed,
				"a terminal that was never written did not reach the client")
			assert.Equal(t, relaycommon.StreamCancelSourceWriteError, observation.CancelSource)
			assert.True(t, status.HandlingFailed())
		})
	}
}

// A wrapper can report no flush error while the writer it wraps recorded one.
// The walk must reach the inner writer instead of stopping at the outer one.
func TestFlushWriter_SurfacesNestedFlushError(t *testing.T) {
	inner := errors.New("inner flush failed")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	SetEventStreamHeaders(c)
	status := relaycommon.NewStreamStatus()
	commonSetStatus(c, status)
	// Two layered wrappers: the outer one reports no error, the inner one does.
	// A walk that stops at the first FlushError member would miss it.
	c.Writer = &flushErrorWriter{
		ResponseWriter: &flushErrorWriter{ResponseWriter: c.Writer, err: inner},
		err:            nil,
	}

	err := StringData(c, `{"type":"message_stop"}`)

	require.Error(t, err)
	assert.ErrorIs(t, err, inner)
	assert.False(t, status.Observation().DownstreamTerminalFlushed)
}

func TestClaudeChunkData_ReturnsErrorOnCancelledContext(t *testing.T) {
	requestCtx, cancelRequest := contextWithCancel(t)
	cancelRequest()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestCtx)
	status := relaycommon.NewStreamStatus()
	commonSetStatus(c, status)

	err := ClaudeChunkData(c, dto.ClaudeResponse{Type: "content_block_delta"}, "{}")

	require.Error(t, err, "a canceled request must not report the frame as sent")
	assert.False(t, status.Observation().DownstreamTerminalFlushed)
}

func TestClaudeData_ReturnsMarshalError(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	SetEventStreamHeaders(c)
	status := relaycommon.NewStreamStatus()
	commonSetStatus(c, status)

	err := ClaudeData(c, dto.ClaudeResponse{Type: "message_stop", Error: make(chan int)})

	require.Error(t, err)
	assert.False(t, status.Observation().DownstreamTerminalFlushed,
		"a payload that failed to serialize never reached the client")
}

// hangingUpWriter cancels the request context and refuses a write, which is the
// shape a client hanging up on that very frame produces: the context was not
// done when the helper checked it and is done by the time the write fails.
type hangingUpWriter struct {
	gin.ResponseWriter
	cancel context.CancelFunc
}

func (w *hangingUpWriter) Write([]byte) (int, error) {
	w.cancel()
	return 0, errors.New("client connection is gone")
}

func (w *hangingUpWriter) WriteString(string) (int, error) {
	w.cancel()
	return 0, errors.New("client connection is gone")
}

// A closing frame refused because the client is already gone is the client
// having left, not a failure of this relay. Every content frame the client
// asked for was flushed before it, and the refused frame carried only the end
// marker. The refusal can arrive on either side of one race — writeStreamError
// returns before rendering once the request context is done, and the write
// itself fails when it becomes done in between — and both sides must leave the
// consume log reading ok.
func TestStreamClosingFrameRefusedAfterTheClientLeftReadsOk(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write func(t *testing.T, c *gin.Context)
	}{
		{
			name: "short circuit",
			write: func(t *testing.T, c *gin.Context) {
				require.Error(t, Done(c), "a gone client refuses the closing frame")
			},
		},
		{
			name: "refused after the context became done",
			write: func(t *testing.T, c *gin.Context) {
				require.Error(t, Done(c), "the write itself failed")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestCtx, cancelRequest := contextWithCancel(t)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
			status := relaycommon.NewStreamStatus()
			// The scan finished on its own before the closing frame: the
			// upstream body reached EOF and every frame it carried flushed.
			status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
			commonSetStatus(c, status)
			if tc.name == "short circuit" {
				cancelRequest()
				c.Writer = &rejectWriteWriter{ResponseWriter: c.Writer}
			} else {
				c.Writer = &hangingUpWriter{ResponseWriter: c.Writer, cancel: cancelRequest}
			}

			tc.write(t, c)

			assert.False(t, status.HandlingFailed(),
				"a write the client's departure refused is not this relay's failure")
			assert.False(t, status.IncompleteEnd(),
				"the answer was flushed before the closing frame, so the stream is not cut short")

			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, StreamStatus: status}
			logged := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"]
			require.NotNil(t, logged, "the consume log must carry the stream status")
			assert.Equal(t, "ok", logged.(map[string]any)["status"],
				"the log and the health sample must read the same departure")
		})
	}
}

// The excuse above covers the frame that ends the stream and nothing else. A
// content frame refused for the same reason carried answer text the client
// never read, so it stays a handling failure however the request context reads.
// Without that limit a client could drop a delta frame and still be logged ok.
func TestStreamContentFrameRefusedAfterTheClientLeftIsAFailure(t *testing.T) {
	requestCtx, cancelRequest := contextWithCancel(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
	c.Writer = &hangingUpWriter{ResponseWriter: c.Writer, cancel: cancelRequest}
	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	commonSetStatus(c, status)

	require.Error(t, StringData(c, `{"delta":"a frame the client never read"}`))

	assert.True(t, status.HandlingFailed(),
		"a refused content frame lost answer text, whichever reason the stream ends with")
	assert.True(t, status.IncompleteEnd(), "the client was left short of the answer")
}

// An empty classification reads the frame that was written, so a caller that
// only forwards bytes gets the same verdict StringData gives.
func TestStringDataClassifiedDefaultsToTheWrittenFrame(t *testing.T) {
	for _, tc := range []struct {
		name     string
		frame    string
		refunded bool
	}{
		{
			name:  "conclusion frame",
			frame: `{"id":"x","object":"chat.completion.chunk","choices":[{"delta":{},"finish_reason":"stop","index":0}]}`,
		},
		{
			name:     "content frame",
			frame:    `{"delta":"a frame the client never read"}`,
			refunded: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestCtx, cancelRequest := contextWithCancel(t)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
			c.Writer = &hangingUpWriter{ResponseWriter: c.Writer, cancel: cancelRequest}
			status := relaycommon.NewStreamStatus()
			status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
			commonSetStatus(c, status)

			require.Error(t, StringDataClassified(c, tc.frame, ""))

			assert.Equal(t, tc.refunded, status.HandlingFailed())
		})
	}
}

// The conclusion of the answer can be written in a frame that has no event
// name: the chat finish_reason chunk, the Gemini candidate frame. A client that
// hangs up on one of those lost no content, because every chunk before it
// flushed, so a refusal of it settles like a named closing frame does.
func TestStreamContentConclusionRefusedAfterTheClientLeftReadsOk(t *testing.T) {
	for _, frame := range []string{
		`{"id":"x","object":"chat.completion.chunk","choices":[{"delta":{},"finish_reason":"stop","index":0}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"STOP","index":0}]}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
	} {
		t.Run(frame[:24], func(t *testing.T) {
			requestCtx, cancelRequest := contextWithCancel(t)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
			c.Writer = &hangingUpWriter{ResponseWriter: c.Writer, cancel: cancelRequest}
			status := relaycommon.NewStreamStatus()
			status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
			commonSetStatus(c, status)

			require.Error(t, StringData(c, frame))

			assert.False(t, status.HandlingFailed(),
				"the frame carried the answer's conclusion, and every chunk before it flushed")
			assert.False(t, status.IncompleteEnd(),
				"a client that read the answer has nothing left to lose from the closing frame")
		})
	}
}

// A conclusion frame is a closing frame only when it carries no output. A chat
// tool call and a Gemini functionCall are output the client reads exactly as it
// reads text, so a frame stating the conclusion and delivering one is a content
// frame: refusing it loses the call the client never read, and the request is
// refunded. A delta that only names the speaker is the bookkeeping member: it
// is not output, so a refusal of that frame still settles.
func TestStreamStructuredContentConclusionRefusedAfterTheClientLeftIsAFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		frame      string
		refunded   bool
		whyRefunds string
	}{
		{
			name:       "chat tool call",
			frame:      `{"id":"x","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}]}`,
			refunded:   true,
			whyRefunds: "the tool call is the answer, and the client never read it",
		},
		{
			name:       "gemini function call part",
			frame:      `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"Paris"}}}]},"finishReason":"STOP","index":0}]}`,
			refunded:   true,
			whyRefunds: "the function call part is the answer, and the client never read it",
		},
		{
			name:       "gemini empty part object",
			frame:      `{"candidates":[{"content":{"role":"model","parts":[{}]},"finishReason":"STOP","index":0}]}`,
			whyRefunds: "an empty part states nothing, so the frame only states the conclusion",
		},
		{
			name:       "chat delta naming only the speaker",
			frame:      `{"id":"x","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":"stop"}]}`,
			whyRefunds: "the role is bookkeeping, so this frame only states the conclusion",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestCtx, cancelRequest := contextWithCancel(t)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
			c.Writer = &hangingUpWriter{ResponseWriter: c.Writer, cancel: cancelRequest}
			status := relaycommon.NewStreamStatus()
			status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
			commonSetStatus(c, status)

			require.Error(t, StringData(c, tc.frame))

			if tc.refunded {
				assert.True(t, status.HandlingFailed(), tc.whyRefunds)
				assert.True(t, status.IncompleteEnd(), "the client was left short of the answer")
				return
			}
			assert.False(t, status.HandlingFailed(), tc.whyRefunds)
			assert.False(t, status.IncompleteEnd(), "nothing the client still needed was in the frame")
		})
	}
}

// The scan that recognises a conclusion is bounded, so a content delta of
// megabytes costs nothing: StringData never parses a frame past the bound, and
// the conclusion predicate is not consulted for it.
func TestStreamLongContentFrameIsNotScannedForAConclusion(t *testing.T) {
	requestCtx, cancelRequest := contextWithCancel(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
	c.Writer = &hangingUpWriter{ResponseWriter: c.Writer, cancel: cancelRequest}
	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	commonSetStatus(c, status)

	long := `{"delta":"` + strings.Repeat("a", 64<<10) + `"}`
	require.Greater(t, len(long), maxNamedFrameLength, "the frame is past the bound")
	require.Error(t, StringData(c, long))

	assert.True(t, status.HandlingFailed(), "a long frame is a content delta and keeps the plain rule")
}

// A departure in the middle of the answer is a different fact, and the rule
// above must not reach it: the client lost frames it never read. The scanner
// records client_gone for the abandoned body, which is outside the normal
// whitelist, so the consume log keeps reading error even after the closing
// frame is refused for the same gone client.
func TestStreamMidStreamDepartureStillReadsError(t *testing.T) {
	requestCtx, cancelRequest := contextWithCancel(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, DisablePing: true}
	// The body itself, not a NopCloser around it: cleanup closes it to unblock
	// the read, and a NopCloser would swallow that Close and never return.
	resp := &http.Response{Body: newAwaitingBody("data: {\"delta\":\"half an answer\"}\n")}

	go func() {
		time.Sleep(10 * time.Millisecond)
		cancelRequest()
	}()
	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
		_ = StringData(c, data)
	})

	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason(),
		"the scanner records the departure it saw")
	// The lane still writes its closing frame into the connection that left.
	_ = Done(c)

	assert.True(t, info.StreamStatus.IncompleteEnd(),
		"a stream the client abandoned mid-answer was cut short")
	logged := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"]
	require.NotNil(t, logged, "the consume log must carry the stream status")
	assert.Equal(t, "error", logged.(map[string]any)["status"])
}
