package aws

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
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

// leaveAtMarkerWriter accepts every write until one of them carries marker,
// then cancels the request context and refuses the rest: the client hung up
// exactly as the closing frame of the answer was being written.
type leaveAtMarkerWriter struct {
	*httptest.ResponseRecorder
	marker []byte
	cancel context.CancelFunc
	left   bool
}

func newLeaveAtMarkerWriter(marker string, cancel context.CancelFunc) *leaveAtMarkerWriter {
	return &leaveAtMarkerWriter{
		ResponseRecorder: httptest.NewRecorder(),
		marker:           []byte(marker),
		cancel:           cancel,
	}
}

func (w *leaveAtMarkerWriter) Write(p []byte) (int, error) {
	if !w.left && bytes.Contains(p, w.marker) {
		w.left = true
		w.cancel()
	}
	if w.left {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(p)
}

func (w *leaveAtMarkerWriter) Flush() {
	if !w.left {
		w.ResponseRecorder.Flush()
	}
}

// TestAwsStreamHandlerKeepsTheChargeWhenTheClientLeftAtTheClosingFrame covers
// a client that hangs up exactly as the closing frame is written. The request
// context is canceled at that write, so the handler must settle the answer as
// delivered and leave the request charged: the customer asked for the answer,
// the answer was written, and the connection died on the last frame of it.
//
// The guard cannot ask the recorded end reason. recordAwsStreamEnd runs before
// the closing frame and SetEndReason is first-wins, so this stream records eof
// and an end-reason guard would report the failed write as a refund.
func TestAwsStreamHandlerKeepsTheChargeWhenTheClientLeftAtTheClosingFrame(t *testing.T) {
	cases := []struct {
		name   string
		events []string
	}{
		{
			// message_stop reached the client, so the answer is concluded
			// upstream; only the chat marker that follows it failed.
			name: "message_stop then the chat marker fails",
			events: []string{
				`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
				`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the whole answer"}}`,
				`{"type":"message_stop"}`,
			},
		},
		{
			// The upstream closed without message_stop and the client stopped
			// reading at the closing frames the lane writes itself.
			name: "no typed terminal, the closing frames fail",
			events: []string{
				`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
				`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"half an ans"}}`,
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			originalRelayTimeout := common.RelayTimeout
			common.RelayTimeout = 0
			t.Cleanup(func() {
				common.RelayTimeout = originalRelayTimeout
			})

			events := testCase.events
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

			requestContext, cancelRequest := context.WithCancel(context.Background())
			t.Cleanup(cancelRequest)
			writer := newLeaveAtMarkerWriter("[DONE]", cancelRequest)
			c := newAwsTestContext(writer, requestContext)
			info := newAwsTestRelayInfo()

			handlerErr, usage := awsStreamHandler(c, info, adaptor)

			require.True(t, writer.left, "the client left at the closing frame")
			require.Nil(t, handlerErr, "a client that left at the closing frame keeps the request settled")
			require.NotNil(t, usage, "the settled request carries the usage it is charged for")
			require.NotNil(t, info.StreamStatus)
			t.Logf("end_reason=%s delivered=%t complete=%t usage=%+v",
				info.StreamStatus.EndReason(), info.StreamStatus.DeliveredTerminal(),
				info.StreamStatus.Complete(), usage)

			assert.Contains(t, writer.Body.String(), "message", "the answer frames reached the client")
			assert.NotContains(t, writer.Body.String(), "[DONE]",
				"the client refused the closing frame")
		})
	}
}

// TestAwsStreamHandlerReturnsTheFinalFrameWriteFailureForAContentFrame pins the
// handler's own contract rather than a reachable production path: pass-through
// does reach the aws adaptor with RelayFormatGemini, because
// relay/gemini_handler.go:93 takes that branch before both the endpoint gate and
// the bridge, but that path panics in GeminiHelper at
// relay/gemini_handler.go:193, where the nil response the InvokeModel DoRequest
// returns (relay/channel/aws/relay-aws.go:161) fails its *http.Response
// assertion, so no content-bearing finalize frame reaches this handler today.
// The format is set here directly so the closing-frame writer is exercised in
// the one shape that keeps an error for a client that left: a Gemini finalize
// candidate that carries a functionCall beside its STOP.
// HandleStreamFinalResponse refuses to settle that frame, and the handler must
// return the error so the controller refunds a call the client never read. The
// removed context-based swallow made this contract unobservable: it read the
// departed client and returned a charged success, so this test failed against
// that code.
func TestAwsStreamHandlerReturnsTheFinalFrameWriteFailureForAContentFrame(t *testing.T) {
	events := []string{
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\"}"}}`,
		`{"type":"content_block_stop","index":0}`,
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

	requestContext, cancelRequest := context.WithCancel(context.Background())
	t.Cleanup(cancelRequest)
	writer := newLeaveAtMarkerWriter(`"functionCall"`, cancelRequest)
	c := newAwsTestContext(writer, requestContext)
	info := newAwsTestRelayInfo()
	info.RelayFormat = relaytypes.RelayFormatGemini
	info.SetEstimatePromptTokens(10)

	handlerErr, usage := awsStreamHandler(c, info, adaptor)

	require.True(t, writer.left, "the client left at the finalize frame")
	require.NotNil(t, handlerErr, "a finalize frame that carried the call the client never read is refunded")
	require.Nil(t, usage, "the failed request carries no usage to settle")
	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s delivered=%t body=%q",
		info.StreamStatus.EndReason(), info.StreamStatus.DeliveredTerminal(), writer.Body.String())

	assert.NotContains(t, writer.Body.String(), `"functionCall"`,
		"the frame carrying the call never reached the client")
	assert.False(t, info.StreamStatus.DeliveredTerminal(), "nothing ending the answer was delivered")
}
