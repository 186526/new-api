package aws

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream/eventstreamapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAwsStreamHandlerRecordsAHealthyStreamAsComplete keeps the consume log,
// the request policy and the performance metrics in agreement on this lane.
// The handler reads the invocation stream itself, so nothing else records how
// the stream ended; without that record the same healthy stream reaches the
// log as an error while the metrics call it a success.
func TestAwsStreamHandlerRecordsAHealthyStreamAsComplete(t *testing.T) {
	originalRelayTimeout := common.RelayTimeout
	common.RelayTimeout = 0
	t.Cleanup(func() {
		common.RelayTimeout = originalRelayTimeout
	})

	events := []string{
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the whole answer"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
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
	c := newAwsTestContext(newAwsNotifyingResponseWriter("the whole answer"), context.Background())
	info := newAwsTestRelayInfo()

	handlerErr, usage := awsStreamHandler(c, info, adaptor)

	require.Nil(t, handlerErr)
	require.NotNil(t, usage)
	assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason(),
		"a closed invocation stream is how this lane's streams normally end")
	assert.True(t, info.StreamStatus.DeliveredTerminal())
	assert.True(t, info.StreamStatus.Complete(),
		"a healthy stream must not reach the log or the policy as a failure")
	assert.Equal(t, relaytypes.RelayFormatOpenAI, info.RelayFormat)
}

// TestAwsStreamHandlerRecordsAClientGoneStream covers the other way the lane
// can end: the client leaves while the invocation stream is still open. The
// end reason names the client, and Complete reports the cancellation so the
// log, the policy and the metrics all read it as not completed.
func TestAwsStreamHandlerRecordsAClientGoneStream(t *testing.T) {
	originalRelayTimeout := common.RelayTimeout
	common.RelayTimeout = 0
	t.Cleanup(func() {
		common.RelayTimeout = originalRelayTimeout
	})

	requestContext, cancelRequest := context.WithCancel(context.Background())
	t.Cleanup(cancelRequest)
	upstreamContexts := make(chan context.Context, 1)
	client := newAwsTestClient(awsHTTPClientFunc(func(request *http.Request) (*http.Response, error) {
		upstreamContexts <- request.Context()
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			<-request.Context().Done()
		}()
		return newAwsStreamResponse(request, reader), nil
	}))
	adaptor := &Adaptor{AwsClient: client, AwsReq: newAwsStreamInput()}
	c := newAwsTestContext(newAwsNotifyingResponseWriter("nothing"), requestContext)
	info := newAwsTestRelayInfo()

	type handlerResult struct {
		err *relaytypes.NewAPIError
	}
	results := make(chan handlerResult, 1)
	go func() {
		handlerErr, _ := awsStreamHandler(c, info, adaptor)
		results <- handlerResult{err: handlerErr}
	}()

	select {
	case <-upstreamContexts:
	case <-time.After(5 * time.Second):
		t.Fatal("AWS stream request did not start")
	}
	cancelRequest()

	select {
	case result := <-results:
		require.Nil(t, result.err, "a client that left is not a relay failure")
	case <-time.After(5 * time.Second):
		t.Fatal("stream handler did not stop after client cancellation")
	}

	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason())
	assert.Equal(t, relaycommon.StreamCancelSourceClientContext, info.StreamStatus.Observation().CancelSource)
	assert.False(t, info.StreamStatus.Complete())
}

// TestAwsStreamHandlerRecordsATruncatedStreamAsIncomplete covers the stream an
// upstream cuts short: content arrives and the connection closes with no
// message_delta or message_stop. Bedrock Claude events always carry the typed
// terminal, so a stream without one was cut short and must not read as a
// success in the consume log or the request policy.
func TestAwsStreamHandlerRecordsATruncatedStreamAsIncomplete(t *testing.T) {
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

	require.Nil(t, handlerErr, "a truncated stream is an upstream stop, not a write failure")
	assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason())
	assert.False(t, info.StreamStatus.DeliveredTerminal(), "the terminal frame never arrived")
	assert.True(t, info.StreamStatus.IncompleteEnd(),
		"a stream with no message_stop was cut short")
	assert.False(t, info.StreamStatus.Complete())
}

// TestAwsStreamHandlerRecordsAnEventErrorAsIncomplete covers a return from
// inside the event loop: the handler stops the stream on its own error. The
// reason the protective defer records must not let such a stream read as one
// the upstream finished.
func TestAwsStreamHandlerRecordsAnEventErrorAsIncomplete(t *testing.T) {
	originalRelayTimeout := common.RelayTimeout
	common.RelayTimeout = 0
	t.Cleanup(func() {
		common.RelayTimeout = originalRelayTimeout
	})

	client := newAwsTestClient(awsHTTPClientFunc(func(request *http.Request) (*http.Response, error) {
		var body bytes.Buffer
		events := []string{
			`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		}
		for _, event := range events {
			if err := writeAwsStreamEvent(&body, event); err != nil {
				return nil, err
			}
		}
		if err := writeAwsUnknownTagEvent(&body); err != nil {
			return nil, err
		}
		return newAwsStreamResponse(request, io.NopCloser(bytes.NewReader(body.Bytes()))), nil
	}))
	adaptor := &Adaptor{AwsClient: client, AwsReq: newAwsStreamInput()}
	c := newAwsTestContext(newAwsNotifyingResponseWriter("the whole answer"), context.Background())
	info := newAwsTestRelayInfo()

	handlerErr, _ := awsStreamHandler(c, info, adaptor)

	require.NotNil(t, handlerErr, "an unknown union member is a relay failure")
	assert.False(t, info.StreamStatus.Complete(),
		"a stream the handler abandoned must not read as a clean end")
	assert.True(t, info.StreamStatus.IncompleteEnd())
}

// TestAwsStreamHandlerPublishesItsStatusOnTheContext covers the way the write
// helpers reach this lane's status. Without it, a failed downstream write
// leaves no record on the status at all.
func TestAwsStreamHandlerPublishesItsStatusOnTheContext(t *testing.T) {
	originalRelayTimeout := common.RelayTimeout
	common.RelayTimeout = 0
	t.Cleanup(func() {
		common.RelayTimeout = originalRelayTimeout
	})

	events := []string{
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the whole answer"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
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
	c := newAwsTestContext(newAwsNotifyingResponseWriter("the whole answer"), context.Background())
	info := newAwsTestRelayInfo()

	handlerErr, _ := awsStreamHandler(c, info, adaptor)

	require.Nil(t, handlerErr)
	published, ok := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	require.True(t, ok, "the write helpers reach the status through the context")
	assert.Same(t, info.StreamStatus, published)
}

// refusingResponseWriter refuses every write, the way a client that is already
// gone does.
type refusingResponseWriter struct {
	header http.Header
}

func (w *refusingResponseWriter) Header() http.Header        { return w.header }
func (w *refusingResponseWriter) WriteHeader(statusCode int) {}
func (w *refusingResponseWriter) Write([]byte) (int, error)  { return 0, io.ErrClosedPipe }
func (w *refusingResponseWriter) Flush()                     {}

// TestAwsStreamHandlerRecordsAWriteFailure covers the helper path onto this
// lane's status: the write helpers publish the failure through the context, so
// a dead client must leave the cancel source and the handling failure on the
// status the lane reads afterwards.
func TestAwsStreamHandlerRecordsAWriteFailure(t *testing.T) {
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
	c := newAwsTestContext(&refusingResponseWriter{header: http.Header{}}, context.Background())
	info := newAwsTestRelayInfo()

	handlerErr, _ := awsStreamHandler(c, info, adaptor)

	require.NotNil(t, handlerErr, "the first refused write ends the stream")
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource)
	assert.True(t, info.StreamStatus.HandlingFailed())
	assert.False(t, info.StreamStatus.Complete())
}

// writeAwsUnknownTagEvent encodes an event whose type Bedrock's SDK does not
// know, so the handler takes its unknown-union-member return.
func writeAwsUnknownTagEvent(writer io.Writer) error {
	payload, err := common.Marshal(struct {
		Bytes []byte `json:"bytes"`
	}{Bytes: []byte(`{}`)})
	if err != nil {
		return err
	}
	return eventstream.NewEncoder().Encode(writer, eventstream.Message{
		Headers: eventstream.Headers{
			{Name: eventstreamapi.MessageTypeHeader, Value: eventstream.StringValue(eventstreamapi.EventMessageType)},
			{Name: eventstreamapi.EventTypeHeader, Value: eventstream.StringValue("unknown_tag")},
			{Name: eventstreamapi.ContentTypeHeader, Value: eventstream.StringValue("application/json")},
		},
		Payload: payload,
	})
}

// TestAwsStreamHandlerDoesNotCallARefusalAHandlingFailure keeps the translated
// refusal the relay answers with out of this lane's failure record. The
// controller writes that refusal as the one error event after the events
// before it, the same way the Claude scanner lane treats it, so the bridge that
// carried it did not fail.
func TestAwsStreamHandlerDoesNotCallARefusalAHandlingFailure(t *testing.T) {
	originalRelayTimeout := common.RelayTimeout
	common.RelayTimeout = 0
	t.Cleanup(func() {
		common.RelayTimeout = originalRelayTimeout
	})
	realTranslation := claude.SetImageCeilingRefusal(nil)
	claude.SetImageCeilingRefusal(func(relayFormat relaytypes.RelayFormat, event string) *relaytypes.NewAPIError {
		if !strings.Contains(event, "maximum allowed") {
			return nil
		}
		return relaytypes.WithOpenAIError(relaytypes.OpenAIError{
			Message: "the request carries too many images",
			Type:    "invalid_request_error",
		}, http.StatusBadRequest, relaytypes.ErrOptionWithSkipRetry())
	})
	t.Cleanup(func() { claude.SetImageCeilingRefusal(realTranslation) })

	events := []string{
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"start"}}`,
		`{"type":"error","error":{"type":"invalid_request_error","message":"Total number of images exceeds the maximum allowed of 8."}}`,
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
	c := newAwsTestContext(newAwsNotifyingResponseWriter("start"), context.Background())
	info := newAwsTestRelayInfo()

	handlerErr, _ := awsStreamHandler(c, info, adaptor)

	require.NotNil(t, handlerErr, "the refusal is returned to the controller to write")
	assert.False(t, info.StreamStatus.HandlingFailed(),
		"a refusal the relay answers with is not a fault of this bridge")
	assert.False(t, info.StreamStatus.Complete(), "the refusal cut the answer short")
}
