package geminichat

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func wrappedResponseSchema(t *testing.T, request *dto.GeneralOpenAIRequest) map[string]any {
	t.Helper()
	require.NotNil(t, request.ResponseFormat)
	require.Equal(t, "json_schema", request.ResponseFormat.Type)
	var wrapped struct {
		Schema map[string]any `json:"schema"`
	}
	require.NoError(t, kitutil.Unmarshal(request.ResponseFormat.JsonSchema, &wrapped))
	return wrapped.Schema
}

func assertEverySchemaTypeLowercase(t *testing.T, schema any) {
	t.Helper()
	object, ok := schema.(map[string]any)
	if !ok {
		return
	}
	switch typed := object["type"].(type) {
	case string:
		assert.Equal(t, strings.ToLower(typed), typed, "type %q kept Gemini's uppercase spelling", typed)
	case []any:
		for _, entry := range typed {
			if name, isString := entry.(string); isString {
				assert.Equal(t, strings.ToLower(name), name, "type %q kept Gemini's uppercase spelling", name)
			}
		}
	}
	for _, value := range object {
		switch typed := value.(type) {
		case map[string]any:
			assertEverySchemaTypeLowercase(t, typed)
		case []any:
			for _, entry := range typed {
				assertEverySchemaTypeLowercase(t, entry)
			}
		}
	}
}

// TestGeminiChatRequestLowersOfficialUppercaseSchemaTypes pins the reported
// defect: Google's Schema enum is uppercase, and the Chat upstream rejected the
// request with a 500 because the spelling was passed through unchanged.
func TestGeminiChatRequestLowersOfficialUppercaseSchemaTypes(t *testing.T) {
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType: "application/json",
			ResponseSchema: map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"result":  map[string]any{"type": "INTEGER"},
					"ratio":   map[string]any{"type": "NUMBER"},
					"enabled": map[string]any{"type": "BOOLEAN"},
					"label":   map[string]any{"type": "STRING"},
					"list":    map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
				},
			},
		},
	}, nil)
	require.NoError(t, err)

	schema := wrappedResponseSchema(t, request)
	assert.Equal(t, "object", schema["type"])
	assertEverySchemaTypeLowercase(t, schema)

	properties := schema["properties"].(map[string]any)
	assert.Equal(t, "integer", properties["result"].(map[string]any)["type"])
	assert.Equal(t, "string", properties["list"].(map[string]any)["items"].(map[string]any)["type"])
}

// TestGeminiChatRequestLowersMixedCaseSchemaAtEveryLevel covers a schema that
// mixes the two spellings three levels deep, which a client assembled from
// several sources produces.
func TestGeminiChatRequestLowersMixedCaseSchemaAtEveryLevel(t *testing.T) {
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType: "application/json",
			ResponseSchema: map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"outer": map[string]any{"type": "integer"},
					"middle": map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"inner": map[string]any{"type": "STRING"},
							"leaves": map[string]any{
								"type": "ARRAY",
								"items": map[string]any{
									"type": "OBJECT",
									"properties": map[string]any{
										"leaf": map[string]any{"type": "NUMBER"},
									},
								},
							},
						},
					},
				},
			},
		},
	}, nil)
	require.NoError(t, err)

	assertEverySchemaTypeLowercase(t, wrappedResponseSchema(t, request))
}

// TestGeminiChatRequestLowersUppercaseSchemaFromTheWire keeps the path a
// pre-encoded uppercase schema takes: it arrives as bytes and, without the
// rewrite, reaches the upstream verbatim.
func TestGeminiChatRequestLowersUppercaseSchemaFromTheWire(t *testing.T) {
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType:   "application/json",
			ResponseJsonSchema: []byte(`{"type":"OBJECT","properties":{"raw":{"type":"STRING"}}}`),
		},
	}, nil)
	require.NoError(t, err)

	schema := wrappedResponseSchema(t, request)
	assert.Equal(t, "object", schema["type"])
	assert.Equal(t, "string", schema["properties"].(map[string]any)["raw"].(map[string]any)["type"])
}

// TestGeminiChatRequestRejectsUnknownSchemaType pins the reported 500: a type
// that names no JSON Schema type is client input, so the conversion fails as a
// client error naming the path instead of reaching the upstream.
func TestGeminiChatRequestRejectsUnknownSchemaType(t *testing.T) {
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType: "application/json",
			ResponseSchema: map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"nested": map[string]any{"type": "BLANK"},
				},
			},
		},
	}, nil)
	require.Error(t, err)
	assert.Nil(t, request)
	assert.True(t, reasoning.IsClientError(err), "an unknown schema type must map to a 4xx, got %v", err)
	assert.Contains(t, err.Error(), "generationConfig.responseSchema")
	assert.Contains(t, err.Error(), "properties.nested")
	assert.Contains(t, err.Error(), `"BLANK"`)
}

// TestGeminiChatRequestKeepsSchemaBytesItDoesNotRewrite pins the byte-level
// guarantee on the path the reviewer measured: the schema travels from the
// client as responseJsonSchema bytes, and only its type values are rewritten.
// Re-encoding the document would round the wide integer and re-sort members.
func TestGeminiChatRequestKeepsSchemaBytesItDoesNotRewrite(t *testing.T) {
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType:   "application/json",
			ResponseJsonSchema: []byte(`{"type":"OBJECT","properties":{"zz":{"type":"INTEGER","maximum":9007199254740993},"aa":{"type":"NUMBER","enum":[12345678901234567890]}},"required":["zz"]}`),
		},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, request.ResponseFormat)

	var raw struct {
		Name   string          `json:"name"`
		Schema json.RawMessage `json:"schema"`
	}
	require.NoError(t, kitutil.Unmarshal(request.ResponseFormat.JsonSchema, &raw))
	assert.Equal(t,
		`{"type":"object","properties":{"zz":{"type":"integer","maximum":9007199254740993},"aa":{"type":"number","enum":[12345678901234567890]}},"required":["zz"]}`,
		string(raw.Schema))
}

// TestGeminiChatRequestRejectsNonStringSchemaTypeEntry covers the list form:
// a non-string entry inside type would reach the upstream as invalid JSON
// Schema, so it is a client error naming the path.
func TestGeminiChatRequestRejectsNonStringSchemaTypeEntry(t *testing.T) {
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType:   "application/json",
			ResponseJsonSchema: []byte(`{"type":"OBJECT","properties":{"value":{"type":["STRING",7]}}}`),
		},
	}, nil)
	require.Error(t, err)
	assert.Nil(t, request)
	assert.True(t, reasoning.IsClientError(err), "a non-string type entry must map to a 4xx, got %v", err)
	assert.Contains(t, err.Error(), "generationConfig.responseJsonSchema")
	assert.Contains(t, err.Error(), "properties.value")
}
