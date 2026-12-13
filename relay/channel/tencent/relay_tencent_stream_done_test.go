package tencent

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

// refusingTencentWriter refuses every write the way a client that is already
// gone does.
type refusingTencentWriter struct {
	*httptest.ResponseRecorder
}

func (*refusingTencentWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (*refusingTencentWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (*refusingTencentWriter) WriteHeaderNow()                 {}
func (w *refusingTencentWriter) Status() int                   { return w.ResponseRecorder.Code }
func (w *refusingTencentWriter) Size() int                     { return w.ResponseRecorder.Body.Len() }
func (w *refusingTencentWriter) Written() bool                 { return w.ResponseRecorder.Code != 0 }
func (*refusingTencentWriter) Flush()                          {}
func (*refusingTencentWriter) CloseNotify() <-chan bool        { return make(chan bool) }
func (*refusingTencentWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}
func (*refusingTencentWriter) Pusher() http.Pusher { return nil }

func tencentStreamBody() io.ReadCloser {
	return io.NopCloser(strings.NewReader(
		"data: {\"Choices\":[{\"Delta\":{\"Content\":\"hi\"},\"FinishReason\":\"stop\"}],\"Usage\":{\"PromptTokens\":3,\"CompletionTokens\":2,\"TotalTokens\":5}}\n\n"))
}

// TestTencentStreamReportsARefusedDone covers the lane's own scan: no stream
// status is published for recordWriteFailure to reach, so a refused [DONE] must
// be returned instead of reported as a success.
func TestTencentStreamReportsARefusedDone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Writer = &refusingTencentWriter{ResponseRecorder: recorder}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "hunyuan"}}
	info.SetEstimatePromptTokens(3)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       tencentStreamBody(),
	}

	usage, apiErr := tencentStreamHandler(c, info, resp)

	require.NotNil(t, apiErr, "a refused terminal frame must be returned")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr), "the write failure must not be retried")
	assert.ErrorIs(t, apiErr, io.ErrClosedPipe, "the error must carry the write failure itself")
	require.NotNil(t, usage, "the answer still counts")
}

// TestTencentStreamHealthyBodyIsUnchanged pins the bytes a healthy client reads.
func TestTencentStreamHealthyBodyIsUnchanged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "hunyuan"}}
	info.SetEstimatePromptTokens(3)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       tencentStreamBody(),
	}

	_, apiErr := tencentStreamHandler(c, info, resp)
	require.Nil(t, apiErr)

	body := recorder.Body.String()
	assert.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"), "body must end on the terminal marker")
	assert.Contains(t, body, `"content":"hi"`)
}
