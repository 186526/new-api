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
	// OutputSchema is the shape of StructuredContent. It is published from
	// 2025-06-18 on, where a tool that answers with structured content declares
	// one; an older client reads the field absent.
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
}

type ToolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ToolResult struct {
	Content []TextContent `json:"content"`
	IsError bool          `json:"isError"`
	// StructuredContent is the machine-readable form of a successful result. It
	// is written from 2025-06-18 on, where a tool that declares an output schema
	// answers with a value of that shape.
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
}

type TextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func FailedToolResult() ToolResult {
	return ToolResult{Content: []TextContent{}, IsError: true}
}

// FailedToolResultWithReason is a failed call whose result says why, so a client
// that reads only the result can tell a missing page from an unreachable host. The
// document is the tool's own contract, not this server's error shape: it is what
// the client parses.
func FailedToolResultWithReason(reason string) ToolResult {
	return ToolResult{Content: []TextContent{{Type: "text", Text: reason}}, IsError: true}
}
