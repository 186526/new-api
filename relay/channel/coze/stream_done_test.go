package coze

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusingCozeWriter refuses every write the way a client that is already gone
// does.
type refusingCozeWriter struct {
	*httptest.ResponseRecorder
}

func (*refusingCozeWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (*refusingCozeWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (*refusingCozeWriter) WriteHeaderNow()                 {}
func (w *refusingCozeWriter) Status() int                   { return w.ResponseRecorder.Code }
func (w *refusingCozeWriter) Size() int                     { return w.ResponseRecorder.Body.Len() }
func (w *refusingCozeWriter) Written() bool                 { return w.ResponseRecorder.Code != 0 }
func (*refusingCozeWriter) Flush()                          {}
func (*refusingCozeWriter) CloseNotify() <-chan bool        { return make(chan bool) }
func (*refusingCozeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}
func (*refusingCozeWriter) Pusher() http.Pusher { return nil }

func refusingCozeContext(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Writer = &refusingCozeWriter{ResponseRecorder: recorder}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return c
}

// TestStreamKeepsADeliveredAnswerOnARefusedDone covers the lane's terminal
// write: StreamScannerHandler publishes the status on the context, so the helper
// records the refused [DONE] on the very status the consume log reads, and the
// handler must not turn a delivered answer into a refund.
func TestStreamKeepsADeliveredAnswerOnARefusedDone(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	var logs bytes.Buffer
	previousWriter := gin.DefaultWriter
	gin.DefaultWriter = &logs
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	c := refusingCozeContext(t)
	stream := cozeStreamFrameText("conversation.message.delta", `{"content":"Hello","type":"answer"}`) +
		cozeStreamFrameText("conversation.chat.completed", `{"usage":{"input_count":3,"output_count":2,"token_count":5}}`)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := cozeTestRelayInfo("https://api.coze.test")
	info.IsStream = true
	info.DisablePing = true

	usage, apiErr := cozeChatStreamHandler(c, info, resp)

	require.Nil(t, apiErr, "a delivered answer must not be refunded on its terminal frame")
	require.NotNil(t, usage)
	require.NotNil(t, info.StreamStatus, "the scanner must publish its status")

	published, ok := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	require.True(t, ok, "the status the helpers write is on the context")
	assert.Same(t, info.StreamStatus, published, "the helper records on the status the log reads")

	assert.True(t, info.StreamStatus.HandlingFailed(), "the refused [DONE] is a handling failure")
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource)

	logged := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"]
	require.NotNil(t, logged, "the consume log must carry the stream status")
	streamInfo := logged.(map[string]any)
	assert.Equal(t, "error", streamInfo["status"])
	assert.Equal(t, string(relaycommon.StreamCancelSourceWriteError), streamInfo["cancel_source"])

	// The refusal is observable on its own: the handler logs the failed write
	// instead of returning it, so the log line is what pins the branch. Without
	// it the same status assertions stay green off the helper alone.
	assert.Contains(t, logs.String(), "error_writing_stream_done", "a refused [DONE] must be logged by the handler")
	assert.Contains(t, logs.String(), io.ErrClosedPipe.Error(), "the log line must name the write failure")
}

// TestStreamHealthyBodyIsUnchanged pins the bytes a healthy client reads: the
// delta chunk, the stop frame, the usage frame and one terminal marker.
func TestStreamHealthyBodyIsUnchanged(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder, c := cozeTestContext(t, "https://api.coze.test")
	stream := cozeStreamFrameText("conversation.message.delta", `{"content":"Hello","type":"answer"}`) +
		cozeStreamFrameText("conversation.chat.completed", `{"usage":{"input_count":3,"output_count":2,"token_count":5}}`)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := cozeTestRelayInfo("https://api.coze.test")
	info.IsStream = true
	info.DisablePing = true

	_, apiErr := cozeChatStreamHandler(c, info, resp)
	require.Nil(t, apiErr)

	body := recorder.Body.String()
	assert.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"), "body must end on the terminal marker")
	assert.Contains(t, body, `"content":"Hello"`)
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"), "exactly one terminal marker")
}
