package requestplugin

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTransformSummaryUsesProtocolFields(t *testing.T) {
	for _, body := range []string{
		`{"messages":[{"role":"user","content":[{"type":"text","text":"你好"},{"type":"image_url","image_url":{"url":"https://example.org/i"}}]}],"tools":[{},{}],"reasoning_effort":"high"}`,
		`{"input":[{"role":"user","content":"你好"},{"type":"function_call_output","call_id":"call","output":[{"type":"input_image","image_url":"https://example.org/i"}]}],"tools":[{},{}],"reasoning":{"effort":"high"}}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"你好"},{"type":"tool_result","content":[{"type":"image"}]}]}],"tools":[{},{}],"output_config":{"effort":"high"}}`,
		`{"contents":[{"role":"user","parts":[{"text":"你好"},{"functionResponse":{"parts":[{"fileData":{"mimeType":"image/jpeg"}}]}}]}],"tools":[{"functionDeclarations":[{},{}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"}}}`,
	} {
		request, _ := transformRequest([]byte(body))
		require.NotNil(t, request.Summary)
		require.Equal(t, 2, request.Summary.ToolCount)
		require.Equal(t, 2, request.Summary.LastUserTextLength)
		require.Equal(t, 2, request.Summary.TotalTextLength)
		require.True(t, request.Summary.HasImages)
		require.Equal(t, "high", request.Summary.ReasoningEffort)
	}
}
