package aws

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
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
