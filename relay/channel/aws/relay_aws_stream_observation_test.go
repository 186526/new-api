package aws

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAwsStreamHandlerObservesTheFramesItReads covers the observation members
// this lane owns: it reads the invocation stream itself instead of handing it
// to helper.StreamScannerHandler, so the scanner's frame observation never runs
// here. Without recording them itself, the consume log cannot tell which
// upstream event an aborted Bedrock stream ended on, and usage_source never
// names the upstream even when it reported token counts.
func TestAwsStreamHandlerObservesTheFramesItReads(t *testing.T) {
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
	var received int64
	client := newAwsTestClient(awsHTTPClientFunc(func(request *http.Request) (*http.Response, error) {
		var body bytes.Buffer
		for _, event := range events {
			if err := writeAwsStreamEvent(&body, event); err != nil {
				return nil, err
			}
			received += int64(len(event))
		}
		return newAwsStreamResponse(request, io.NopCloser(bytes.NewReader(body.Bytes()))), nil
	}))
	adaptor := &Adaptor{AwsClient: client, AwsReq: newAwsStreamInput()}
	c := newAwsTestContext(newAwsNotifyingResponseWriter("the whole answer"), context.Background())
	info := newAwsTestRelayInfo()

	handlerErr, _ := awsStreamHandler(c, info, adaptor)
	require.Nil(t, handlerErr)

	observation := info.StreamStatus.Observation()
	assert.Equal(t, received, observation.ReceivedBytes,
		"every event payload the upstream sent is counted once")
	assert.Equal(t, "message_stop", observation.LastEvent,
		"the last trusted event the upstream sent is what the log shows")
	assert.Equal(t, "message_stop", observation.UpstreamTerminal)
	assert.True(t, observation.UpstreamUsage,
		"the message_delta usage object reported token counts")
	assert.True(t, observation.DownstreamTerminalFlushed)
	assert.Positive(t, observation.FlushedBytes)
}

// TestAwsStreamHandlerObservesTheLastEventOfATruncatedStream keeps the member
// that names where an aborted stream stopped. The stream is cut short with no
// message_stop, so the observation must still say the last event it saw.
func TestAwsStreamHandlerObservesTheLastEventOfATruncatedStream(t *testing.T) {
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

	observation := info.StreamStatus.Observation()
	assert.Equal(t, "content_block_delta", observation.LastEvent)
	assert.Equal(t, "", observation.UpstreamTerminal, "the terminal frame never arrived")
	assert.Positive(t, observation.ReceivedBytes)
}

// TestAwsStreamHandlerDoesNotFailAnErrorEventAfterDelivery covers the upstream
// that sends an error event after the client already read the answer. The
// answer was delivered, so the stream must not fail the request: the controller
// has no delivered-terminal escape and would refund a request it answered. The
// failure is still recorded, and the end reason is not the event loop's stop.
func TestAwsStreamHandlerDoesNotFailAnErrorEventAfterDelivery(t *testing.T) {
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
		`{"type":"error","error":{"type":"overloaded_error","message":"the upstream was busy"}}`,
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

	require.Nil(t, handlerErr,
		"an error event after the delivered answer must not refund the request")
	require.NotNil(t, usage)
	assert.True(t, info.StreamStatus.DeliveredTerminal())
	assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason(),
		"the stream ends the way the upstream closed it, not on the handler's stop")
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome(),
		"the error event keeps the outcome the delivered terminal recorded")
	assert.False(t, info.StreamStatus.HandlingFailed(),
		"a failure after delivery is not part of the stream's result")
	assert.True(t, info.StreamStatus.Complete(),
		"the client received the answer, so the stream is not a failure")
}

// TestAwsStreamHandlerDoesNotFailARefusalAfterDelivery covers the shape of the
// two lanes meeting the same input: message_stop reached the client, and the
// next event is one the relay translates into a refusal, which is raised as a
// skip-retry error. The refusal changes nothing the client received, so the
// lane must end as the delivery it was, the same way ClaudeStreamHandler's
// callback decides it, and the late failure is still recorded as one.
func TestAwsStreamHandlerDoesNotFailARefusalAfterDelivery(t *testing.T) {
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
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the whole answer"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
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
	c := newAwsTestContext(newAwsNotifyingResponseWriter("the whole answer"), context.Background())
	info := newAwsTestRelayInfo()

	handlerErr, _ := awsStreamHandler(c, info, adaptor)

	require.Nil(t, handlerErr,
		"a refusal after the delivered answer must not refund the request")
	assert.True(t, info.StreamStatus.DeliveredTerminal())
	assert.True(t, info.StreamStatus.Complete(),
		"the client received the answer, so the stream is not a failure")
	assert.False(t, info.StreamStatus.HandlingFailed(),
		"a failure after delivery is not part of the result")
	assert.True(t, info.StreamStatus.HandlingFailedAfterDelivery(),
		"the late refusal is still recorded, so the log names it")
	assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason())
}

// TestAwsStreamHandlerFailsAnErrorEventBeforeDelivery is the counter-case: the
// same error event before the terminal frame cut the answer short, so the
// request is returned as a failure the controller refunds.
func TestAwsStreamHandlerFailsAnErrorEventBeforeDelivery(t *testing.T) {
	originalRelayTimeout := common.RelayTimeout
	common.RelayTimeout = 0
	t.Cleanup(func() {
		common.RelayTimeout = originalRelayTimeout
	})

	events := []string{
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":9,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"error","error":{"type":"overloaded_error","message":"the upstream was busy"}}`,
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

	require.NotNil(t, handlerErr, "an error before the terminal frame is the request's result")
	assert.False(t, info.StreamStatus.DeliveredTerminal())
	assert.True(t, info.StreamStatus.HandlingFailed())
	assert.False(t, info.StreamStatus.Complete())
}
