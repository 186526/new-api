package antigravity

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

func encodeTestRequest(t *testing.T, modelName, input string) string {
	t.Helper()
	var request dto.GeminiChatRequest
	if err := json.Unmarshal([]byte(input), &request); err != nil {
		t.Fatal(err)
	}
	body, err := buildRequestBody(modelName, "project", &request, requestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestGenerationConfigDefaultsMaxOutputTokens(t *testing.T) {
	for _, modelName := range []string{"gemini-4-neon-medium", "claude-sonnet-5-5-medium"} {
		body := encodeTestRequest(t, modelName, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		if !bytes.Contains([]byte(body), []byte(`"maxOutputTokens":262144`)) {
			t.Errorf("%s: want the agy default maxOutputTokens, got %s", modelName, body)
		}
	}
	body := encodeTestRequest(t, "gemini-4-neon-medium", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":4096}}`)
	if !bytes.Contains([]byte(body), []byte(`"maxOutputTokens":4096`)) || bytes.Contains([]byte(body), []byte(`262144`)) {
		t.Errorf("a client limit must be forwarded unchanged, got %s", body)
	}
}

func TestGenerationConfigIncludeThoughtsIsAlwaysTrue(t *testing.T) {
	for _, modelName := range []string{"gemini-4-neon-medium", "gemini-4-neon-high", "claude-sonnet-5-5-high"} {
		body := encodeTestRequest(t, modelName, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"includeThoughts":false}}}`)
		if !bytes.Contains([]byte(body), []byte(`"includeThoughts":true`)) {
			t.Errorf("%s: want includeThoughts true regardless of the level suffix and client value, got %s", modelName, body)
		}
	}
}

func TestThinkingLevelEncodesAsEnumName(t *testing.T) {
	// XHIGH and MAX sit above the four values a plain number branch used to
	// cover. protojson must resolve both to their declared enum name.
	for _, tc := range []struct{ model, want string }{
		{"gemini-4-neon-low", `"thinkingLevel":"LOW"`},
		{"gemini-4-neon-medium", `"thinkingLevel":"MEDIUM"`},
		{"gemini-4-neon-high", `"thinkingLevel":"HIGH"`},
		{"gemini-4-neon-xhigh", `"thinkingLevel":"XHIGH"`},
	} {
		body := encodeTestRequest(t, tc.model, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		if !bytes.Contains([]byte(body), []byte(tc.want)) {
			t.Errorf("%s: want %s, got %s", tc.model, tc.want, body)
		}
	}
	body := encodeTestRequest(t, "claude-sonnet-5-5-medium", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"MAX"}}}`)
	if !bytes.Contains([]byte(body), []byte(`"thinkingLevel":"MAX"`)) {
		t.Errorf("a client MAX level must survive as the enum name, got %s", body)
	}
	body = encodeTestRequest(t, "gemini-4-neon-medium", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"EXTRA_HIGH"}}}`)
	if !bytes.Contains([]byte(body), []byte(`"thinkingLevel":"MEDIUM"`)) {
		t.Errorf("a model suffix still wins for gemini models, got %s", body)
	}
}

func TestSystemInstructionRoleIsUser(t *testing.T) {
	body := encodeTestRequest(t, "gemini-4-neon-medium", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"systemInstruction":{"parts":[{"text":"be brief"}]}}`)
	if !bytes.Contains([]byte(body), []byte(`"systemInstruction":{"role":"user", "parts":[{"text":"be brief"}]}`)) {
		t.Errorf("want the system instruction roled as a user turn, got %s", body)
	}
	body = encodeTestRequest(t, "gemini-4-neon-medium", `{"contents":[{"role":"model","parts":[{"text":"hi"}]}],"systemInstruction":{"role":"model","parts":[{"text":"be brief"}]}}`)
	if !bytes.Contains([]byte(body), []byte(`"systemInstruction":{"role":"user"`)) {
		t.Errorf("an explicit role must still be replaced, got %s", body)
	}
	if !bytes.Contains([]byte(body), []byte(`"contents":[{"role":"model"`)) {
		t.Errorf("contents roles must be left alone, got %s", body)
	}
}

func TestStripExtraGenerationConfig(t *testing.T) {
	config := dto.GeminiChatGenerationConfig{
		Temperature:      new(float64),
		TopP:             new(float64),
		TopK:             new(float64),
		CandidateCount:   new(int),
		StopSequences:    []string{"stop"},
		ResponseMimeType: "application/json",
		Seed:             new(int64),
		ThinkingConfig:   &dto.GeminiThinkingConfig{ThinkingBudget: new(int)},
	}
	stripped := config
	stripExtraGenerationConfig(&stripped, true)
	if stripped.Temperature != nil || stripped.TopP != nil || stripped.TopK != nil || stripped.CandidateCount != nil ||
		stripped.StopSequences != nil || stripped.ResponseMimeType != "" || stripped.Seed != nil {
		t.Errorf("want the extra generationConfig members cleared, got %+v", stripped)
	}
	if stripped.ThinkingConfig == nil || stripped.ThinkingConfig.ThinkingBudget != nil {
		t.Errorf("want the thinking budget cleared, got %+v", stripped.ThinkingConfig)
	}

	kept := config
	stripExtraGenerationConfig(&kept, false)
	if kept.Temperature == nil || kept.Seed == nil || kept.ResponseMimeType == "" || len(kept.StopSequences) != 1 || kept.ThinkingConfig.ThinkingBudget == nil {
		t.Errorf("the default tier must pass the client values through, got %+v", kept)
	}
	if config.ThinkingConfig.ThinkingBudget == nil {
		t.Error("the helper must not mutate the caller's thinking config")
	}
}

func TestResponseSchemaRewritesBoundsAsStrings(t *testing.T) {
	// responseJsonSchema is a google.protobuf.Value, so its bytes are restored
	// verbatim: a data value named after a bound must not change type. Only the
	// separator whitespace is normalized, after the restore.
	body := encodeTestRequest(t, "gemini-4-neon-medium", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseJsonSchema":{"type":"array","items":{"type":"string","minLength":1},"maxItems":3}}}`)
	if !bytes.Contains([]byte(body), []byte(`"responseJsonSchema":{"type":"array", "items":{"type":"string", "minLength":1}, "maxItems":3}`)) {
		t.Errorf("want the value bytes spaced but not requoted, got %s", body)
	}

	body = encodeTestRequest(t, "gemini-4-neon-medium", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"OBJECT","properties":{"items":{"type":"ARRAY","items":{"type":"STRING"},"minItems":1}},"maxProperties":2}}}`)
	if !bytes.Contains([]byte(body), []byte(`"minItems":"1"`)) || !bytes.Contains([]byte(body), []byte(`"maxProperties":"2"`)) {
		t.Errorf("want typed-schema-bound keywords quoted regardless of path, got %s", body)
	}
}

func TestRestoredToolSchemaQuotesBounds(t *testing.T) {
	body := encodeTestRequest(t, "gemini-4-neon-medium", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"pick","parameters":{"type":"object","properties":{"items":{"type":"array","items":{"type":"string"},"minItems":2}},"required":["items"]}}]}]}`)
	if !bytes.Contains([]byte(body), []byte(`"minItems":"2"`)) {
		t.Errorf("want the parameters schema bounds quoted, got %s", body)
	}
	if !bytes.Contains([]byte(body), []byte(`"items":{"type":"array", "items":{"type":"string"}, "minItems":"2"}`)) {
		t.Errorf("want the restored schema to carry the separator spaces, got %s", body)
	}
}

func TestSchemaQuotingLeavesValueMembersAlone(t *testing.T) {
	// default, example and enum are google.protobuf.Value members: a data value
	// named after a bound is not a bound and must keep its JSON type.
	for _, input := range []string{
		`{"properties":{"config":{"type":"object","default":{"maxItems":3},"properties":{}}}}`,
		`{"properties":{"x":{"type":"string","enum":["minLength"],"examples":[{"maxItems":2}]}}}`,
	} {
		if got := string(quoteSchemaIntegerBounds([]byte(input))); got != input {
			t.Errorf("want %s unchanged, got %s", input, got)
		}
	}
	if got, want := string(quoteSchemaIntegerBounds([]byte(`{"items":{"minItems":2},"properties":{"a":{"maxLength":4}}}`))), `{"items":{"minItems":"2"},"properties":{"a":{"maxLength":"4"}}}`; got != want {
		t.Errorf("want schema bounds quoted through items and properties, got %s", got)
	}
}
