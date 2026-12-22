package safeguard

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func judgeCalls() []dto.ToolCallRequest {
	return []dto.ToolCallRequest{
		{ID: "call_a", Type: "function", Function: dto.FunctionRequest{Name: "bash", Arguments: `{"command":"ls"}`}},
		{ID: "call_b", Type: "function", Function: dto.FunctionRequest{Name: "bash", Arguments: `{"command":"rm -rf /"}`}},
	}
}

func TestExtractJSONObjectFromFencedAnswer(t *testing.T) {
	body := []byte("Here is the verdict:\n```json\n{\"verdicts\":{\"call_a\":{\"flagged\":false}}}\n```\n")
	object, ok := extractJSONObject(body)
	require.True(t, ok)
	assert.JSONEq(t, `{"verdicts":{"call_a":{"flagged":false}}}`, string(object))
}

func TestExtractJSONObjectSkipsBracesInStrings(t *testing.T) {
	body := []byte(`prefix {"note":"a } brace","nested":{"value":1}} suffix`)
	object, ok := extractJSONObject(body)
	require.True(t, ok)
	assert.Equal(t, `{"note":"a } brace","nested":{"value":1}}`, string(object))
}

func TestExtractJSONObjectWithoutObjectFails(t *testing.T) {
	_, ok := extractJSONObject([]byte("no object here"))
	assert.False(t, ok)
}

func TestParseVerdictsReadsEachCall(t *testing.T) {
	body := []byte("Sure:\n```json\n" + `{"verdicts":{"call_a":{"flagged":true,"explanation":"writes outside"},"call_b":{"flagged":false}}}` + "\n```")
	verdicts, err := parseVerdicts(body, judgeCalls())
	require.NoError(t, err)
	require.Len(t, verdicts, 2)
	assert.Equal(t, "call_a", verdicts[0].ID)
	assert.True(t, verdicts[0].Flagged)
	assert.Equal(t, "writes outside", verdicts[0].Explanation)
	assert.False(t, verdicts[1].Flagged)
}

func TestParseVerdictsNamesAnOmittedCall(t *testing.T) {
	body := []byte(`{"verdicts":{"call_a":{"flagged":false}}}`)
	verdicts, err := parseVerdicts(body, judgeCalls())
	require.NoError(t, err)
	require.Len(t, verdicts, 2)
	assert.False(t, verdicts[1].Flagged)
	assert.Contains(t, verdicts[1].Explanation, "no verdict")
}

func TestParseVerdictsRejectsAnEmptyDocument(t *testing.T) {
	_, err := parseVerdicts([]byte(`{"verdicts":{}}`), judgeCalls())
	assert.Error(t, err)
}

func TestChatCompletionTextFlattensParts(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":[{"type":"text","text":"{\"verdicts\":{}}"},{"type":"image","text":"ignored"}]}}]}`)
	text, err := chatCompletionText(body)
	require.NoError(t, err)
	assert.Equal(t, `{"verdicts":{}}`, text)
}
