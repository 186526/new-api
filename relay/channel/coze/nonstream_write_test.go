package coze

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// refusingChatWriter accepts the headers and refuses the body, the way a
// connection the client already closed looks to the handler.
type refusingChatWriter struct {
	gin.ResponseWriter
}

func (w *refusingChatWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// TestChatAnswerReportsTheWriteThatFailed pins the non-streaming chat answer:
// the body is the whole answer, so a refused write leaves the client with
// nothing and the handler must report it rather than settle as delivered.
func TestChatAnswerReportsTheWriteThatFailed(t *testing.T) {
	recorder, c := cozeTestContext(t, "https://coze.example")
	c.Writer = &refusingChatWriter{ResponseWriter: c.Writer}
	info := cozeTestRelayInfo("https://coze.example")
	c.Set("coze_input_count", 3)
	c.Set("coze_output_count", 2)
	c.Set("coze_token_count", 5)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"code":0,"data":[{"id":"m1","role":"assistant","type":"answer","content":"a refused answer","created_at":1700000000}]}`)),
	}

	usage, apiErr := cozeChatHandler(c, info, resp)

	if apiErr == nil {
		t.Fatal("a refused write must be reported, not settled as delivered")
	}
	if usage != nil {
		t.Errorf("usage = %#v, want nil on a failed write", usage)
	}
	if got := recorder.Body.String(); got != "" {
		t.Errorf("client body = %q, want nothing: the write was refused", got)
	}
}
