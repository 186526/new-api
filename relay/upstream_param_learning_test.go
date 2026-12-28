package relay

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLearnUpstreamParamRefusalOnlyForNamedUnsupportedMembers(t *testing.T) {
	channelID := 9_000_001
	learned := LearnUpstreamParamRefusalFor(channelID, "model-a", http.StatusBadRequest,
		[]byte(`{"error":{"message":"Unsupported parameter: 'temperature' is not supported with this model."}}`))
	assert.Equal(t, []string{"temperature"}, learned)

	learned = LearnUpstreamParamRefusalFor(channelID, "model-a", http.StatusUnprocessableEntity,
		[]byte(`unknown field "response_format"`))
	assert.Equal(t, []string{"response_format"}, learned)

	learned = LearnUpstreamParamRefusalFor(channelID, "model-a", http.StatusBadRequest,
		[]byte(`invalid value for 'temperature': must be between 0 and 1`))
	assert.Empty(t, learned, "a value range complaint names a parameter the upstream knows; stripping it would change the answer")

	learned = LearnUpstreamParamRefusalFor(channelID, "model-a", http.StatusInternalServerError,
		[]byte(`unknown field "temperature"`))
	assert.Empty(t, learned, "only client faults are learned")

	assert.Equal(t, []string{"response_format", "temperature"}, normalizeOrder(refusedParamsFor(channelID, "model-a")))
	assert.Empty(t, refusedParamsFor(channelID, "model-b"), "learning is per model")
	assert.Empty(t, refusedParamsFor(channelID+1, "model-a"), "learning is per channel")
}

func TestLearnUpstreamParamRefusalReadsBothSentenceShapes(t *testing.T) {
	channelID := 9_000_004
	learned := LearnUpstreamParamRefusalFor(channelID, "model-e", http.StatusBadRequest,
		[]byte(`parameter top_p is not supported by this model`))
	assert.Equal(t, []string{"top_p"}, learned, "a bare member name after the member word is read")

	learned = LearnUpstreamParamRefusalFor(channelID, "model-e", http.StatusBadRequest,
		[]byte(`reasoning.effort is not supported`))
	assert.Equal(t, []string{"reasoning.effort"}, learned, "a dotted name without the member word is read")

	learned = LearnUpstreamParamRefusalFor(channelID, "model-e", http.StatusBadRequest,
		[]byte(`the temperature is not supported outside the afternoon`))
	assert.Empty(t, learned, "prose around an undotted name is not a refused parameter")
}

func TestStripLearnedParamsRemovesOnlyTheRefusedMembers(t *testing.T) {
	channelID := 9_000_002
	LearnUpstreamParamRefusalFor(channelID, "model-c", http.StatusBadRequest, []byte(`unknown parameter "reasoning.effort"`))
	LearnUpstreamParamRefusalFor(channelID, "model-c", http.StatusBadRequest, []byte(`unsupported parameter "tools[].function.strict"`))
	body := []byte(`{"model":"model-c","temperature":0.2,"reasoning":{"effort":"minimal","summary":"auto"},"tools":[{"type":"function","function":{"name":"ls","strict":true,"parameters":{"type":"object"}}}]}`)
	out, removed := StripLearnedParams(body, channelID, "model-c")
	require.Equal(t, []string{"reasoning.effort", "tools[].function.strict"}, normalizeOrder(removed))
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(out, &decoded))
	assert.InDelta(t, 0.2, decoded["temperature"], 1e-9)
	reasoning := decoded["reasoning"].(map[string]any)
	assert.NotContains(t, reasoning, "effort")
	assert.Equal(t, "auto", reasoning["summary"])
	tools := decoded["tools"].([]any)
	function := tools[0].(map[string]any)["function"].(map[string]any)
	assert.NotContains(t, function, "strict")
	assert.Equal(t, "ls", function["name"])

	untouched, removed := StripLearnedParams(body, channelID, "other-model")
	assert.Empty(t, removed)
	assert.Equal(t, body, untouched)
}

func TestPrepareOutboundBodyRemovesTheLearnedMember(t *testing.T) {
	channelID := 9_000_003
	LearnUpstreamParamRefusalFor(channelID, "model-d", http.StatusUnprocessableEntity, []byte(`unsupported parameter "reasoning.effort"`))
	body := []byte(`{"model":"model-d","reasoning":{"effort":"minimal"},"messages":[]}`)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(PrepareOutboundBody(body, channelID, "model-d"), &decoded))
	reasoning := decoded["reasoning"].(map[string]any)
	assert.NotContains(t, reasoning, "effort")
}

func normalizeOrder(values []string) []string {
	sorted := append([]string(nil), values...)
	for i := range sorted {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j] < sorted[i] {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	return sorted
}

func TestLearnUpstreamParamRefusalExactPaths(t *testing.T) {
	for _, path := range []string{"tools[].function.strict", "tools[12].function.strict", "tools.0.function.strict", "strict"} {
		message := "unsupported parameter '" + path + "'"
		require.Equal(t, []string{"tools[].function.strict"}, LearnUpstreamParamRefusalFor(9000005, "exact", 400, []byte(message)), path)
	}
	for _, path := range []string{"unstrict", "payload.strict", "x.tools[0].function.strict", "tools[-1].function.strict", "temperature2", "top_p-invalid", "response_format.other", "tools[0].function.strict.more"} {
		message := "unsupported parameter '" + path + "'"
		require.Empty(t, LearnUpstreamParamRefusalFor(9000005, "exact", 400, []byte(message)), path)
	}
	require.Equal(t, []string{"reasoning.effort"}, LearnUpstreamParamRefusalFor(9000005, "exact", 400, []byte("unknown field 'effort'")))
	require.Equal(t, []string{"top_p"}, LearnUpstreamParamRefusalFor(9000005, "exact", 400, []byte("unsupported parameter 'top_p'; unknown parameter 'top_p'")))
}
