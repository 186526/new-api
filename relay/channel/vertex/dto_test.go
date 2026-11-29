package vertex

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Vertex AI forwards the Claude Messages body natively, so every member the
// client sent must survive the hop. copyRequest used to carry twelve fields and
// drop thirteen others; context_management was the harmful one, because a long
// conversation then exceeded the context window while the client believed
// compaction was on.
func TestCopyRequestCarriesEveryClaudeField(t *testing.T) {
	const raw = `{
		"model":"claude-sonnet-4-5",
		"prompt":"\n\nHuman: hi\n\nAssistant:",
		"messages":[{"role":"user","content":"hello"}],
		"system":"be brief",
		"cache_control":{"type":"ephemeral","ttl":"1h"},
		"inference_geo":"us",
		"max_tokens":512,
		"max_tokens_to_sample":128,
		"stop_sequences":["END"],
		"temperature":0.4,
		"top_p":0.9,
		"top_k":40,
		"stream":true,
		"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{"q":{"type":"string"},"a":{"type":"string"}}}}],
		"safeguards":[{"type":"dangerous_tool_use"}],
		"context_management":{"edits":[{"type":"clear_tool_uses_20250919","trigger":{"type":"input_tokens","value":1000}}]},
		"output_config":{"effort":"high"},
		"output_format":{"type":"json_schema","schema":{"type":"object"}},
		"container":{"id":"container_1"},
		"tool_choice":{"type":"auto","disable_parallel_tool_use":true},
		"thinking":{"type":"enabled","budget_tokens":2048},
		"mcp_servers":[{"type":"url","url":"https://mcp.example","name":"mcp"}],
		"metadata":{"user_id":"user_1"},
		"chat_template_kwargs":{"enable_thinking":true},
		"speed":{"mode":"fast"},
		"service_tier":"priority"
	}`
	var request dto.ClaudeRequest
	require.NoError(t, common.UnmarshalJsonStr(raw, &request))

	converted, err := common.Marshal(copyRequest(&request, anthropicVersion))
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, common.Unmarshal(converted, &got))

	for _, field := range []string{
		"prompt", "cache_control", "inference_geo", "max_tokens_to_sample",
		"safeguards", "context_management", "output_format", "container",
		"mcp_servers", "metadata", "chat_template_kwargs", "speed", "service_tier",
	} {
		assert.Contains(t, got, field, "%s must survive the Vertex hop", field)
	}
	assert.NotContains(t, got, "model", "Vertex takes the model from the URL path")
	assert.Equal(t, anthropicVersion, got["anthropic_version"])

	var decoded VertexAIClaudeRequest
	require.NoError(t, common.Unmarshal(converted, &decoded))
	assert.Equal(t, request.Messages, decoded.Messages)
	assert.Equal(t, request.System, decoded.System)
	assert.Equal(t, request.CacheControl, decoded.CacheControl)
	assert.Equal(t, request.InferenceGeo, decoded.InferenceGeo)
	assert.Equal(t, request.MaxTokensToSample, decoded.MaxTokensToSample)
	assert.Equal(t, request.Safeguards, decoded.Safeguards)
	assert.Equal(t, request.ContextManagement, decoded.ContextManagement)
	assert.Equal(t, request.OutputFormat, decoded.OutputFormat)
	assert.Equal(t, request.Container, decoded.Container)
	assert.Equal(t, request.McpServers, decoded.McpServers)
	assert.Equal(t, request.Metadata, decoded.Metadata)
	assert.Equal(t, request.ChatTemplateKwargs, decoded.ChatTemplateKwargs)
	assert.Equal(t, request.Speed, decoded.Speed)
	assert.Equal(t, request.ServiceTier, decoded.ServiceTier)
}

// Tool schemas must keep the client's property order: upstreams generate
// arguments in that order. The conversion copies the raw bytes rather than
// decoding them, so "q" staying before "a" is the observable contract.
func TestCopyRequestKeepsToolSchemaPropertyOrder(t *testing.T) {
	const raw = `{"messages":[{"role":"user","content":"hi"}],"max_tokens":16,` +
		`"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{"z":{"type":"string"},"a":{"type":"string"}}}}]}`
	var request dto.ClaudeRequest
	require.NoError(t, common.UnmarshalJsonStr(raw, &request))

	converted, err := common.Marshal(copyRequest(&request, anthropicVersion))
	require.NoError(t, err)

	assert.Contains(t, string(converted), `"z":{"type":"string"},"a":{"type":"string"}`)
}
