package mcp

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestHookToolsEnforceCallerAccess(t *testing.T) {
	for name, args := range map[string]string{"search": `{"query":"document"}`, "fetch": `{"url":"https://example.com"}`, "safeguard": safeguardGateCalls} {
		t.Run(name, func(t *testing.T) {
			c := safeguardGateContext(t, []string{})
			c.Set(string(constant.ContextKeyUserId), 1)
			_, err := ExecuteHookTool(c, name, json.RawMessage(args))
			var apiErr *types.NewAPIError
			require.ErrorAs(t, err, &apiErr)
			require.Equal(t, 403, apiErr.StatusCode)
		})
	}
}

func TestHookFetchPagination(t *testing.T) {
	result := ToolResult{
		Content:           []TextContent{{Text: `{"title":"Guide","content":"one","next_offset":99}`}},
		StructuredContent: json.RawMessage(`{"url":"https://example.org","truncated":true,"next_offset":3}`),
	}
	answer, err := hookToolResult("fetch", result)
	require.NoError(t, err)
	require.JSONEq(t, `{"url":"https://example.org","truncated":true,"title":"Guide","next_offset":3,"content":"one"}`, string(answer))
	answer, err = hookToolResult("fetch", ToolResult{Content: []TextContent{{Text: "plain"}}})
	require.NoError(t, err)
	require.JSONEq(t, `{"content":"plain"}`, string(answer))
}

func TestHookSafeguardSharesMCPResponse(t *testing.T) {
	safeguardEnabledPolicy(t)
	c := safeguardGateContext(t, []string{constant.ToolsSafeguardModel})
	result, err := ExecuteHookTool(c, "safeguard", json.RawMessage(safeguardGateCalls))
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(result, "verdicts").Exists())
}
