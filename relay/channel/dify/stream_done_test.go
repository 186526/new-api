package dify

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

// refusingDifyWriter refuses every write the way a client that is already gone
// does.
type refusingDifyWriter struct {
	*httptest.ResponseRecorder
}

func (*refusingDifyWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (*refusingDifyWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (*refusingDifyWriter) WriteHeaderNow()                 {}
func (w *refusingDifyWriter) Status() int                   { return w.ResponseRecorder.Code }
func (w *refusingDifyWriter) Size() int                     { return w.ResponseRecorder.Body.Len() }
func (w *refusingDifyWriter) Written() bool                 { return w.ResponseRecorder.Code != 0 }
func (*refusingDifyWriter) Flush()                          {}
func (*refusingDifyWriter) CloseNotify() <-chan bool        { return make(chan bool) }
func (*refusingDifyWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}
func (*refusingDifyWriter) Pusher() http.Pusher { return nil }

func difyRelayInfo() *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "dify"},
	}
	info.SetEstimatePromptTokens(3)
	return info
}

func diffyStreamResponse() *http.Response {
	stream := "data: {\"event\":\"message\",\"answer\":\"Hello\"}\n\n" +
		"data: {\"event\":\"message_end\",\"metadata\":{\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}}\n\n"
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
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

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Writer = &refusingDifyWriter{ResponseRecorder: recorder}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := difyRelayInfo()

	usage, apiErr := difyStreamHandler(c, info, diffyStreamResponse())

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
// message chunk, the stop frame and one terminal marker.
func TestStreamHealthyBodyIsUnchanged(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := difyRelayInfo()

	_, apiErr := difyStreamHandler(c, info, diffyStreamResponse())
	require.Nil(t, apiErr)

	body := recorder.Body.String()
	assert.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"), "body must end on the terminal marker")
	assert.Contains(t, body, `"content":"Hello"`)
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"), "exactly one terminal marker")
}
