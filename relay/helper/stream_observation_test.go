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
	body := "data: {\"type\":\"message_start\",\"usage\":{\"input_tokens\":3}}\ndata: {\"type\":\"message_delta\"}\ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {})

	assert.Equal(t, relaycommon.StreamUsageSourceUpstream, info.StreamStatus.Observation().UsageSource)
}

func TestStreamScannerHandler_NoUsageFrameKeepsUsageSourceEmpty(t *testing.T) {
	body := "data: {\"type\":\"message_start\"}\ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))
	info.DisablePing = true

	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {})

	assert.Equal(t, relaycommon.StreamUsageSourceNone, info.StreamStatus.Observation().UsageSource)
}
