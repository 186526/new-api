package cloudflare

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

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// refusingCloudflareWriter refuses every write the way a client that is already
// gone does, while still answering the size and status reads gin performs.
type refusingCloudflareWriter struct {
	*httptest.ResponseRecorder
}

func (*refusingCloudflareWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (*refusingCloudflareWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (*refusingCloudflareWriter) WriteHeaderNow()                 {}
func (w *refusingCloudflareWriter) Status() int                   { return w.ResponseRecorder.Code }
func (w *refusingCloudflareWriter) Size() int                     { return w.ResponseRecorder.Body.Len() }
func (w *refusingCloudflareWriter) Written() bool                 { return w.ResponseRecorder.Code != 0 }
func (*refusingCloudflareWriter) Flush()                          {}
func (*refusingCloudflareWriter) CloseNotify() <-chan bool        { return make(chan bool) }
func (*refusingCloudflareWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}
func (*refusingCloudflareWriter) Pusher() http.Pusher { return nil }

func cloudflareStreamContext(t *testing.T, writer gin.ResponseWriter) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	if writer != nil {
		c.Writer = writer
	}
	return recorder, c
}

func newCloudflareRefusingContext(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &refusingCloudflareWriter{ResponseRecorder: recorder}
	return c
}

// doneRefusingCloudflareWriter delivers every frame but the terminal marker,
// the way a connection that breaks after the answer reached the client looks to
// the handler. Refusing the content frame instead would stop the data-handler
// goroutine before the scanner had read [DONE], so the recorded end reason would
// depend on which goroutine got there first.
type doneRefusingCloudflareWriter struct {
	gin.ResponseWriter
}

func (w *doneRefusingCloudflareWriter) Write(body []byte) (int, error) {
	if bytes.Contains(body, []byte("[DONE]")) {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(body)
}

func (w *doneRefusingCloudflareWriter) WriteString(body string) (int, error) {
	return w.Write([]byte(body))
}

func newCloudflareDoneRefusingContext(t *testing.T) *gin.Context {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
	c.Writer = &doneRefusingCloudflareWriter{ResponseWriter: c.Writer}
	return c
}

func cloudflareChatRelayInfo() *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeChatCompletions,
		IsStream:  true,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "@cf/meta/llama-3.1-8b-instruct",
		},
	}
	info.SetEstimatePromptTokens(7)
	return info
}

func cloudflareChatStream() io.ReadCloser {
	return io.NopCloser(strings.NewReader(
		"data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\ndata: [DONE]\n\n"))
}

// TestChatStreamReportsARefusedDone covers the chat lane, which scans the
// upstream body itself: no stream status is published for recordWriteFailure to
// reach, so a refused terminal frame is returned instead of reported as a
// success.
func TestChatStreamReportsARefusedDone(t *testing.T) {
	c := newCloudflareRefusingContext(t)
	info := cloudflareChatRelayInfo()
	info.StreamStatus = relaycommon.NewStreamStatus()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       cloudflareChatStream(),
	}

	apiErr, usage := cfStreamHandler(c, info, resp)

	if apiErr == nil {
		t.Fatal("a refused terminal frame was reported as a success")
	}
	if apiErr.GetErrorCode() != types.ErrorCodeBadResponse {
		t.Errorf("error code = %q, want %q", apiErr.GetErrorCode(), types.ErrorCodeBadResponse)
	}
	if !types.IsSkipRetryError(apiErr) {
		t.Error("the write failure must not be retried")
	}
	if !errors.Is(apiErr, io.ErrClosedPipe) {
		t.Errorf("the error must carry the write failure itself, got %v", apiErr)
	}
	if usage == nil {
		t.Error("usage = nil, want the streamed answer counted")
	}
	if info.StreamStatus.DeliveredTerminal() {
		t.Error("a stream whose terminal frame never flushed cannot report a delivered terminal")
	}
}

// TestChatStreamHealthyBodyIsUnchanged pins the bytes a healthy client reads:
// the frame the upstream sent, followed by the terminal marker and nothing else.
func TestChatStreamHealthyBodyIsUnchanged(t *testing.T) {
	recorder, c := cloudflareStreamContext(t, nil)
	info := cloudflareChatRelayInfo()
	info.StreamStatus = relaycommon.NewStreamStatus()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       cloudflareChatStream(),
	}

	apiErr, _ := cfStreamHandler(c, info, resp)
	if apiErr != nil {
		t.Fatalf("cfStreamHandler() error: %v", apiErr)
	}

	body := recorder.Body.String()
	if !strings.HasSuffix(body, "data: [DONE]\n\n") {
		t.Fatalf("body does not end with the terminal marker: %q", body)
	}
	if strings.Count(body, "data: ") != 2 {
		t.Errorf("frames = %d, want the one delta plus the terminal marker", strings.Count(body, "data: "))
	}
	if !strings.HasPrefix(body, "data: {") || !strings.Contains(body, "\"delta\":{\"content\":\"Hello\"}") {
		t.Errorf("the delta frame changed: %q", body)
	}
}

// TestCompletionsStreamKeepsADeliveredAnswer covers the completions lane, which
// runs on StreamScannerHandler: the helper already recorded the refused [DONE]
// on the status the scanner published, so the handler logs it and returns nil.
func TestCompletionsStreamKeepsADeliveredAnswer(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	var logs bytes.Buffer
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logs
	t.Cleanup(func() { gin.DefaultErrorWriter = previousWriter })

	c := newCloudflareDoneRefusingContext(t)
	info := newCompletionsRelayInfo(true)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader(
			"data: {\"response\":\"The answer\"}\n\ndata: [DONE]\n\n")),
	}

	apiErr, _ := cfCompletionsStreamHandler(c, info, resp)

	if apiErr != nil {
		t.Fatalf("a delivered answer was refunded on its terminal frame: %v", apiErr)
	}
	if info.StreamStatus == nil {
		t.Fatal("the scanner published no stream status")
	}
	if !info.StreamStatus.HandlingFailed() {
		t.Error("the refused [DONE] was not recorded as the handling failure it is")
	}
	if got := info.StreamStatus.Observation().CancelSource; got != relaycommon.StreamCancelSourceWriteError {
		t.Errorf("cancel source = %q, want %q", got, relaycommon.StreamCancelSourceWriteError)
	}

	// The refusal is observable on its own: this lane logs the failed write
	// instead of returning it, so the log line is what pins the branch. Without
	// it the status assertions above stay green off the helper alone.
	if !strings.Contains(logs.String(), "error_writing_stream_done") {
		t.Error("a refused [DONE] must be logged by the handler")
	}
	if !strings.Contains(logs.String(), io.ErrClosedPipe.Error()) {
		t.Errorf("the log line must name the write failure, got %q", logs.String())
	}
}
