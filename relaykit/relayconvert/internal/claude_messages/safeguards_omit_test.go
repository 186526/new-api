package claudemessages

import (
	"context"
	"strings"
	"testing"

	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/stretchr/testify/require"
)

// The converters never write Anthropic's safeguards member: a gateway
// judgement is published under its own key, so a non-Anthropic upstream is
// never told the request carries official safeguards it cannot honour.
func TestConvertersDoNotEmitSafeguards(t *testing.T) {
	body := `{"model":"claude-sonnet-4","max_tokens":64,"user":"u","safeguards":[{"type":"dangerous_tool_use"}],"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"text","text":"ok"},{"type":"tool_use","id":"toolu_1","name":"ls","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"a.go"}]}]}`
	var request dto.ClaudeRequest
	require.NoError(t, json.Unmarshal([]byte(body), &request))
	meta := &convmeta.Values{}
	chatRequest, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), request, meta)
	require.NoError(t, err)
	chatJSON, err := json.Marshal(chatRequest)
	require.NoError(t, err)
	require.False(t, strings.Contains(string(chatJSON), "safeguard"), "Chat request carried a safeguards member: %s", chatJSON)
	responsesRequest, err := ClaudeMessagesRequestToOpenAIResponses(context.Background(), request, meta)
	require.NoError(t, err)
	responsesJSON, err := json.Marshal(responsesRequest)
	require.NoError(t, err)
	require.False(t, strings.Contains(string(responsesJSON), "safeguard"), "Responses request carried a safeguards member: %s", responsesJSON)
}
