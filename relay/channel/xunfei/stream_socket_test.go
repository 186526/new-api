package xunfei

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
)

// goneStreamWriter reports the client gone at once, so gin's Stream returns
// without running another step and the handler's deferred close(done) is the
// only thing left to release the upstream socket.
type goneStreamWriter struct {
	gin.ResponseWriter
	gone chan bool
}

func (w *goneStreamWriter) CloseNotify() <-chan bool { return w.gone }

func (w *goneStreamWriter) Flush() {}

// refusingStreamWriter refuses every write and never reports the client gone,
// so a write error is the only thing that can end the stream.
type refusingStreamWriter struct {
	gin.ResponseWriter
}

func (w *refusingStreamWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func (w *refusingStreamWriter) Flush() {}

func (w *refusingStreamWriter) CloseNotify() <-chan bool { return make(chan bool) }

func newXunfeiStreamContext(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(context.Background())
	return c
}

// TestStreamClientGoneReleasesTheSocket pins the streaming path's leak. A
// stream's client leaves all the time; gin's Stream returns on CloseNotify
// without another step, the handler's deferred close(done) runs, and that is
// the only signal the reader gets. A reader blocked in ReadMessage that cannot
// be interrupted there keeps the upstream socket open for the whole life of the
// upstream answer.
func TestStreamClientGoneReleasesTheSocket(t *testing.T) {
	socketURL, handlerDone := framesUpstream(t)
	dialThrough(t, socketURL, nil)
	gone := make(chan bool)
	c := newXunfeiStreamContext(t)
	c.Writer = &goneStreamWriter{ResponseWriter: c.Writer, gone: gone}
	close(gone)

	_, apiErr := xunfeiStreamHandler(c, dto.GeneralOpenAIRequest{Model: "generalv3.5"}, "app", "secret", "key")
	if apiErr != nil {
		t.Fatalf("xunfeiStreamHandler() error = %v, want a client that left to settle quietly", apiErr)
	}

	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the upstream socket is still open after the client left: the stream leaked it")
	}
}

// TestStreamWriteFailureClosesTheSocket pins the other exit. The upstream
// frame arrives and the client's write refuses it, so the handler leaves
// through the write error and not through CloseNotify; the socket the handler
// opened must be closed on that path too, with the upstream answer still
// waiting to be read.
func TestStreamWriteFailureClosesTheSocket(t *testing.T) {
	socketURL, handlerDone := framesUpstream(t, `{"payload":{"choices":{"text":[{"content":"hi"}]}}}`)
	dialThrough(t, socketURL, nil)
	c := newXunfeiStreamContext(t)
	c.Writer = &refusingStreamWriter{ResponseWriter: c.Writer}

	_, apiErr := xunfeiStreamHandler(c, dto.GeneralOpenAIRequest{Model: "generalv3.5"}, "app", "secret", "key")
	if apiErr == nil {
		t.Fatal("a refused write must be reported, not settled as delivered")
	}

	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the upstream socket is still open after the stream write failed")
	}
}
