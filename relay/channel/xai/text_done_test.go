package xai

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

// refusingXAIWriter refuses every write the way a client that is already gone
// does.
type refusingXAIWriter struct {
	*httptest.ResponseRecorder
}

func (*refusingXAIWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (*refusingXAIWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (*refusingXAIWriter) WriteHeaderNow()                 {}
func (w *refusingXAIWriter) Status() int                   { return w.ResponseRecorder.Code }
func (w *refusingXAIWriter) Size() int                     { return w.ResponseRecorder.Body.Len() }
func (w *refusingXAIWriter) Written() bool                 { return w.ResponseRecorder.Code != 0 }
func (*refusingXAIWriter) Flush()                          {}
func (*refusingXAIWriter) CloseNotify() <-chan bool        { return make(chan bool) }
func (*refusingXAIWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}
func (*refusingXAIWriter) Pusher() http.Pusher { return nil }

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
	c.Writer = &refusingXAIWriter{ResponseRecorder: recorder}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "grok-4"},
	}
	info.SetEstimatePromptTokens(3)

	stream := "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"grok-4\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello\"},\"finish_reason\":null}]}\n\n" +
		"data: [DONE]\n\n"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}

	usage, apiErr := xAIStreamHandler(c, info, resp)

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
// chunk and one terminal marker.
func TestStreamHealthyBodyIsUnchanged(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "grok-4"},
	}
	info.SetEstimatePromptTokens(3)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader(
			"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"grok-4\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello\"},\"finish_reason\":null}]}\n\n" +
				"data: [DONE]\n\n")),
	}

	_, apiErr := xAIStreamHandler(c, info, resp)
	require.Nil(t, apiErr)

	body := recorder.Body.String()
	assert.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"), "body must end on the terminal marker")
	assert.Contains(t, body, `"content":"Hello"`)
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"), "exactly one terminal marker")
}
