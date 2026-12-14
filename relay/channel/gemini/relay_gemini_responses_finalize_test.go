package gemini_test

import (
	"bytes"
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

// refuseMarkerWriter refuses every write carrying marker and accepts the rest,
// the way a connection that dies exactly on the frame ending the answer looks
// to the handler.
type refuseMarkerWriter struct {
	gin.ResponseWriter
	marker  []byte
	refused bool
}

func (w *refuseMarkerWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, w.marker) {
		w.refused = true
	}
	if w.refused {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(p)
}

func (w *refuseMarkerWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// TestGeminiResponsesStreamFinalizeWriteFailureIsNotDelivered covers a client
// that read the answer's text events and then lost the connection before
// response.completed, the frame that ends the answer on this protocol. The
// upstream had already concluded the answer, so the stream records a
// completion, but the client never read a terminal frame: the handler must
// report the failed write instead of settling the request as delivered, and the
// controller then refunds it. Marking the chunk as delivered before the finalize
// wrote its terminal frame hides exactly this case.
func TestGeminiResponsesStreamFinalizeWriteFailureIsNotDelivered(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Writer = &refuseMarkerWriter{
		ResponseWriter: c.Writer,
		marker:         []byte("event: response.completed"),
	}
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
	settler := &trackingBillingSettler{quota: 120}
	info.Billing = settler
	relay.RefundFailedRequestBilling(c, info, apiErr)

	require.NotNil(t, apiErr, "a client that never read the terminal frame did not get the answer")
	require.Nil(t, usage, "the failed request carries no usage to settle")
	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s outcome=%s delivered=%t errors=%d",
		info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(),
		info.StreamStatus.DeliveredTerminal(), info.StreamStatus.TotalErrorCount())

	streamed := recorder.Body.String()
	require.Contains(t, streamed, "response.output_text.delta", "the answer text reached the client")
	require.Contains(t, streamed, "event: response.output_item.done", "every event of the converted chunk reached the client")
	assert.NotContains(t, streamed, "event: response.completed", "the terminal frame never reached the client")

	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome(),
		"the upstream itself ended the answer")
	assert.False(t, info.StreamStatus.DeliveredTerminal(),
		"the client read no frame that ends the answer")
	assert.True(t, settler.refunded, "an answer the client never finished reading is refunded")
}
