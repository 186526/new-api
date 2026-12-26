package ir

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEventLifetimeAndUsage(t *testing.T) {
	for _, example := range []struct {
		path   string
		data   string
		want   Lifecycle
		input  int
		output int
	}{
		{"/v1/responses", `{"type":"response.completed","response":{"usage":{"input_tokens":5,"output_tokens":6}}}`, Completed, 5, 6},
		{"/v1/responses", `{"type":"response.error"}`, Failed, 0, 0},
		{"/v1/responses", `{"type":"response.cancelled"}`, Failed, 0, 0},
		{"/v1/responses", `{"type":"response.canceled"}`, Failed, 0, 0},
		{"/v1/messages", `{"type":"message_start","message":{"usage":{"input_tokens":3}}}`, Started, 3, 0},
		{"/v1beta/models/g:streamGenerateContent", `{"candidates":[{"finishReason":"FINISH_REASON_UNSPECIFIED"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"thoughtsTokenCount":2}}`, Delta, 3, 3},
		{"/v1/chat/completions", `{"choices":[{"finish_reason":"stop"}],"error":false}`, Completed, 0, 0},
	} {
		event, err := DecodeEvent(RouteForPath(example.path), []byte(example.data))
		require.NoError(t, err)
		require.Equal(t, example.want, event.Phase, example.data)
		if example.input > 0 {
			require.NotNil(t, event.Usage)
			require.Equal(t, example.input, event.Usage.PromptTokens)
			require.Equal(t, example.output, event.Usage.CompletionTokens)
		}
	}
}

func TestImageResponseKeepsOnlyPayloadReferences(t *testing.T) {
	route := RouteForPath("/v1/images/generations")
	for _, example := range []struct {
		body string
		path string
	}{
		{`{"data":[{"url":""},{"b64_json":null},{"url":"https://example.org/test.png"}]}`, "data.2"},
		{`{"data":{"b64_json":"test"}}`, "data"},
	} {
		response, err := DecodeResponse(route, []byte(example.body))
		require.NoError(t, err)
		require.Equal(t, []MediaRef{{Path: example.path, Kind: "image"}}, response.Body.(*ImageResponse).Images)
	}
}
