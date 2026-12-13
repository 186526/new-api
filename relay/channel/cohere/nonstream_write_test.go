package cohere

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestNonStreamingAnswerReportsTheWriteThatFailed pins the non-streaming chat
// answer: the body is the whole answer, so a refused write leaves the client
// with nothing and the handler must report it rather than settle as delivered.
// The stream handler's own refusing writer lives in stream_body_close_test.go.
func TestNonStreamingAnswerReportsTheWriteThatFailed(t *testing.T) {
	recorder, c := newCohereTestContext(t)
	refusing := &refusingWriter{ResponseRecorder: recorder}
	c.Writer = refusing
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"response_id":"r1","finish_reason":"COMPLETE","text":"a refused answer","meta":{"billed_units":{"input_tokens":4,"output_tokens":3}}}`)),
	}

	usage, apiErr := cohereHandler(c, newCohereRelayInfo(), resp)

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
