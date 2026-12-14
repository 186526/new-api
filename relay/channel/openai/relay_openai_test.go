package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hangingUpAtTheFrameWriter refuses the write and cancels the request at the
// same moment, the way a client that hangs up on that frame looks to the
// helper: the context was live when the helper checked it and is done by the
// time the write fails. Every refused payload is kept so a test can tell which
// frame the client left on.
type hangingUpAtTheFrameWriter struct {
	gin.ResponseWriter
	cancel  context.CancelFunc
	refused []string
}

func (w *hangingUpAtTheFrameWriter) Write(p []byte) (int, error) {
	w.refused = append(w.refused, string(p))
	w.cancel()
	return 0, io.ErrClosedPipe
}

// TestSendStreamDataReturnsTheTransitionFrameWriteFailure covers a client that
// hangs up on the frame closing the thinking block. That frame carries content
// of the relay's own making — a `\n` — so losing it is a lost
// answer frame and a failure of this request, however the upstream chunk that
// triggered it is shaped. The write is returned rather than dropped, so the
// chunk and the frames after it are not written into the connection that just
// refused one.
func TestSendStreamDataReturnsTheTransitionFrameWriteFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	requestCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
	writer := &hangingUpAtTheFrameWriter{ResponseWriter: c.Writer, cancel: cancel}
	c.Writer = writer

	status := relaycommon.NewStreamStatus()
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)
	info := &relaycommon.RelayInfo{
		StreamStatus: status,
		ThinkingContentInfo: relaycommon.ThinkingContentInfo{
			HasSentThinkingContent: true,
		},
	}
	// The triggering chunk carries the answer's content, the shape that sends
	// the transition frame. It also states the answer's conclusion, which
	// changes nothing: the frame the write refused decides the verdict.
	data := `{"id":"chunk-1","object":"chat.completion.chunk","model":"deepseek-v4.1-flash-dedicated","choices":[{"index":0,"delta":{"content":"Answer."},"finish_reason":"stop"}]}`

	err := sendStreamData(c, info, data, false, true, data)

	require.Error(t, err, "a refused transition frame is returned instead of dropped")
	assert.ErrorIs(t, err, io.ErrClosedPipe,
		"the error is the transition frame's own refusal, not a later frame's")
	require.Len(t, writer.refused, 1, "the stream stops at the frame that was refused")
	assert.Contains(t, writer.refused[0], "/think",
		"the refused frame is the transition frame, not the chunk: %q", writer.refused[0])
	assert.True(t, status.HandlingFailed(),
		"the frame carries this relay's own content, so its loss fails the request")
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, status.Observation().CancelSource,
		"the refused write is recorded as the reason the stream ended")
	assert.Empty(t, recorder.Body.String(), "no frame reached the connection that refused a write")
}
