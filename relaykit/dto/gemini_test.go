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

// TestNormalizeGeminiResponseSchemaTypesLowersEverySubschemaMember covers the
// members whose value is itself a schema. A client sending a JSON Schema
// through responseJsonSchema may use any of them, and an uppercase type left in
// one of them reaches the upstream unchanged.
func TestNormalizeGeminiResponseSchemaTypesLowersEverySubschemaMember(t *testing.T) {
	schema := json.RawMessage(`{"type":"OBJECT","prefixItems":[{"type":"STRING"},{"type":"NUMBER"}],"additionalItems":{"type":"BOOLEAN"},"not":{"type":"STRING"},"if":{"type":"OBJECT"},"then":{"type":"INTEGER"},"else":{"type":"NULL"},"contains":{"type":"NUMBER"},"propertyNames":{"type":"STRING"},"additionalProperties":{"type":"STRING"},"unevaluatedProperties":{"type":"INTEGER"},"unevaluatedItems":{"type":"ARRAY"},"contentSchema":{"type":"BOOLEAN"}}`)
	want := `{"type":"object","prefixItems":[{"type":"string"},{"type":"number"}],"additionalItems":{"type":"boolean"},"not":{"type":"string"},"if":{"type":"object"},"then":{"type":"integer"},"else":{"type":"null"},"contains":{"type":"number"},"propertyNames":{"type":"string"},"additionalProperties":{"type":"string"},"unevaluatedProperties":{"type":"integer"},"unevaluatedItems":{"type":"array"},"contentSchema":{"type":"boolean"}}`

	normalized, err := NormalizeGeminiResponseSchemaTypes(schema)
	require.NoError(t, err)
	assert.Equal(t, want, string(normalized))
	assertNoUppercaseType(t, decodeSchema(t, normalized), "responseSchema")
}

// TestNormalizeGeminiResponseSchemaTypesKeepsBooleanSubschemas pins that a
// member may hold a boolean in place of a schema: JSON Schema reads true and
// false as the two schemas that accept and reject everything, so the walker
// copies them through rather than reading them as a broken schema.
func TestNormalizeGeminiResponseSchemaTypesKeepsBooleanSubschemas(t *testing.T) {
	schema := json.RawMessage(`{"type":"OBJECT","additionalProperties":false,"unevaluatedProperties":true,"unevaluatedItems":false,"items":false,"not":true,"if":false,"then":true,"else":false,"contains":false,"propertyNames":true,"contentSchema":false}`)
	want := `{"type":"object","additionalProperties":false,"unevaluatedProperties":true,"unevaluatedItems":false,"items":false,"not":true,"if":false,"then":true,"else":false,"contains":false,"propertyNames":true,"contentSchema":false}`

	normalized, err := NormalizeGeminiResponseSchemaTypes(schema)
	require.NoError(t, err)
	assert.Equal(t, want, string(normalized))
}

// TestNormalizeGeminiResponseSchemaTypesLowersPrefixItems covers the tuple
// member: every entry is a schema of its own, and an entry may nest further.
func TestNormalizeGeminiResponseSchemaTypesLowersPrefixItems(t *testing.T) {
	schema := json.RawMessage(`{"type":"ARRAY","prefixItems":[{"type":"STRING"},{"type":"OBJECT","prefixItems":[{"type":"BOOLEAN"}],"items":{"type":"INTEGER"}}]}`)
	want := `{"type":"array","prefixItems":[{"type":"string"},{"type":"object","prefixItems":[{"type":"boolean"}],"items":{"type":"integer"}}]}`

	normalized, err := NormalizeGeminiResponseSchemaTypes(schema)
	require.NoError(t, err)
	assert.Equal(t, want, string(normalized))
}

// TestNormalizeGeminiResponseSchemaTypesLowersSchemaMaps covers the members
// whose value maps client-chosen names to schemas. $defs and definitions hold
// reusable schemas a $ref points at, patternProperties and dependentSchemas map
// a pattern or property name to the schema it applies.
func TestNormalizeGeminiResponseSchemaTypesLowersSchemaMaps(t *testing.T) {
	schema := json.RawMessage(`{"type":"OBJECT","properties":{"p":{"type":"STRING"}},"$defs":{"Thing":{"type":"OBJECT","properties":{"n":{"type":"INTEGER"}}}},"definitions":{"Legacy":{"type":"NUMBER"}},"patternProperties":{"^x-":{"type":"BOOLEAN"}},"dependentSchemas":{"trigger":{"type":"ARRAY","items":{"type":"STRING"}}},"dependencies":{"other":{"type":"NULL"},"listed":["a","b"]}}`)
	want := `{"type":"object","properties":{"p":{"type":"string"}},"$defs":{"Thing":{"type":"object","properties":{"n":{"type":"integer"}}}},"definitions":{"Legacy":{"type":"number"}},"patternProperties":{"^x-":{"type":"boolean"}},"dependentSchemas":{"trigger":{"type":"array","items":{"type":"string"}}},"dependencies":{"other":{"type":"null"},"listed":["a","b"]}}`

	normalized, err := NormalizeGeminiResponseSchemaTypes(schema)
	require.NoError(t, err)
	assert.Equal(t, want, string(normalized))
}

// TestNormalizeGeminiResponseSchemaTypesKeepsSchemaMapNames pins that a
// definition named after a schema member is still a definition: its value is a
// schema root, not this schema's member of that name. Reading $defs as a
// subschema would take the "type" entry's object for the schema's type and
// reject the request.
func TestNormalizeGeminiResponseSchemaTypesKeepsSchemaMapNames(t *testing.T) {
	schema := json.RawMessage(`{"type":"OBJECT","$defs":{"type":{"type":"STRING"},"properties":{"type":"INTEGER"},"items":{"type":"BOOLEAN"},"not":{"type":"NUMBER"}},"definitions":{"type":{"type":"NULL"}},"patternProperties":{"type":{"type":"STRING"}},"dependentSchemas":{"items":{"type":"ARRAY"}}}`)
	want := `{"type":"object","$defs":{"type":{"type":"string"},"properties":{"type":"integer"},"items":{"type":"boolean"},"not":{"type":"number"}},"definitions":{"type":{"type":"null"}},"patternProperties":{"type":{"type":"string"}},"dependentSchemas":{"items":{"type":"array"}}}`

	normalized, err := NormalizeGeminiResponseSchemaTypes(schema)
	require.NoError(t, err)
	assert.Equal(t, want, string(normalized))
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
