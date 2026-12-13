package xunfei

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
)

// refusingAnswerWriter accepts the headers and refuses the body, the way a
// connection the client already closed looks to the handler.
type refusingAnswerWriter struct {
	gin.ResponseWriter
}

func (w *refusingAnswerWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// fixedXunfeiAnswer serves one complete answer through the socket seam, so the
// non-streaming handler runs without a live websocket.
func fixedXunfeiAnswer(t *testing.T) {
	t.Helper()
	original := xunfeiOpenUpstream
	t.Cleanup(func() { xunfeiOpenUpstream = original })
	xunfeiOpenUpstream = func(dto.GeneralOpenAIRequest, string, string, string) (chan XunfeiChatResponse, chan bool, chan struct{}, error) {
		// The frame and the stop share one unbuffered channel pair, and the stop
		// is only sent after the handler took the frame, so the select cannot
		// choose the stop first and lose the answer.
		dataChan := make(chan XunfeiChatResponse)
		stopChan := make(chan bool)
		var frame XunfeiChatResponse
		frame.Payload.Choices.Text = []XunfeiChatResponseTextItem{{Content: "a refused answer"}}
		frame.Payload.Usage.Text = dto.Usage{PromptTokens: 4, CompletionTokens: 3, TotalTokens: 7}
		go func() {
			dataChan <- frame
			stopChan <- true
		}()
		return dataChan, stopChan, make(chan struct{}), nil
	}
}

func newXunfeiTestContext(t *testing.T) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return recorder, c
}

// TestAnswerReportsTheWriteThatFailed pins the non-streaming chat answer. The
// body is the whole answer, so a refused write leaves the client with nothing;
// returning success would bill the request and log an ok status for an answer
// that never arrived.
func TestAnswerReportsTheWriteThatFailed(t *testing.T) {
	fixedXunfeiAnswer(t)
	recorder, c := newXunfeiTestContext(t)
	c.Writer = &refusingAnswerWriter{ResponseWriter: c.Writer}

	usage, apiErr := xunfeiHandler(c, dto.GeneralOpenAIRequest{Model: "generalv3.5"}, "app", "secret", "key")

	if apiErr == nil {
		t.Fatal("a refused write must be reported, not settled as delivered")
	}
	if usage == nil {
		t.Error("usage = nil, want the usage the frames carried")
	}
	if got := recorder.Body.String(); got != "" {
		t.Errorf("client body = %q, want nothing: the write was refused", got)
	}
}

// TestHealthyAnswerKeepsItsBytes pins the answer on a writer that accepts it,
// so reporting the failure did not change what a healthy client reads.
func TestHealthyAnswerKeepsItsBytes(t *testing.T) {
	fixedXunfeiAnswer(t)
	recorder, c := newXunfeiTestContext(t)

	usage, apiErr := xunfeiHandler(c, dto.GeneralOpenAIRequest{Model: "generalv3.5"}, "app", "secret", "key")

	if apiErr != nil {
		t.Fatalf("xunfeiHandler() error: %v", apiErr)
	}
	if usage == nil || usage.TotalTokens != 7 {
		t.Fatalf("usage = %#v, want the 7 tokens the frames carried", usage)
	}
	if got := recorder.Body.String(); got == "" {
		t.Error("client body is empty, want the answer the frames carried")
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
}
