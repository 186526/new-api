package zhipu

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingStreamWriter refuses every write, the way a connection the client
// already closed does, and never reports the client gone, so only the write
// error can end the stream.
type failingStreamWriter struct {
	*httptest.ResponseRecorder
}

func (*failingStreamWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (*failingStreamWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (*failingStreamWriter) WriteHeaderNow()                 {}
func (w *failingStreamWriter) Status() int                   { return w.ResponseRecorder.Code }
func (w *failingStreamWriter) Size() int                     { return w.ResponseRecorder.Body.Len() }
func (w *failingStreamWriter) Written() bool                 { return w.ResponseRecorder.Code != 0 }
func (*failingStreamWriter) Flush()                          {}
func (*failingStreamWriter) CloseNotify() <-chan bool        { return make(chan bool) }
func (*failingStreamWriter) Pusher() http.Pusher             { return nil }
func (*failingStreamWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}

// zhipuStreamHandler answers with a non-nil usage whenever it reports no
// error: the caller reads usage.CompletionTokenDetails on that path, so a
// stream that ends before the meta frame must still return one.
func TestZhipuStreamHandlerReturnsUsageOnEveryExit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name     string
		canceled bool
		wantErr  bool
	}{
		{name: "canceled request", canceled: true, wantErr: false},
		{name: "live request", canceled: false, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			if tc.canceled {
				cancel()
			}
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
			c.Writer = &failingStreamWriter{ResponseRecorder: recorder}

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader("data: hello\n")),
			}
			info := &relaycommon.RelayInfo{
				IsStream:    true,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "chatglm_turbo"},
			}

			usage, apiErr := zhipuStreamHandler(c, info, resp)

			require.NotNil(t, usage, "a nil usage panics the caller on a nil error")
			if tc.wantErr {
				assert.NotNil(t, apiErr, "a write error in a live request is reported")
			} else {
				assert.Nil(t, apiErr, "a client that left settles as a delivered request")
			}
			assert.Empty(t, recorder.Body.String(), "no frame reaches a writer that refuses every write")
			assert.Zero(t, usage.CompletionTokenDetails.AudioTokens)
		})
	}
}

// The line naming the channel is translated for the default Chinese log
// language, like the streaming lines next to it.
func TestZhipuStreamWriteFailureIsLoggedInChinese(t *testing.T) {
	t.Cleanup(func() { common.SetLogLanguage("") })
	common.SetLogLanguage("zh-CN")

	output := captureSysLog(t)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	helper.StreamWriteError(c, ChannelName, io.ErrClosedPipe)

	assert.Contains(t, output.String(), "zhipu 写入流失败: io: read/write on closed pipe")
}
