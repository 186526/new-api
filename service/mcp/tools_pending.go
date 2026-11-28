//go:build !mcp_server_tools

package mcp

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const ServerToolsAvailable = false

func Tools() []Tool {
	return []Tool{
		{
			Name: "web_search", Description: "Search the web for relevant pages.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"count":{"type":"integer","minimum":1,"maximum":20}},"required":["query"],"additionalProperties":false}`),
		},
		{
			Name: "web_fetch", Description: "Read the text of a public web page.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"],"additionalProperties":false}`),
		},
	}
}

func ExecuteTool(_ *gin.Context, _ ToolCall) (ToolResult, *types.NewAPIError) {
	return FailedToolResult(), nil
}
