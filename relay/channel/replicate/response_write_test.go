package replicate

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
)

// refusingImageWriter accepts the headers and refuses the body, the way a
// connection the client already closed looks to the handler.
type refusingImageWriter struct {
	gin.ResponseWriter
}

func (w *refusingImageWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// TestImageAnswerReportsTheWriteThatFailed pins the non-streaming image
// answer: the body is the whole answer, so a refused write leaves the client
// with no image at all and the handler must report it rather than settle as
// delivered.
func TestImageAnswerReportsTheWriteThatFailed(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	c.Writer = &refusingImageWriter{ResponseWriter: c.Writer}
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "black-forest-labs/flux-schnell"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"status":"succeeded","output":["https://replicate.example/image.png"]}`)),
	}

	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)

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
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "black-forest-labs/flux-schnell"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"status":"succeeded","output":["https://replicate.example/image.png"]}`)),
	}

	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)

	if apiErr != nil {
		t.Fatalf("DoResponse() error: %v", apiErr)
	}
	if _, ok := usage.(*dto.Usage); !ok {
		t.Fatalf("usage = %#v, want *dto.Usage", usage)
	}
	if got := recorder.Body.String(); !strings.Contains(got, "https://replicate.example/image.png") {
		t.Errorf("client body = %q, want the image URL the upstream returned", got)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
}
