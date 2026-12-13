package gemini_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// responsesStopFrame is the frame that ends a Gemini answer relayed onto the
// Responses protocol.
const responsesStopFrame = `{"candidates":[{"content":{"role":"model","parts":[{"text":"the whole answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":111,"candidatesTokenCount":222,"totalTokenCount":333},"modelVersion":"gemini-4-hydrogen"}`

// responsesUpstreamThenReadError delivers the frames and then fails the next
// read, the way a connection that breaks after a whole frame looks to the
// scanner.
func responsesUpstreamThenReadError(frames ...string) io.ReadCloser {
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: ")
		body.WriteString(frame)
		body.WriteString("\n\n")
	}
	return &responsesFailingReader{data: []byte(body.String()), err: errors.New("read failed")}
}

type responsesFailingReader struct {
	data []byte
	err  error
}

func (r *responsesFailingReader) Close() error { return nil }

func (r *responsesFailingReader) Read(p []byte) (int, error) {
	if len(r.data) > 0 {
		n := copy(p, r.data)
		r.data = r.data[n:]
		return n, nil
	}
	return 0, r.err
}

// runResponsesStream drives the Responses handler, settles the request the way
// the controller does, and returns the status with what the client read. Every
// case below shares the same outcome: the answer the client read is the whole
// answer, so exactly one terminal event closes it, no failure event is written
// over it, the stream records no soft error, and the request stays charged.
func runResponsesStream(t *testing.T, upstream io.ReadCloser) *relaycommon.RelayInfo {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{
		IsStream:        true,
		RelayMode:       relayconstant.RelayModeResponses,
		RelayFormat:     types.RelayFormatOpenAIResponses,
		RequestURLPath:  "/v1/responses",
		DisablePing:     true,
		OriginModelName: "gemini-test",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-test"},
	}
	usage, apiErr := gemini.GeminiResponsesStreamHandler(c, info, &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       upstream,
	})
	settler := &trackingBillingSettler{quota: 120}
	info.Billing = settler
	relay.RefundFailedRequestBilling(c, info, apiErr)

	require.Nil(t, apiErr, "a delivered answer must not be reported as a failure")
	require.NotNil(t, usage)
	assert.NotZero(t, usage.TotalTokens, "the usage the upstream delivered must reach settlement")
	assert.False(t, settler.refunded, "a delivered answer must stay charged")

	streamed := recorder.Body.String()
	assert.Equal(t, 1, strings.Count(streamed, "event: response.completed"), "exactly one terminal event reaches the client")
	assert.NotContains(t, streamed, "event: response.failed")

	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s outcome=%s errors=%d", info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount())
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
	assert.Zero(t, info.StreamStatus.TotalErrorCount())
	return info
}

// TestGeminiResponsesStreamReadErrorAfterFinishKeepsTheDeliveredAnswer covers an
// upstream that delivered the whole answer and then broke the connection. The
// failure must not be written over the answer the client read: the stream closes
// with response.completed instead of response.failed, records no soft error, and
// the request stays charged. Only the end reason keeps describing the transport.
func TestGeminiResponsesStreamReadErrorAfterFinishKeepsTheDeliveredAnswer(t *testing.T) {
	info := runResponsesStream(t, responsesUpstreamThenReadError(responsesStopFrame))
	assert.Equal(t, relaycommon.StreamEndReasonScannerErr, info.StreamStatus.EndReason())
}

// TestGeminiResponsesStreamMalformedAfterFinishKeepsTheDeliveredAnswer covers
// the upstream that delivered the STOP frame and then a frame that does not
// parse. Nothing the client still needed was lost, so no failure event follows
// the completed answer and the request stays charged.
func TestGeminiResponsesStreamMalformedAfterFinishKeepsTheDeliveredAnswer(t *testing.T) {
	runResponsesStream(t, io.NopCloser(strings.NewReader(
		"data: "+responsesStopFrame+"\n\ndata: {not a frame\n\n",
	)))
}
