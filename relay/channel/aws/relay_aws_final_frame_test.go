package aws

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refuseAtMarkerWriter accepts every write until one of them carries marker,
// then refuses the rest, the way a connection that dies exactly on the closing
// frame of the answer looks to the handler.
type refuseAtMarkerWriter struct {
	*httptest.ResponseRecorder
	marker   []byte
	refusing bool
}

func newRefuseAtMarkerWriter(marker string) *refuseAtMarkerWriter {
	return &refuseAtMarkerWriter{
		ResponseRecorder: httptest.NewRecorder(),
		marker:           []byte(marker),
	}
}

func (w *refuseAtMarkerWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, w.marker) {
		w.refusing = true
	}
	if w.refusing {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(p)
}

func (w *refuseAtMarkerWriter) Flush() {
	if !w.refusing {
		w.ResponseRecorder.Flush()
	}
}

// TestAwsStreamHandlerReportsAClosingFrameWriteFailure covers a truncated
// stream whose closing frame the client refused: content arrived, the upstream
// closed without message_stop, and the client stopped reading before the usage
// chunk and [DONE]. Nothing that ends the answer reached the client, so the
// handler must return the failed write and the controller refunds the request
// instead of charging for an answer nobody received. Discarding
// HandleStreamFinalResponse's error returns nil here and settles it as
// delivered.
func TestAwsStreamHandlerReportsAClosingFrameWriteFailure(t *testing.T) {
	originalRelayTimeout := common.RelayTimeout
	common.RelayTimeout = 0
	t.Cleanup(func() {
		common.RelayTimeout = originalRelayTimeout
	})

	events := []string{
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the whole answer"}}`,
	}
	client := newAwsTestClient(awsHTTPClientFunc(func(request *http.Request) (*http.Response, error) {
		var body bytes.Buffer
		for _, event := range events {
			if err := writeAwsStreamEvent(&body, event); err != nil {
				return nil, err
			}
		}
		return newAwsStreamResponse(request, io.NopCloser(bytes.NewReader(body.Bytes()))), nil
	}))
	adaptor := &Adaptor{AwsClient: client, AwsReq: newAwsStreamInput()}
	writer := newRefuseAtMarkerWriter("[DONE]")
	c := newAwsTestContext(writer, context.Background())
	info := newAwsTestRelayInfo()

	handlerErr, usage := awsStreamHandler(c, info, adaptor)

	require.NotNil(t, handlerErr, "a closing frame the client refused refunds the request")
	require.Nil(t, usage, "the failed request carries no usage to settle")
	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s delivered=%t complete=%t body=%q",
		info.StreamStatus.EndReason(), info.StreamStatus.DeliveredTerminal(),
		info.StreamStatus.Complete(), writer.Body.String())

	assert.Contains(t, writer.Body.String(), "the whole answer", "the answer text reached the client")
	assert.False(t, info.StreamStatus.DeliveredTerminal(),
		"the client read no frame that ends the answer")
}

// TestAwsStreamHandlerRequiresTheProtocolTerminal covers the stream an upstream
// cuts short: it delivered content and closed without message_stop. Bedrock
// Claude events always carry that typed terminal, so the stream must record the
// missing terminal and stay incomplete even though the closing frames the lane
// writes itself reached the client. The strict requirement is what states it;
// the chat [DONE] marker alone is a satisfactory end only for a chat stream.
func TestAwsStreamHandlerRequiresTheProtocolTerminal(t *testing.T) {
	originalRelayTimeout := common.RelayTimeout
	common.RelayTimeout = 0
	t.Cleanup(func() {
		common.RelayTimeout = originalRelayTimeout
	})

	events := []string{
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"half an ans"}}`,
	}
	client := newAwsTestClient(awsHTTPClientFunc(func(request *http.Request) (*http.Response, error) {
		var body bytes.Buffer
		for _, event := range events {
			if err := writeAwsStreamEvent(&body, event); err != nil {
				return nil, err
			}
		}
		return newAwsStreamResponse(request, io.NopCloser(bytes.NewReader(body.Bytes()))), nil
	}))
	adaptor := &Adaptor{AwsClient: client, AwsReq: newAwsStreamInput()}
	c := newAwsTestContext(newAwsNotifyingResponseWriter("half an ans"), context.Background())
	info := newAwsTestRelayInfo()

	handlerErr, _ := awsStreamHandler(c, info, adaptor)

	require.Nil(t, handlerErr)
	require.NotNil(t, info.StreamStatus)
	outcome := info.StreamStatus.OutcomeSnapshot()
	t.Logf("end_reason=%s missing_terminal=%t complete=%t", info.StreamStatus.EndReason(),
		info.StreamStatus.MissingTerminal(), info.StreamStatus.Complete())

	assert.True(t, outcome.TerminalRequired, "this lane states its stream ends with message_stop")
	assert.False(t, outcome.TerminalSeen, "the upstream wrote no message_stop")
	assert.True(t, info.StreamStatus.MissingTerminal(), "a stream without its typed terminal is missing one")
	assert.False(t, info.StreamStatus.Complete(), "a stream cut before message_stop is not complete")
	assert.True(t, info.StreamStatus.IncompleteEnd())
}
