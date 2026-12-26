package mcp

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/gin-gonic/gin"
)

// ExecuteHookTool receives a copy of the authenticated caller. It shares
// authorization and settlement with tools/call, without an internal HTTP hop.
func ExecuteHookTool(c *gin.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
	var tool string
	switch name {
	case "search":
		tool = websearch.ServerSearchTool
	case "fetch":
		tool = websearch.ServerFetchTool
	case "safeguard":
		tool = safeguard.ServerToolName
	default:
		return nil, errors.New("unknown gateway tool")
	}
	service.BeginGatewayBudgetChild(c)
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
	result, apiErr := executeAuthorizedTool(c, ToolCall{Name: tool, Arguments: arguments}, true)
	if apiErr != nil {
		return nil, apiErr
	}
	return hookToolResult(name, result)
}

func hookToolResult(name string, result ToolResult) (json.RawMessage, error) {
	if result.IsError || len(result.Content) == 0 {
		return nil, errors.New("gateway tool failed")
	}
	if name == "fetch" {
		return hookFetchResult(result)
	}
	if result.StructuredContent != nil {
		return result.StructuredContent, nil
	}
	body := []byte(result.Content[0].Text)
	if json.Valid(body) {
		return body, nil
	}
	return json.Marshal(struct {
		Content string `json:"content"`
	}{string(body)})
}

func hookFetchResult(result ToolResult) (json.RawMessage, error) {
	var page struct {
		Content *string `json:"content"`
		Title   string  `json:"title"`
	}
	text := result.Content[0].Text
	if err := json.Unmarshal([]byte(text), &page); err != nil || page.Content == nil {
		page.Content, page.Title = &text, ""
	}
	metadata := make(map[string]json.RawMessage)
	if len(result.StructuredContent) > 0 {
		if err := json.Unmarshal(result.StructuredContent, &metadata); err != nil || metadata == nil {
			return nil, errors.New("invalid fetch metadata")
		}
	}
	metadata["content"], _ = json.Marshal(*page.Content)
	if page.Title != "" {
		metadata["title"], _ = json.Marshal(page.Title)
	}
	return json.Marshal(metadata)
}
