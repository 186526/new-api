package middleware

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type hookDeliveryWriter struct {
	gin.ResponseWriter
	writeErr error
	flushErr error
	cancel   context.CancelFunc
	short    bool
	writes   int
	flushes  int
}

func (writer *hookDeliveryWriter) Write(data []byte) (int, error) {
	writer.writes++
	if writer.cancel != nil {
		writer.cancel()
	}
	if writer.short {
		return len(data) - 1, nil
	}
	if writer.writeErr != nil {
		return 0, writer.writeErr
	}
	return writer.ResponseWriter.Write(data)
}

func (writer *hookDeliveryWriter) Flush() {
	writer.flushes++
	writer.ResponseWriter.Flush()
}

func (writer *hookDeliveryWriter) FlushError() error { return writer.flushErr }

func TestHookResponseWriterReportsFirstFrameFailure(t *testing.T) {
	for _, test := range []struct {
		name       string
		writeErr   error
		flushErr   error
		short      bool
		behindGin  bool
		disconnect bool
		want       error
	}{
		{name: "buffered", writeErr: io.ErrClosedPipe, flushErr: io.ErrUnexpectedEOF, want: io.ErrClosedPipe},
		{name: "short write", short: true, want: io.ErrShortWrite},
		{name: "failed flush", flushErr: io.ErrUnexpectedEOF, want: io.ErrUnexpectedEOF},
		{name: "failure behind gin", behindGin: true, flushErr: io.ErrUnexpectedEOF, want: io.ErrUnexpectedEOF},
		{name: "disconnect at EOF", disconnect: true, writeErr: io.ErrClosedPipe, want: io.ErrClosedPipe},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", nil)
			sink := &hookDeliveryWriter{ResponseWriter: c.Writer, writeErr: test.writeErr, flushErr: test.flushErr, short: test.short}
			if test.disconnect {
				sink.cancel = cancel
			}
			writer := &hookResponseWriter{ResponseWriter: sink}
			if test.behindGin {
				wrapped, _ := gin.CreateTestContext(sink)
				writer.ResponseWriter = wrapped.Writer
			}
			c.Writer = writer
			helper.SetEventStreamHeaders(c)
			status := relaycommon.NewStreamStatus()
			status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
			common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)

			require.ErrorIs(t, helper.Done(c), test.want)
			require.False(t, status.Observation().DownstreamTerminalFlushed)
			require.Equal(t, relaycommon.StreamCancelSourceWriteError, status.Observation().CancelSource)
			require.Equal(t, !test.disconnect, status.IncompleteEnd())
			flushes := sink.flushes
			_, err := writer.WriteString("another frame")
			require.ErrorIs(t, err, test.want)
			writer.Flush()
			writer.finish(ctx, c)
			require.Equal(t, 1, sink.writes)
			require.Equal(t, flushes, sink.flushes)
		})
	}
}

func TestHookResponseWriterStopsAfterOverflowFailure(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	sink := &hookDeliveryWriter{ResponseWriter: c.Writer, writeErr: io.ErrClosedPipe}
	writer := &hookResponseWriter{ResponseWriter: sink}
	_, err := writer.WriteString("prefix")
	require.NoError(t, err)
	_, err = writer.Write(make([]byte, hookResponseRewriteLimit))
	require.ErrorIs(t, err, io.ErrClosedPipe)
	_, err = writer.WriteString("tail")
	require.ErrorIs(t, err, io.ErrClosedPipe)
	writer.Flush()
	require.Equal(t, 1, sink.writes)
	require.Zero(t, sink.flushes)
}

func TestHookResponseWriterHeaderRewriteKeepsBody(t *testing.T) {
	if !hookjs.Bundled() {
		t.Skip("requires the hookjs_wasi runtime")
	}
	require.NoError(t, hookjs.Load(map[string]string{
		"headers": `function responseHook() {
			return {action: "rewrite", headers: {"X-Hook-Result": ["ok"]}};
		}`,
	}))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(map[string]string{})) })
	recorder, c := hookTestContextWithRecorder(t, `{"model":"chat"}`)
	writer := &hookResponseWriter{
		ResponseWriter: c.Writer,
		responseChain:  []hookScope{{scope: hookjs.Scope{Level: hookjs.ScopeGlobal, Key: "headers"}}},
	}
	const body = `{"answer":"preserve this response"}`
	_, err := writer.WriteString(body)
	require.NoError(t, err)
	writer.finish(t.Context(), c)
	require.Equal(t, "ok", recorder.Header().Get("X-Hook-Result"))
	require.Equal(t, body, recorder.Body.String())
	require.Equal(t, strconv.Itoa(len(body)), recorder.Header().Get("Content-Length"))
}
