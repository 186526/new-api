package palm

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// goneClientWriter answers gin the way a browser tab that left does: its
// CloseNotify fires at once, so gin's Stream returns without running the step
// that would have taken the answer frame.
type goneClientWriter struct {
	gin.ResponseWriter
	gone chan bool
}

func (w *goneClientWriter) CloseNotify() <-chan bool { return w.gone }

func (w *goneClientWriter) Flush() {}

func newStreamContext(t *testing.T) (*httptest.ResponseRecorder, *gin.Context, *goneClientWriter) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request = request.WithContext(context.Background())
	c.Set("request_id", "test")
	gone := make(chan bool)
	writer := &goneClientWriter{ResponseWriter: c.Writer, gone: gone}
	c.Writer = writer
	return recorder, c, writer
}

func palmAnswerResponse() *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(
			`{"candidates":[{"author":"1","content":"a palm answer"}]}`,
		)),
	}
}

// TestGoneClientStreamSettlesOnlyTheTextItTook pins that a stream whose client
// left before the answer frame was handed over settles without the answer text,
// and that reading it is not a race with the goroutine that produced it. The
// text used to live in a variable of the handler that the reader goroutine
// wrote; gin's Stream returns on CloseNotify without waiting for the reader, so
// the handler read that variable while the reader was still about to write it,
// and -race reported the pair. The text now travels inside the frame, so the
// handler can only see text it took.
//
// The reader is given time to run to its write after the handler returned, and
// nothing in the test synchronises the two after the reader goroutine started,
// so the detector sees the pair whichever one lands first if the text is shared.
func TestGoneClientStreamSettlesOnlyTheTextItTook(t *testing.T) {
	recorder, c, writer := newStreamContext(t)
	// The client is gone before any frame is taken, which is the exit path
	// where the handler returns while the reader still holds the answer.
	close(writer.gone)

	apiErr, responseText := palmStreamHandler(c, palmAnswerResponse())

	if responseText != "" {
		t.Fatalf("responseText = %q, want nothing: no frame was taken", responseText)
	}
	if apiErr != nil {
		t.Fatalf("palmStreamHandler() error = %v, want a client that left to settle quietly", apiErr)
	}
	if got := recorder.Body.String(); got != "" {
		t.Fatalf("client body = %q, want nothing: the client was gone", got)
	}

	// Let the reader goroutine reach its write. A handler that shared a variable
	// with it is reported here even though its own read already returned.
	time.Sleep(200 * time.Millisecond)
}

// TestDeliveredStreamSettlesItsWholeText pins the other side of the same seam: a
// client that stays gets the answer frame and the [DONE], and the text the
// handler reports is exactly what the frame carried, so moving the text into
// the frame did not drop it from the usage estimate.
func TestDeliveredStreamSettlesItsWholeText(t *testing.T) {
	recorder, c, _ := newStreamContext(t)

	apiErr, responseText := palmStreamHandler(c, palmAnswerResponse())

	if apiErr != nil {
		t.Fatalf("palmStreamHandler() error = %v", apiErr)
	}
	if responseText != "a palm answer" {
		t.Fatalf("responseText = %q, want the answer the frame carried", responseText)
	}
	if !bytes.Contains(recorder.Body.Bytes(), []byte("a palm answer")) {
		t.Fatalf("client body = %q, want the answer frame", recorder.Body.String())
	}
	if !strings.HasSuffix(strings.TrimSpace(recorder.Body.String()), "[DONE]") {
		t.Fatalf("client body = %q, want it to end on [DONE]", recorder.Body.String())
	}
}
