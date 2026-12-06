package jsplugin

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func imageOverrideRelayInfo(override map[string]any) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		OriginModelName: "doubao-seedream",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "doubao-seedream-5-0-lite-260128",
			ParamOverride:     override,
		},
	}
}

func jsonImageRequest(value map[string]any) pluginruntime.ProtocolRequestContext {
	return pluginruntime.ProtocolRequestContext{
		Protocol: pluginruntime.ProtocolOpenAIImage,
		Model:    "doubao-seedream",
		RouteRequestContext: pluginruntime.RouteRequestContext{
			Body:        map[string]any{"kind": string(pluginruntime.BodyJSON), "value": value},
			RequestBody: value,
		},
	}
}

// The override runs on a copy: the client request stays byte-identical so a
// retry against another channel starts from what the caller sent.
func TestImageProtocolParamOverrideKeepsOriginalRequest(t *testing.T) {
	value := map[string]any{"model": "doubao-seedream", "prompt": "a cat", "response_format": "url"}
	request := jsonImageRequest(value)
	original, err := common.Marshal(request)
	require.NoError(t, err)

	effective, err := applyImageProtocolParamOverride(request, imageOverrideRelayInfo(map[string]any{"response_format": "b64_json"}))
	require.NoError(t, err)

	after, err := common.Marshal(request)
	require.NoError(t, err)
	assert.Equal(t, string(original), string(after), "the original request must not change")
	assert.Equal(t, "b64_json", effective.RequestBody.(map[string]any)["response_format"])
	assert.Equal(t, "doubao-seedream", effective.RequestBody.(map[string]any)["model"], "the decoder still receives the pinned client model")
}

// A rule that matches on the mapped upstream name sees that name during the
// override, and only then is the client model restored.
func TestImageProtocolParamOverrideMatchesMappedModel(t *testing.T) {
	request := jsonImageRequest(map[string]any{"model": "doubao-seedream", "prompt": "a cat"})
	override := map[string]any{"operations": []any{map[string]any{
		"mode":       "set",
		"path":       "response_format",
		"value":      "b64_json",
		"conditions": []any{map[string]any{"path": "model", "mode": "contains", "value": "seedream-5-0-lite"}},
	}}}

	effective, err := applyImageProtocolParamOverride(request, imageOverrideRelayInfo(override))
	require.NoError(t, err)
	assert.Equal(t, "b64_json", effective.RequestBody.(map[string]any)["response_format"])
	assert.Equal(t, "doubao-seedream", effective.RequestBody.(map[string]any)["model"])
}

func TestImageProtocolParamOverrideRejectsModelChange(t *testing.T) {
	request := jsonImageRequest(map[string]any{"model": "doubao-seedream", "prompt": "a cat"})
	_, err := applyImageProtocolParamOverride(request, imageOverrideRelayInfo(map[string]any{"model": "another-model"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pinned model")
}

// Multipart text fields become a JSON object for the override, then map back
// to text fields so the final decoder reads the same shape it always does.
func TestImageProtocolParamOverrideMultipartFields(t *testing.T) {
	fields := map[string][]string{
		"model":  {"doubao-seedream"},
		"prompt": {"a cat"},
		"tag":    {"first", "second"},
	}
	request := pluginruntime.ProtocolRequestContext{
		Protocol: pluginruntime.ProtocolOpenAIImage,
		Model:    "doubao-seedream",
		RouteRequestContext: pluginruntime.RouteRequestContext{
			Body:        map[string]any{"kind": string(pluginruntime.BodyMultipart), "fields": fields},
			RequestBody: fields,
		},
	}

	effective, err := applyImageProtocolParamOverride(request, imageOverrideRelayInfo(map[string]any{"response_format": "b64_json", "seed": 7}))
	require.NoError(t, err)

	effectiveFields := effective.RequestBody.(map[string][]string)
	assert.Equal(t, []string{"doubao-seedream"}, effectiveFields["model"])
	assert.Equal(t, []string{"a cat"}, effectiveFields["prompt"])
	assert.Equal(t, []string{"first", "second"}, effectiveFields["tag"], "repeated client fields survive as an array")
	assert.Equal(t, []string{"b64_json"}, effectiveFields["response_format"])
	assert.Equal(t, []string{"7"}, effectiveFields["seed"], "numeric overrides reach the decoder as text")
	assert.Nil(t, effective.BodyText, "a multipart request has no JSON text body")
}

func TestImageProtocolParamOverrideWithoutRules(t *testing.T) {
	request := jsonImageRequest(map[string]any{"model": "doubao-seedream", "prompt": "a cat"})
	effective, err := applyImageProtocolParamOverride(request, imageOverrideRelayInfo(nil))
	require.NoError(t, err)
	assert.Equal(t, request.RequestBody, effective.RequestBody)
}
