package gemini

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSchemaMisfitsReportsClosedObject pins task 5: a closed object is
// reported instead of being dropped without a word. Gemini's typed Schema has
// no additionalProperties field, so a schema sent that way loses the
// constraint and the caller has to know.
func TestSchemaMisfitsReportsClosedObject(t *testing.T) {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"city": map[string]any{"type": "string"},
		},
	}

	assert.Equal(t, []string{"additionalProperties"}, schemaMisfits(schema))
}

// TestSchemaMisfitsIgnoresOpenObject keeps the default case silent: true is
// Gemini's own behaviour, so nothing is lost.
func TestSchemaMisfitsIgnoresOpenObject(t *testing.T) {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": true,
		"properties":           map[string]any{"city": map[string]any{"type": "string"}},
	}

	assert.Empty(t, schemaMisfits(schema))
}

// TestSchemaMisfitsReportsSchemaValuedAdditionalProperties covers the
// map-valued form, which constrains the object just as false does.
func TestSchemaMisfitsReportsSchemaValuedAdditionalProperties(t *testing.T) {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": map[string]any{"type": "string"},
	}

	assert.Equal(t, []string{"additionalProperties"}, schemaMisfits(schema))
}

// TestSchemaMisfitsFindsClosedObjectNestedInItems makes sure the walk reaches
// it, not just the root.
func TestSchemaMisfitsFindsClosedObjectNestedInItems(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"entries": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
				},
			},
		},
	}

	assert.Equal(t, []string{"additionalProperties"}, schemaMisfits(schema))
}

// TestSchemaMisfitsKeepsSchemaKeywordSilent pins that $schema stays out of the
// diagnostic: it constrains nothing.
func TestSchemaMisfitsKeepsSchemaKeywordSilent(t *testing.T) {
	schema := map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"type":                 "object",
		"additionalProperties": false,
	}

	assert.Equal(t, []string{"additionalProperties"}, schemaMisfits(schema))
}

// objectSchemaAtDepth builds a chain of nested objects whose innermost schema
// sits at the requested depth below the root.
func objectSchemaAtDepth(depth int) map[string]any {
	var schema any = map[string]any{"type": "object", "additionalProperties": false}
	for level := 1; level < depth; level++ {
		schema = map[string]any{
			"type":       "object",
			"properties": map[string]any{"child": schema},
		}
	}
	return schema.(map[string]any)
}

// middleObjects follows the single child property chain down to the innermost
// schema, returning every object on the way.
func middleObjects(schema map[string]any) []map[string]any {
	objects := []map[string]any{schema}
	for {
		properties, ok := objects[len(objects)-1]["properties"].(map[string]any)
		if !ok {
			return objects
		}
		child, ok := properties["child"].(map[string]any)
		if !ok {
			return objects
		}
		objects = append(objects, child)
	}
}

// TestSchemaMisfitsReportsNestingAtTheSharedLimit pins the first half of task
// 6: the schema walker and the cleaner now share one boundary, so the walker
// reports "too deep" exactly where the cleaner stops descending instead of one
// level later.
//
// The cap counts descents through properties, so the innermost schema of a
// chain of n objects is visited at depth n-1: the walker still reaches it at
// n == the cap and stops before it at n == the cap+1.
func TestSchemaMisfitsReportsNestingAtTheSharedLimit(t *testing.T) {
	tooDeep := "nesting deeper than " + itoa(geminiFunctionSchemaMaxDepth) + " levels"

	reached := objectSchemaAtDepth(geminiFunctionSchemaMaxDepth)
	assert.NotContains(t, schemaMisfits(reached), tooDeep)

	beyond := objectSchemaAtDepth(geminiFunctionSchemaMaxDepth + 1)
	assert.Contains(t, schemaMisfits(beyond), tooDeep)
}

// TestRemoveAdditionalPropertiesWalksAsDeepAsTheCleaner pins the second half of
// task 6: the response-schema cleanup used to stop at five levels, leaving a
// closed object for the upstream to reject.
func TestRemoveAdditionalPropertiesWalksAsDeepAsTheCleaner(t *testing.T) {
	const depth = 8
	schema := objectSchemaAtDepth(depth)

	cleaned, ok := RemoveAdditionalProperties(schema, 0).(map[string]any)
	require.True(t, ok)
	objects := middleObjects(cleaned)
	require.Len(t, objects, depth)
	assert.NotContains(t, objects[depth-1], "additionalProperties",
		"a closed object survived %d levels deep", depth)
}

// TestRemoveAdditionalPropertiesStopsAtTheSharedLimit keeps the cap tied to the
// same constant the other two walks use.
func TestRemoveAdditionalPropertiesStopsAtTheSharedLimit(t *testing.T) {
	beyondLimit := objectSchemaAtDepth(geminiFunctionSchemaMaxDepth + 1)
	cleaned, ok := RemoveAdditionalProperties(beyondLimit, 0).(map[string]any)
	require.True(t, ok)
	objects := middleObjects(cleaned)
	require.Len(t, objects, geminiFunctionSchemaMaxDepth+1)
	assert.Contains(t, objects[len(objects)-1], "additionalProperties",
		"the cleanup descended past its own cap")
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
