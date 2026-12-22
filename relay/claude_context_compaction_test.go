package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContextCompactionRequestedReadsTheEdit(t *testing.T) {
	request := &dto.ClaudeRequest{ContextManagement: []byte(`{"edits":[{"type":"compact_20260112"}]}`)}
	require.True(t, contextCompactionRequested(request))
	request.ContextManagement = []byte(`{"edits":[{"type":"clear_tool_uses_20250919","trigger":{"type":"input_tokens","value":1000}}]}`)
	assert.False(t, contextCompactionRequested(request))
	assert.False(t, contextCompactionRequested(nil))
}
