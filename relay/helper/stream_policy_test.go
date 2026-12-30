//go:build hookjs_wasi

package helper

import (
	"testing"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStreamFramePolicyPreservesProtocolFields(t *testing.T) {
	raw := `{"fields":[{"key":"text","mode":"streamFrame","script":"streamFrame.on().addHook(ctx=>({action:'apply',text:ctx.previous===ctx.text?'':ctx.text.toUpperCase()}))"}],"lifecycle":{"streamFrame":{"hook_script_key":"text","hook_on_error":"reject"}}}`
	sources, err := hookjs.ParseScripts(raw)
	require.NoError(t, err)
	require.NoError(t, hookjs.LoadSetting(raw, sources))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(nil)) })
	ctx := &gin.Context{}
	policy := framePolicy{}
	for _, sample := range []struct{ input, expected string }{
		{`{"choices":[{"delta":{"content":"hi","tool_calls":[{"id":"id"}]}}],"usage":{"total_tokens":8}}`, `{"choices":[{"delta":{"content":"HI","tool_calls":[{"id":"id"}]}}],"usage":{"total_tokens":8}}`},
		{`{"type":"response.output_text.delta","delta":"hi"}`, `{"type":"response.output_text.delta","delta":""}`},
		{`{"type":"content_block_delta","delta":{"type":"text_delta","text":"foo"}}`, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"FOO"}}`},
		{`{"candidates":[{"content":{"parts":[{"text":"ok"},{"thought":true,"text":"private"}]}}]}`, `{"candidates":[{"content":{"parts":[{"text":"OK"},{"thought":true,"text":"private"}]}}]}`},
		{`{"type":"response.completed"}`, `{"type":"response.completed"}`},
		{"[DONE]", "[DONE]"},
	} {
		result, err := policy.filter(ctx, sample.input)
		require.NoError(t, err)
		require.Equal(t, sample.expected, result)
	}
}
