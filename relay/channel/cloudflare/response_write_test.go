package cloudflare

import (
	"io"
	"net/http"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// refusingJSONWriter accepts the headers and refuses the body, the way a
// connection the client already closed looks to the handler.
type refusingJSONWriter struct {
	gin.ResponseWriter
}

func (w *refusingJSONWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// TestNonStreamingAnswerReportsTheWriteThatFailed pins the three non-stream
// answers of this adaptor. The body is the whole answer, so a refused write
// leaves the client with nothing; returning success would bill the request and
// log an ok status for an answer that never arrived.
func TestNonStreamingAnswerReportsTheWriteThatFailed(t *testing.T) {
	runs := []struct {
		name     string
		mode     int
		body     string
		response func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*types.NewAPIError, *dto.Usage)
	}{
		{
			name:     "chat",
			mode:     relayconstant.RelayModeChatCompletions,
			body:     `{"id":"c1","object":"chat.completion","created":1,"model":"@cf/meta/llama-3.1-8b-instruct","choices":[{"index":0,"message":{"role":"assistant","content":"spoons."},"finish_reason":"stop"}]}`,
			response: cfHandler,
		},
		{
			name:     "completions",
			mode:     relayconstant.RelayModeCompletions,
			body:     `{"result":{"response":"A wooden spoon."},"success":true,"errors":[]}`,
			response: cfCompletionsHandler,
		},
		{
			name:     "speech to text",
			mode:     relayconstant.RelayModeAudioTranscription,
			body:     `{"result":{"text":"a spoken answer"},"success":true,"errors":[]}`,
			response: cfSTTHandler,
		},
	}
	for _, run := range runs {
		t.Run(run.name, func(t *testing.T) {
			recorder, c := newCompletionsTestContext(t)
			c.Writer = &refusingJSONWriter{ResponseWriter: c.Writer}
			info := newCompletionsRelayInfo(false)
			info.RelayMode = run.mode
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(run.body)),
			}

			apiErr, _ := run.response(c, info, resp)

			if apiErr == nil {
				t.Fatal("a refused write must be reported, not settled as delivered")
			}
			if got := recorder.Body.String(); got != "" {
				t.Errorf("client body = %q, want nothing: the write was refused", got)
			}
		})
	}
}

// TestHealthyNonStreamingAnswerKeepsItsBytes pins the bytes the completions
// answer carries on a writer that accepts them, so reporting the failure did
// not change what a healthy client reads.
func TestHealthyNonStreamingAnswerKeepsItsBytes(t *testing.T) {
	recorder, c := newCompletionsTestContext(t)
	info := newCompletionsRelayInfo(false)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"result":{"response":"A wooden spoon."},"success":true,"errors":[]}`)),
	}

	if apiErr, _ := cfCompletionsHandler(c, info, resp); apiErr != nil {
		t.Fatalf("cfCompletionsHandler() error: %v", apiErr)
	}
	if got := recorder.Body.String(); !strings.Contains(got, `"text":"A wooden spoon."`) {
		t.Errorf("client body = %q, want the upstream answer", got)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
}
