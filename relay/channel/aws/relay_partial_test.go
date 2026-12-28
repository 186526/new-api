package aws

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBedrockStreamPartialDelivery(t *testing.T) {
	events := []string{
		`{"type":"message_start","message":{"id":"msg_partial","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":19,"output_tokens":0}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"meaningful output"}}`,
		`{"type":"error","error":{"type":"overloaded_error","message":"busy upstream"}}`,
	}
	attempts := 0
	client := newAwsTestClient(awsHTTPClientFunc(func(request *http.Request) (*http.Response, error) {
		attempts++
		var body bytes.Buffer
		for _, event := range events {
			if err := writeAwsStreamEvent(&body, event); err != nil {
				return nil, err
			}
		}
		return newAwsStreamResponse(request, io.NopCloser(bytes.NewReader(body.Bytes()))), nil
	}))
	writer := newAwsNotifyingResponseWriter("meaningful output")
	ctx := newAwsTestContext(writer, context.Background())
	info := newAwsTestRelayInfo()
	handlerErr, usage := awsStreamHandler(ctx, info, &Adaptor{AwsClient: client, AwsReq: newAwsStreamInput()})
	require.Nil(t, handlerErr)
	require.Equal(t, 1, attempts)
	require.Equal(t, 19, usage.PromptTokens)
	require.Positive(t, usage.CompletionTokens)
	require.True(t, info.StreamStatus.IncompleteEnd())
	require.Contains(t, writer.Body.String(), "meaningful output")
	require.Equal(t, 1, strings.Count(writer.Body.String(), "busy upstream"))
	require.Equal(t, 1, strings.Count(writer.Body.String(), "[DONE]"))
}
