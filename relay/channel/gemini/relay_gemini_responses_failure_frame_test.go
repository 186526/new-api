package gemini_test

import (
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

// failFrameCancelWriter refuses the write that carries marker, optionally
// cancelling the request context at that moment, the way a client that closed
// the connection while the failure frame was written looks to the handler.
type failFrameCancelWriter struct {
	gin.ResponseWriter
	marker []byte
	cancel context.CancelFunc
	left   bool
}

func (w *failFrameCancelWriter) Write(p []byte) (int, error) {
	if w.left {
		return 0, io.ErrClosedPipe
	}
	if strings.Contains(string(p), string(w.marker)) {
		w.left = true
		if w.cancel != nil {
			w.cancel()
		}
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(p)
}

func (w *failFrameCancelWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// runResponsesStreamFailureFrame drives the Responses handler over upstream,
// refuses "event: response.failed" and settles the request the way the
// controller does. canceled says whether the client is gone at that moment.
func runResponsesStreamFailureFrame(t *testing.T, upstream string, canceled bool) (*relaycommon.RelayInfo, *types.NewAPIError, bool) {
	t.Helper()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestContext)
	writer := &failFrameCancelWriter{
		ResponseWriter: c.Writer,
		marker:         []byte("event: response.failed"),
	}
	if canceled {
		writer.cancel = cancel
	}
	c.Writer = writer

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
		Body:       io.NopCloser(strings.NewReader(upstream)),
	})
	t.Logf("usage=%v left=%t", usage, writer.left)

	settler := &trackingBillingSettler{quota: 120}
	info.Billing = settler
	relay.RefundFailedRequestBilling(c, info, apiErr)
	return info, apiErr, settler.refunded
}

// unparseableAfterContent is a content frame followed by one the scanner reads
// and the handler cannot parse.
const unparseableAfterContent = `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"half an ans"}]}}]}
data: {not a frame
`

// incompleteFunctionCall ends the stream with a function call that announced
// more arguments and never delivered them, which makes FinalizeStreamResponse
// fail.
const incompleteFunctionCall = `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","partialArgs":[{"jsonPath":"$.q","stringValue":"x"}],"willContinue":true}}]}}]}`
const incompleteFunctionCallUpstream = "data: " + incompleteFunctionCall + "\n"

// TestGeminiResponsesStreamKeepsTheChargeWhenTheFailureFrameCannotBeWritten
// covers the two failing-write returns that write response.failed itself: an
// unparseable frame after the answer started, and a finalize error. A client
// that left before either frame cannot read it, so returning an error would
// refund a request whose upstream work is already done. Master returned
// (usage, nil) on both; the first two rows pin that, and the last two are M54's
// intended semantics — a live client that received neither a completion nor a
// failure is refunded.
func TestGeminiResponsesStreamKeepsTheChargeWhenTheFailureFrameCannotBeWritten(t *testing.T) {
	cases := []struct {
		name     string
		upstream string
	}{
		{name: "an unparseable frame after content", upstream: unparseableAfterContent},
		{name: "a finalize error", upstream: incompleteFunctionCallUpstream},
	}
	for _, tc := range cases {
		t.Run(tc.name+", the client left", func(t *testing.T) {
			info, apiErr, refunded := runResponsesStreamFailureFrame(t, tc.upstream, true)

			assert.Nil(t, apiErr, "a write the client's own hang-up refused does not fail the request")
			assert.False(t, refunded, "the upstream did the work, so the request is charged")
			require.NotNil(t, info.StreamStatus)
			assert.False(t, info.ClientCanceledUpstream,
				"a disconnect during stream reading never reaches the field that holds the reservation")
			t.Logf("end_reason=%s outcome=%s refunded=%t",
				info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), refunded)
		})
		t.Run(tc.name+", the client is still there", func(t *testing.T) {
			_, apiErr, refunded := runResponsesStreamFailureFrame(t, tc.upstream, false)

			require.NotNil(t, apiErr,
				"a live client that read neither a completion nor a failure gets an error")
			assert.True(t, refunded, "nothing reached the client, so the request is refunded")
		})
	}
}
