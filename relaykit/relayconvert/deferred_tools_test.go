package relayconvert

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveDeferredToolsResolvesDefinitionsInDeclarationOrder(t *testing.T) {
	catalog := NewInMemoryCatalog([]json.RawMessage{
		json.RawMessage(`{"type":"function","name":"first","parameters":{"type":"object","properties":{"first":{"type":"string"}}}}`),
		json.RawMessage(`{"type":"function","name":"second","parameters":{"type":"object","properties":{"second":{"type":"integer"}}}}`),
	})
	request := &dto.OpenAIResponsesRequest{Tools: json.RawMessage(`[
		{"type":"tool_search","allowed_tools":["second","first"]},
		{"type":"function","name":"ordinary","parameters":{"type":"object"}}
	]`)}

	resolved, diagnostics := ResolveDeferredTools(request, catalog)

	require.Empty(t, diagnostics)
	var tools []map[string]any
	require.NoError(t, json.Unmarshal(resolved, &tools))
	require.Len(t, tools, 3)
	assert.Equal(t, "second", tools[0]["name"])
	assert.Equal(t, "first", tools[1]["name"])
	assert.Equal(t, "ordinary", tools[2]["name"])
}

func TestResolveDeferredToolsKeepsToolSearchWithoutAllowedTools(t *testing.T) {
	declaration := json.RawMessage(`{ "type" : "tool_search" }`)
	request := &dto.OpenAIResponsesRequest{Tools: rawToolArray(declaration)}

	resolved, diagnostics := ResolveDeferredTools(request, NewInMemoryCatalog(nil))

	assert.Equal(t, string(request.Tools), string(resolved))
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "unsupported_tool_type", diagnostics[0].Code)
	assert.Equal(t, "tools[0]", diagnostics[0].Path)
}

func TestResolveDeferredToolsUsesNamespaceForCatalogLookup(t *testing.T) {
	catalog := NewInMemoryCatalog([]json.RawMessage{
		json.RawMessage(`{"type":"namespace","name":"crm","tools":[{"type":"function","name":"find_contact","parameters":{"type":"object"}}]}`),
	})
	request := &dto.OpenAIResponsesRequest{Tools: json.RawMessage(`[
		{"type":"tool_search","namespace":"crm","allowed_tools":["find_contact"]}
	]`)}

	resolved, diagnostics := ResolveDeferredTools(request, catalog)

	require.Empty(t, diagnostics)
	var tools []map[string]any
	require.NoError(t, json.Unmarshal(resolved, &tools))
	require.Len(t, tools, 1)
	assert.Equal(t, "crm__find_contact", tools[0]["name"])
}

func TestResolveDeferredToolsLoadsFunctionWithDeferLoading(t *testing.T) {
	catalog := NewInMemoryCatalog([]json.RawMessage{
		json.RawMessage(`{"type":"function","name":"deferred","description":"full definition","parameters":{"type":"object"}}`),
	})
	request := &dto.OpenAIResponsesRequest{Tools: json.RawMessage(`[
		{"type":"function","name":"deferred","defer_loading":true}
	]`)}

	resolved, diagnostics := ResolveDeferredTools(request, catalog)

	require.Empty(t, diagnostics)
	var tools []map[string]any
	require.NoError(t, json.Unmarshal(resolved, &tools))
	require.Len(t, tools, 1)
	assert.Equal(t, "full definition", tools[0]["description"])
	assert.NotContains(t, tools[0], "defer_loading")
}

func TestResolveDeferredToolsSkipsUnknownNamesWithDiagnostic(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{Tools: json.RawMessage(`[
		{"type":"tool_search","allowed_tools":["known","missing"]}
	]`)}
	catalog := NewInMemoryCatalog([]json.RawMessage{
		json.RawMessage(`{"type":"function","name":"known","parameters":{"type":"object"}}`),
	})

	resolved, diagnostics := ResolveDeferredTools(request, catalog)

	require.Len(t, diagnostics, 1)
	assert.Equal(t, "deferred_tool_not_found", diagnostics[0].Code)
	assert.Equal(t, "tools[0].allowed_tools[1]", diagnostics[0].Path)
	var tools []map[string]any
	require.NoError(t, json.Unmarshal(resolved, &tools))
	require.Len(t, tools, 1)
	assert.Equal(t, "known", tools[0]["name"])
}

func TestResolveDeferredToolsPreservesUnrelatedToolBytes(t *testing.T) {
	unrelated := json.RawMessage(`{ "type" : "function", "name" : "keep", "parameters" : { "type" : "object", "properties" : { "z" : { "type" : "string" } } } }`)
	request := &dto.OpenAIResponsesRequest{Tools: rawToolArray(
		unrelated,
		json.RawMessage(`{"type":"tool_search","allowed_tools":["loaded"]}`),
	)}
	catalog := NewInMemoryCatalog([]json.RawMessage{
		json.RawMessage(`{"type":"function","name":"loaded","parameters":{"type":"object"}}`),
	})

	resolved, diagnostics := ResolveDeferredTools(request, catalog)

	require.Empty(t, diagnostics)
	var tools []json.RawMessage
	require.NoError(t, json.Unmarshal(resolved, &tools))
	require.Len(t, tools, 2)
	assert.Equal(t, string(unrelated), string(tools[0]))
	assert.Contains(t, string(tools[1]), `"name":"loaded"`)
}

func rawToolArray(tools ...json.RawMessage) json.RawMessage {
	if len(tools) == 0 {
		return json.RawMessage(`[]`)
	}
	result := json.RawMessage(`[`)
	for index, tool := range tools {
		if index > 0 {
			result = append(result, ',')
		}
		result = append(result, tool...)
	}
	return append(result, ']')
}

func TestResolveDeferredToolsKeepsUnparseableDeclaration(t *testing.T) {
	declaration := json.RawMessage(`{ "type" : "tool_search", "allowed_tools" : ["known", 42] }`)
	request := &dto.OpenAIResponsesRequest{Tools: rawToolArray(declaration)}
	catalog := NewInMemoryCatalog([]json.RawMessage{
		json.RawMessage(`{"type":"function","name":"known","parameters":{"type":"object"}}`),
	})

	resolved, diagnostics := ResolveDeferredTools(request, catalog)

	assert.Equal(t, string(request.Tools), string(resolved))
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "unsupported_tool_type", diagnostics[0].Code)
	assert.Equal(t, "tools[0]", diagnostics[0].Path)
}
