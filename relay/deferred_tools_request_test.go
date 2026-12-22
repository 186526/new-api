package relay

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExpandDeferredResponsesToolsLoadsTheDeclaredDefinition(t *testing.T) {
	tools := json.RawMessage(`[
		{"type":"function","name":"read_file","description":"Read one file","parameters":{"type":"object"}},
		{"type":"tool_search","allowed_tools":["read_file"]}
	]`)
	request := &dto.OpenAIResponsesRequest{Tools: tools}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	expandDeferredResponsesTools(c, request)

	var resolved []map[string]any
	require.NoError(t, json.Unmarshal(request.Tools, &resolved))
	// The declaration stays where the client wrote it; the map only checks the
	// definitions the request already carries.
	require.Len(t, resolved, 2)
	for _, tool := range resolved {
		assert.Equal(t, "read_file", tool["name"])
		assert.Equal(t, "Read one file", tool["description"])
	}
}

func TestExpandDeferredResponsesToolsLeavesNativeToolsAlone(t *testing.T) {
	tools := json.RawMessage(`[{"type":"function","name":"read_file","parameters":{"type":"object"}}]`)
	request := &dto.OpenAIResponsesRequest{Tools: tools}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	expandDeferredResponsesTools(c, request)
	assert.JSONEq(t, string(tools), string(request.Tools))
}

func TestHasDeferredResponsesToolsReadsTheFlags(t *testing.T) {
	assert.True(t, hasDeferredResponsesTools(json.RawMessage(`[{"type":"tool_search"}]`)))
	assert.True(t, hasDeferredResponsesTools(json.RawMessage(`[{"type":"function","name":"a","defer_loading":true}]`)))
	assert.False(t, hasDeferredResponsesTools(json.RawMessage(`[{"type":"function","name":"a"}]`)))
	assert.False(t, hasDeferredResponsesTools(nil))
}
