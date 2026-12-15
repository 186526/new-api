package dto

import (
	"encoding/json"
	"strings"
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeSchema(t *testing.T, schema json.RawMessage) map[string]any {
	t.Helper()
	var decoded map[string]any
	require.NoError(t, kitutil.Unmarshal(schema, &decoded))
	return decoded
}

// TestNormalizeGeminiResponseSchemaTypesLowersEveryLevel covers the three
// spellings a client can send: the uppercase enum Gemini documents, the
// lowercase spelling JSON Schema defines, and a schema that mixes the two
// across nested properties. Every level must reach the upstream lowercase.
func TestNormalizeGeminiResponseSchemaTypesLowersEveryLevel(t *testing.T) {
	tests := []struct {
		name   string
		schema string
	}{
		{
			name:   "uppercase",
			schema: `{"type":"OBJECT","properties":{"count":{"type":"INTEGER"},"ratio":{"type":"NUMBER"},"enabled":{"type":"BOOLEAN"},"name":{"type":"STRING"},"tags":{"type":"ARRAY","items":{"type":"STRING"}}}}`,
		},
		{
			name:   "lowercase",
			schema: `{"type":"object","properties":{"count":{"type":"integer"},"ratio":{"type":"number"},"enabled":{"type":"boolean"},"name":{"type":"string"},"tags":{"type":"array","items":{"type":"string"}}}}`,
		},
		{
			name:   "mixed",
			schema: `{"type":"OBJECT","properties":{"count":{"type":"integer"},"nested":{"type":"OBJECT","properties":{"inner":{"type":"STRING"},"deeper":{"type":"ARRAY","items":{"type":"OBJECT","properties":{"leaf":{"type":"NUMBER"}}}}}}}}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			normalized, err := NormalizeGeminiResponseSchemaTypes(json.RawMessage(test.schema))
			require.NoError(t, err)

			schema := decodeSchema(t, normalized)
			assert.Equal(t, "object", schema["type"])
			assertNoUppercaseType(t, schema, "responseSchema")
		})
	}
}

// TestNormalizeGeminiResponseSchemaTypesKeepsLowercaseBytes pins that a schema
// already in the JSON Schema spelling is returned byte for byte, so the
// client's member order survives the conversion.
func TestNormalizeGeminiResponseSchemaTypesKeepsLowercaseBytes(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"b":{"type":"string"},"a":{"type":"integer"}}}`)
	normalized, err := NormalizeGeminiResponseSchemaTypes(schema)
	require.NoError(t, err)
	assert.Equal(t, string(schema), string(normalized))
}

// TestNormalizeGeminiResponseSchemaTypesKeepsEveryOtherByte pins that the
// rewrite touches the type values and nothing else. The schema carries an
// integer no float64 can hold and declares zz before aa, so re-encoding the
// document would round the number and re-sort its members.
func TestNormalizeGeminiResponseSchemaTypesKeepsEveryOtherByte(t *testing.T) {
	schema := json.RawMessage(`{"type":"OBJECT","properties":{"zz":{"type":"INTEGER","maximum":9007199254740993},"aa":{"type":"NUMBER","enum":[12345678901234567890]}},"required":["zz"]}`)
	want := `{"type":"object","properties":{"zz":{"type":"integer","maximum":9007199254740993},"aa":{"type":"number","enum":[12345678901234567890]}},"required":["zz"]}`

	normalized, err := NormalizeGeminiResponseSchemaTypes(schema)
	require.NoError(t, err)
	assert.Equal(t, want, string(normalized))
}

// TestNormalizeGeminiResponseSchemaTypesLowersSubschemaLists covers the array
// members and the type lists Gemini allows, including the null entry that
// marks a nullable field.
func TestNormalizeGeminiResponseSchemaTypesLowersSubschemaLists(t *testing.T) {
	schema := json.RawMessage(`{"type":"OBJECT","properties":{"value":{"anyOf":[{"type":"STRING"},{"type":"NULL"}]},"choice":{"oneOf":[{"type":"INTEGER"},{"type":"BOOLEAN"}]},"all":{"allOf":[{"type":"OBJECT","properties":{"x":{"type":"NUMBER"}}}]},"maybe":{"type":["STRING","NULL"]}}}`)
	normalized, err := NormalizeGeminiResponseSchemaTypes(schema)
	require.NoError(t, err)

	decoded := decodeSchema(t, normalized)
	assertNoUppercaseType(t, decoded, "responseSchema")

	properties := decoded["properties"].(map[string]any)
	variants := properties["value"].(map[string]any)["anyOf"].([]any)
	assert.Equal(t, "string", variants[0].(map[string]any)["type"])
	assert.Equal(t, "null", variants[1].(map[string]any)["type"])
	assert.Equal(t, []any{"string", "null"}, properties["maybe"].(map[string]any)["type"])
}

// TestNormalizeGeminiResponseSchemaTypesRejectsUnknownType pins the error: a
// type naming no JSON Schema type is client input, so it must be reported with
// the path that carries it instead of reaching the upstream as a 500.
func TestNormalizeGeminiResponseSchemaTypesRejectsUnknownType(t *testing.T) {
	tests := []struct {
		name   string
		schema string
		path   string
	}{
		{
			name:   "top level",
			schema: `{"type":"FLOAT"}`,
			path:   "the schema root",
		},
		{
			name:   "nested property",
			schema: `{"type":"OBJECT","properties":{"nested":{"type":"BLANK"}}}`,
			path:   "properties.nested",
		},
		{
			name:   "array item",
			schema: `{"type":"OBJECT","properties":{"list":{"type":"ARRAY","items":{"type":"RECORD"}}}}`,
			path:   "properties.list.items",
		},
		{
			name:   "type is not a string",
			schema: `{"type":"OBJECT","properties":{"count":{"type":7}}}`,
			path:   "properties.count",
		},
		{
			name:   "list holds a non-string entry",
			schema: `{"type":["STRING",7]}`,
			path:   "the schema root",
		},
		{
			name:   "nested list holds a non-string entry",
			schema: `{"type":"OBJECT","properties":{"value":{"type":["STRING",null,7]}}}`,
			path:   "properties.value",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NormalizeGeminiResponseSchemaTypes(json.RawMessage(test.schema))
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.path)
		})
	}
}

// TestNormalizeGeminiResponseSchemaTypesLeavesEmptySchemaAlone keeps the
// json_object fallback reachable: no bytes means nothing to rewrite.
func TestNormalizeGeminiResponseSchemaTypesLeavesEmptySchemaAlone(t *testing.T) {
	normalized, err := NormalizeGeminiResponseSchemaTypes(nil)
	require.NoError(t, err)
	assert.Nil(t, normalized)
}

func assertNoUppercaseType(t *testing.T, schema any, path string) {
	t.Helper()
	object, ok := schema.(map[string]any)
	if !ok {
		return
	}
	switch typed := object["type"].(type) {
	case string:
		assert.Equal(t, strings.ToLower(typed), typed, "%s.type kept the uppercase spelling", path)
	case []any:
		for _, entry := range typed {
			if name, isString := entry.(string); isString {
				assert.Equal(t, strings.ToLower(name), name, "%s.type kept the uppercase spelling", path)
			}
		}
	}
	for member, value := range object {
		switch typed := value.(type) {
		case map[string]any:
			assertNoUppercaseType(t, typed, path+"."+member)
		case []any:
			for _, entry := range typed {
				assertNoUppercaseType(t, entry, path+"."+member+"[]")
			}
		}
	}
}
