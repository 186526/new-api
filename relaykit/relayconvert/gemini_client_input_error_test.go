package relayconvert

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// geminiConvertedLanes are the targets a Gemini generateContent body is
// converted into. Every one of them runs the Gemini extractor first, so a body
// its tools member cannot be read from is refused on all three.
var geminiConvertedLanes = []types.RelayFormat{
	types.RelayFormatOpenAI,
	types.RelayFormatClaude,
	types.RelayFormatOpenAIResponses,
}

// A Gemini body whose tools or response schema the relay cannot read is the
// client's own, so the registry call the converter sits behind reports a
// reasoning.ClientError and the host answers 400 rather than blaming the
// channel. relay/gemini_client_input_test.go asserts the same rows as the HTTP
// contract through GeminiHelper; the table here names which boundary refused
// each one, so a regression that only removes a marker shows up at the level
// that lost it.
func TestConvertRequestMarksUndecodableGeminiMembersAsClientErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		want    string
		// boundary names the reader that refuses the row: the tools member is
		// decoded by toolconv before any converter runs, while the response
		// schema is read by the Gemini-to-Chat converter itself.
		boundary string
	}{
		{
			name:     "tools member that is neither an object nor an array",
			payload:  `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":"lookup"}`,
			want:     "invalid Gemini tools: expected an object or an array, got string",
			boundary: "registry",
		},
		{
			name:     "tool entry that is not an object",
			payload:  `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[123]}`,
			want:     "tools[0]: ",
			boundary: "registry",
		},
		{
			// Gemini defines two members for one declaration's schema, and a
			// function carrying both is ambiguous: the relay cannot tell which
			// schema the model was meant to receive.
			name: "function declaring both schema members",
			payload: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[` +
				`{"name":"lookup","parameters":{"type":"object"},"parametersJsonSchema":{"type":"object"}}]}]}`,
			want:     `tools[0]: function "lookup" declares both parameters and parametersJsonSchema`,
			boundary: "registry",
		},
		{
			name: "response schema whose type names no JSON Schema type",
			payload: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
				`"generationConfig":{"responseMimeType":"application/json","responseSchema":{"type":"OBJECT","properties":{"wrong":{"type":"BLANK"}}}}}`,
			want:     "generationConfig.responseSchema: ",
			boundary: "converter",
		},
		{
			name: "responseJsonSchema whose type is not a string or a string list",
			payload: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
				`"generationConfig":{"responseMimeType":"application/json","responseJsonSchema":{"type":"OBJECT","properties":{"value":{"type":["STRING",7]}}}}}`,
			want:     "generationConfig.responseJsonSchema: ",
			boundary: "converter",
		},
	} {
		for _, target := range geminiConvertedLanes {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				_, err := ConvertRequest(context.Background(), conversionTestInfo("gemini-test"), target, geminiRequest(t, tc.payload))

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.True(t, reasoning.IsClientError(err),
					"the %s read the client's own bytes, so the host answers 400 instead of blaming the channel", tc.boundary)
			})
		}
	}
}

// A body the converter can read must not carry the marker: the classification
// above would otherwise be true of any conversion failure at all.
func TestConvertRequestLeavesReadableGeminiBodyUnmarked(t *testing.T) {
	payload := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
		`"tools":[{"functionDeclarations":[{"name":"lookup","description":"find one","parameters":{"type":"OBJECT","properties":{"q":{"type":"STRING"}}}}]}],` +
		`"generationConfig":{"responseMimeType":"application/json","responseSchema":{"type":"OBJECT","properties":{"answer":{"type":"STRING"}}}}}`

	for _, target := range geminiConvertedLanes {
		t.Run(string(target), func(t *testing.T) {
			_, err := ConvertRequest(context.Background(), conversionTestInfo("gemini-test"), target, geminiRequest(t, payload))
			require.NoError(t, err)
		})
	}
}

// geminiRequest decodes one payload the way the host decodes a client body.
func geminiRequest(t *testing.T, payload string) *dto.GeminiChatRequest {
	t.Helper()
	var request dto.GeminiChatRequest
	require.NoError(t, kitutil.Unmarshal([]byte(payload), &request))
	return &request
}
