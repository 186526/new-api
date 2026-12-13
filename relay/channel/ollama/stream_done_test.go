package ollama

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusingOllamaWriter refuses every write the way a client that is already
// gone does.
type refusingOllamaWriter struct {
	*httptest.ResponseRecorder
}

func (*refusingOllamaWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (*refusingOllamaWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (*refusingOllamaWriter) WriteHeaderNow()                 {}
func (w *refusingOllamaWriter) Status() int                   { return w.ResponseRecorder.Code }
func (w *refusingOllamaWriter) Size() int                     { return w.ResponseRecorder.Body.Len() }
func (w *refusingOllamaWriter) Written() bool                 { return w.ResponseRecorder.Code != 0 }
func (*refusingOllamaWriter) Flush()                          {}
func (*refusingOllamaWriter) CloseNotify() <-chan bool        { return make(chan bool) }
func (*refusingOllamaWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}
func (*refusingOllamaWriter) Pusher() http.Pusher { return nil }

// TestOllamaStreamReportsARefusedDone covers the lane's own scan: no stream
// status is published for recordWriteFailure to reach, so a refused [DONE] must
// be returned instead of reported as a success.
func TestOllamaStreamReportsARefusedDone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Writer = &refusingOllamaWriter{ResponseRecorder: recorder}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/chat", nil)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body: io.NopCloser(strings.NewReader(
			`{"model":"qwen3-coder","created_at":"2026-05-27T12:00:00Z","message":{"content":"hi"},"done":true,"done_reason":"stop","prompt_eval_count":5,"eval_count":7}` + "\n")),
	}

	usage, apiErr := ollamaStreamHandler(c, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "qwen3-coder"},
	}, resp)

	require.NotNil(t, apiErr, "a refused terminal frame must be returned")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr), "the write failure must not be retried")
	assert.ErrorIs(t, apiErr, io.ErrClosedPipe, "the error must carry the write failure itself")
	require.NotNil(t, usage, "the answer still counts")
	assert.Equal(t, 12, usage.TotalTokens)
}

// TestOllamaStreamHealthyBodyIsUnchanged pins the bytes a healthy client reads:
// every delta, the stop frame, the usage frame and one terminal marker.
func TestOllamaStreamHealthyBodyIsUnchanged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/chat", nil)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body: io.NopCloser(strings.NewReader(
			`{"model":"qwen3-coder","created_at":"2026-05-27T12:00:00Z","message":{"content":"hi"},"done":true,"done_reason":"stop","prompt_eval_count":5,"eval_count":7}` + "\n")),
	}

	_, apiErr := ollamaStreamHandler(c, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "qwen3-coder"},
	}, resp)
	require.Nil(t, apiErr)

	body := recorder.Body.String()
	assert.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"), "body must end on the terminal marker")
	assert.Contains(t, body, `"content":"hi"`)
	assert.Equal(t, 1, strings.Count(body, "data: [DONE]"), "exactly one terminal marker")
}
