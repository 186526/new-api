package gemini

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

// refusingImageWriter accepts the headers and refuses the body, the way a
// connection the client already closed looks to the handler.
type refusingImageWriter struct {
	gin.ResponseWriter
}

func (w *refusingImageWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// TestImageAnswerReportsTheWriteThatFailed pins the non-streaming image answer.
// The body is the whole answer, so a refused write leaves the client with no
// image at all; returning success would bill the request and log an ok status
// for a body that never arrived. The stream path is out of this test's scope.
func TestImageAnswerReportsTheWriteThatFailed(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	c.Writer = &refusingImageWriter{ResponseWriter: c.Writer}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "imagen-4.0-generate-001"}}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"predictions":[{"bytesBase64Encoded":"aW1hZ2U=","mimeType":"image/png"}]}`)),
	}

	usage, apiErr := GeminiImageHandler(c, info, resp)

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

// TestHealthyImageAnswerKeepsItsBytes pins the bytes the answer carries on a
// writer that accepts them, so reporting the failure did not change what a
// healthy client reads.
func TestHealthyImageAnswerKeepsItsBytes(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "imagen-4.0-generate-001"}}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"predictions":[{"bytesBase64Encoded":"aW1hZ2U=","mimeType":"image/png"}]}`)),
	}

	usage, apiErr := GeminiImageHandler(c, info, resp)

	if apiErr != nil {
		t.Fatalf("GeminiImageHandler() error: %v", apiErr)
	}
	if usage == nil || usage.TotalTokens != 258 {
		t.Fatalf("usage = %#v, want one generated image counted as 258 tokens", usage)
	}
	if got := recorder.Body.String(); !strings.Contains(got, "aW1hZ2U=") {
		t.Errorf("client body = %q, want the generated image", got)
	}
}
