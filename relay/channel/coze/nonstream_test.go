package coze

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/service"
)

// cozeUpstream stands in for the three calls of a non-streaming Coze chat:
// the creation call, the status poll and the message list that carries the
// answer.
type cozeUpstream struct {
	answer string
	polls  atomic.Int32
}

func (u *cozeUpstream) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/v3/chat"):
			_, _ = io.WriteString(w, `{"code":0,"data":{"id":"chat-1","conversation_id":"conv-1"}}`)
		case strings.HasSuffix(r.URL.Path, "/v3/chat/retrieve"):
			u.polls.Add(1)
			_, _ = io.WriteString(w, `{"code":0,"data":{"status":"completed","usage":{"input_count":3,"output_count":2,"token_count":5}}}`)
		case strings.HasSuffix(r.URL.Path, "/v3/chat/message/list"):
			payload, err := json.Marshal(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{"id": "msg-1", "role": "assistant", "type": "answer", "content": u.answer, "created_at": 1700000000},
				},
			})
			if err != nil {
				t.Errorf("marshal the message list: %v", err)
				return
			}
			_, _ = w.Write(payload)
		default:
			t.Errorf("unexpected upstream path %q", r.URL.Path)
		}
	}
}

// TestNonStreamingAnswerSurvivesThePollDeadline covers the whole non-streaming
// path in the order the relay runs it: DoRequest returns the message-list
// response and the body is only read afterwards by DoResponse. The poll context
// is cancelled when DoRequest returns, so the list request has to outlive it;
// otherwise the transport aborts the still unread body and the client gets an
// empty answer for any response that does not fit in the socket buffer.
func TestNonStreamingAnswerSurvivesThePollDeadline(t *testing.T) {
	service.InitHttpClient()
	upstream := &cozeUpstream{answer: strings.Repeat("The answer keeps going. ", 32<<10)}
	server := httptest.NewServer(upstream.handler(t))
	t.Cleanup(server.Close)

	recorder, c := cozeTestContext(t, server.URL)
	info := cozeTestRelayInfo(server.URL)

	resp, err := (&Adaptor{}).DoRequest(c, info, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("DoRequest() error: %v", err)
	}
	if upstream.polls.Load() == 0 {
		t.Fatal("the chat status was never polled")
	}

	if _, apiErr := (&Adaptor{}).DoResponse(c, resp.(*http.Response), info); apiErr != nil {
		t.Fatalf("DoResponse() error: %v (client body %d bytes)", apiErr, recorder.Body.Len())
	}

	var body struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("client body is not a chat completion: %v", err)
	}
	if len(body.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(body.Choices))
	}
	if got := body.Choices[0].Message.Content; got != upstream.answer {
		t.Fatalf("answer length = %d, want the %d bytes the upstream sent (client body %d bytes)",
			len(got), len(upstream.answer), recorder.Body.Len())
	}
}
