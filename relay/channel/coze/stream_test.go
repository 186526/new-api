package coze

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// closeRecorder records how often a response body was closed, so a test can
// assert the handler released the upstream connection instead of sleeping past
// it.
type closeRecorder struct {
	io.Reader
	mu     sync.Mutex
	closes int
}

func (r *closeRecorder) Read(p []byte) (int, error) { return r.Reader.Read(p) }

func (r *closeRecorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closes++
	return nil
}

func (r *closeRecorder) closeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closes
}

func cozeTestContext(t *testing.T, baseURL string) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return recorder, c
}

func cozeTestRelayInfo(baseURL string) *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeChatCompletions,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: baseURL, ApiKey: "test-key"},
	}
	info.SetEstimatePromptTokens(3)
	return info
}

// TestCheckIfChatCompleteHonoursItsContext covers the poll deadline: a status
// read that outlives the poll context must return instead of blocking, so a
// chat stuck in progress cannot hang the request goroutine.
func TestCheckIfChatCompleteHonoursItsContext(t *testing.T) {
	service.InitHttpClient()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		_, _ = io.WriteString(w, `{"code":0,"data":{"status":"in_progress"}}`)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	_, c := cozeTestContext(t, server.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := checkIfChatComplete(ctx, &Adaptor{}, c, cozeTestRelayInfo(server.URL))
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("error = nil, want the poll context's deadline")
		}
		if !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
			t.Errorf("error = %v, want it to carry %v", err, context.DeadlineExceeded)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("checkIfChatComplete did not return after its context expired")
	}
}

// TestPollingGivesUpWhenTheChatNeverCompletes covers the loop's own deadline:
// every status read succeeds and answers in_progress, so only the poll budget
// can end the wait.
func TestPollingGivesUpWhenTheChatNeverCompletes(t *testing.T) {
	previousTimeout, previousInterval := chatCompletionTimeout, chatPollInterval
	chatCompletionTimeout, chatPollInterval = 120*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { chatCompletionTimeout, chatPollInterval = previousTimeout, previousInterval })

	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v3/chat") {
			_, _ = io.WriteString(w, `{"code":0,"data":{"id":"chat-1","conversation_id":"conv-1"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"code":0,"data":{"status":"in_progress"}}`)
	}))
	t.Cleanup(server.Close)

	_, c := cozeTestContext(t, server.URL)
	done := make(chan error, 1)
	go func() {
		_, err := (&Adaptor{}).DoRequest(c, cozeTestRelayInfo(server.URL), strings.NewReader("{}"))
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("error = nil, want the expired poll budget")
		}
		if !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
			t.Errorf("error = %v, want it to carry %v", err, context.DeadlineExceeded)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("DoRequest kept polling after its budget expired")
	}
}

// TestChatCreationClosesItsBody covers the first response of the non-streaming
// path: nothing hands its body to a handler, so the close has to happen where
// it is read or the connection stays open for the whole poll.
func TestChatCreationClosesItsBody(t *testing.T) {
	body := &closeRecorder{Reader: strings.NewReader(`{"code":0,"data":{"id":"chat-1","conversation_id":"conv-1"}}`)}
	resp := &http.Response{StatusCode: http.StatusOK, Body: body}

	response, err := readChatCreation(resp)
	if err != nil {
		t.Fatalf("readChatCreation() error: %v", err)
	}
	if response.Data.Id != "chat-1" || response.Data.ConversationId != "conv-1" {
		t.Errorf("response = %+v, want the created chat ids", response.Data)
	}
	if got := body.closeCount(); got != 1 {
		t.Errorf("chat creation body closed %d times, want exactly 1", got)
	}
}

// TestStreamFoldsCRLFFrames covers the fold itself: a frame the upstream writes
// with CRLF line endings has to reach the scanner as one data line that keeps
// its event name, and a body that ends without a trailing blank line still
// delivers its last frame.
func TestStreamFoldsCRLFFrames(t *testing.T) {
	stream := "event: conversation.message.delta\r\ndata: {\"content\":\"Hi\"}\r\n\r\n" +
		"event: conversation.chat.completed\r\ndata: {\"usage\":{\"token_count\":2}}"
	body := newCozeStreamBody(io.NopCloser(strings.NewReader(stream)))

	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("reading the folded stream failed: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	var frames []cozeStreamFrame
	for _, line := range lines {
		payload, found := strings.CutPrefix(line, "data: ")
		if !found {
			continue
		}
		var frame cozeStreamFrame
		if err := json.Unmarshal([]byte(payload), &frame); err != nil {
			t.Fatalf("folded line %q is not a frame: %v", line, err)
		}
		frames = append(frames, frame)
	}
	if len(frames) != 2 {
		t.Fatalf("frames = %d, want 2", len(frames))
	}
	if frames[0].Event != "conversation.message.delta" || string(frames[0].Payload) != `{"content":"Hi"}` {
		t.Errorf("first frame = %+v, want the delta frame with its payload", frames[0])
	}
	if frames[1].Event != "conversation.chat.completed" {
		t.Errorf("last frame event = %q, want the terminal frame even without a trailing blank line", frames[1].Event)
	}
}

// cozeStreamFrameText builds one upstream SSE frame the way Coze writes it: the
// event name on its own line, the payload on the next, then a blank line.
func cozeStreamFrameText(event, payload string) string {
	return "event: " + event + "\ndata: " + payload + "\n\n"
}

// TestStreamClosesTheUpstreamBodyWhenItStops covers the resource side of the
// stream: StreamScannerHandler owns the body and must close it once, whatever
// ended the stream. The handler used to scan the body itself and never closed
// it.
func TestStreamClosesTheUpstreamBodyWhenItStops(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := cozeStreamFrameText("conversation.message.delta", `{"content":"Hello","type":"answer"}`) +
		cozeStreamFrameText("conversation.message.completed", `{"content":"Hello","type":"answer"}`) +
		cozeStreamFrameText("conversation.chat.completed", `{"usage":{"input_count":3,"output_count":2,"token_count":5}}`)
	body := &closeRecorder{Reader: strings.NewReader(stream)}

	_, c := cozeTestContext(t, "https://api.coze.test")
	info := cozeTestRelayInfo("https://api.coze.test")
	info.IsStream = true
	info.DisablePing = true
	info.StreamStatus = nil
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       body,
	}

	usage, apiErr := cozeChatStreamHandler(c, info, resp)
	if apiErr != nil {
		t.Fatalf("cozeChatStreamHandler() error: %v", apiErr)
	}
	if got := body.closeCount(); got != 1 {
		t.Errorf("upstream body closed %d times, want exactly 1", got)
	}
	if usage == nil {
		t.Fatal("usage = nil")
	}
	if usage.TotalTokens != 5 {
		t.Errorf("total tokens = %d, want the 5 the completion frame reported", usage.TotalTokens)
	}
}

// TestStreamSendsEveryDeltaAsAChatChunk covers the payload side of the stream:
// the relay scanner delivers only data lines, so the event name has to survive
// the fold. Without it both message events reach the handler as the same
// payload shape, and the delta is never forwarded.
func TestStreamSendsEveryDeltaAsAChatChunk(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := cozeStreamFrameText("conversation.message.delta", `{"content":"Hello","type":"answer"}`) +
		cozeStreamFrameText("conversation.message.delta", `{"content":" world","type":"answer"}`) +
		cozeStreamFrameText("conversation.chat.completed", `{"usage":{"input_count":3,"output_count":2,"token_count":5}}`)

	recorder, c := cozeTestContext(t, "https://api.coze.test")
	info := cozeTestRelayInfo("https://api.coze.test")
	info.IsStream = true
	info.DisablePing = true
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}

	if _, apiErr := cozeChatStreamHandler(c, info, resp); apiErr != nil {
		t.Fatalf("cozeChatStreamHandler() error: %v", apiErr)
	}

	var streamed string
	for _, line := range strings.Split(recorder.Body.String(), "\n") {
		payload, found := strings.CutPrefix(line, "data: ")
		if !found || payload == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content *string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatalf("chunk %q is not a chat chunk: %v", payload, err)
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != nil {
				streamed += *choice.Delta.Content
			}
		}
	}
	if streamed != "Hello world" {
		t.Errorf("streamed content = %q, want %q", streamed, "Hello world")
	}
}
