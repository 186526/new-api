package mcp

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

type ToolExecutor func(*gin.Context, ToolCall) (ToolResult, *types.NewAPIError)

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type ToolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ToolResult struct {
	Content []TextContent `json:"content"`
	IsError bool          `json:"isError"`
}

type TextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func FailedToolResult() ToolResult {
	return ToolResult{Content: []TextContent{}, IsError: true}
}
