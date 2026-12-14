package gemini_test

import (
	"bytes"
	"context"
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

// cancelAtMarkerWriter accepts the frames before marker, then cancels the
// request context and refuses the rest, the way a client that read part of the
// stream and closed the connection looks to the handler. Nothing written after
// the cancellation can reach it.
type cancelAtMarkerWriter struct {
	gin.ResponseWriter
	marker []byte
	cancel context.CancelFunc
	left   bool
}

func (w *cancelAtMarkerWriter) Write(p []byte) (int, error) {
	if w.left {
		return 0, io.ErrClosedPipe
	}
	if bytes.Contains(p, w.marker) {
		w.left = true
		w.cancel()
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(p)
}

func (w *cancelAtMarkerWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// runResponsesStreamCanceledAt drives the Responses handler over an answer the
// client read up to marker, then settles the request the way the controller
// does. The request context is the only thing that says the client left:
// ClientCanceledUpstream stays false, the way a disconnect during stream
// reading leaves it.
func runResponsesStreamCanceledAt(t *testing.T, marker string) (*relaycommon.RelayInfo, *types.NewAPIError, bool, string) {
	t.Helper()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestContext)
	c.Writer = &cancelAtMarkerWriter{ResponseWriter: c.Writer, marker: []byte(marker), cancel: cancel}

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
		Body: io.NopCloser(strings.NewReader(
			"data: " + responsesStopFrame + "\n\n",
		)),
	})
	t.Logf("usage=%v", usage)

	settler := &trackingBillingSettler{quota: 120}
	info.Billing = settler
	relay.RefundFailedRequestBilling(c, info, apiErr)

	return info, apiErr, settler.refunded, recorder.Body.String()
}

// TestGeminiResponsesStreamKeepsTheChargeWhenTheClientLeft covers the client
// that read the answer and then closed the connection, in both shapes: mid-way
// through the content events and at the frame that ends the answer. The write
// failures after either hang-up cannot reach a client that is gone, so they are
// the hang-up's consequence, not this request's result: the reservation settles
// at what the upstream produced instead of refunding a request the upstream
// already billed. Master charged both shapes; a guard read from the request
// context keeps that, and it must be the context rather than the end reason,
// because the scanner records eof before the failed write is seen.
func TestGeminiResponsesStreamKeepsTheChargeWhenTheClientLeft(t *testing.T) {
	cases := []struct {
		name   string
		marker string
	}{
		{name: "mid-stream, on a content delta", marker: "event: response.output_text.delta"},
		{name: "at the frame that ends the answer", marker: "event: response.completed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info, apiErr, refunded, streamed := runResponsesStreamCanceledAt(t, tc.marker)

			assert.Nil(t, apiErr, "a write the client's own hang-up refused does not fail the request")
			assert.False(t, refunded, "the upstream did the work, so the request is charged")
			require.NotNil(t, info.StreamStatus)
			assert.False(t, info.ClientCanceledUpstream,
				"a disconnect during stream reading never reaches the field that holds the reservation")
			t.Logf("end_reason=%s outcome=%s delivered=%t refunded=%t body=%d bytes",
				info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(),
				info.StreamStatus.DeliveredTerminal(), refunded, len(streamed))
		})
	}
}
