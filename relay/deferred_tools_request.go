package relay

import (
	"bytes"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"

	"github.com/gin-gonic/gin"
)

// Responses clients describe a tool search once, at the top of the request: a
// tool_search declaration names the tools the model may ask for, and a function
// tool with defer_loading hides its definition until the model asks. A
// Responses upstream reads those members itself; a Chat Completions or
// Messages upstream has no such member, so the gateway expands them before the
// body is converted.
//
// The expansion is a local lookup in the request's own tool definitions: each
// tool_search declaration names its allowed_tools, and those definitions are
// copied out of the request. The upstream then receives ordinary function
// definitions and no member of the wrong protocol.
func expandDeferredResponsesTools(c *gin.Context, request *dto.OpenAIResponsesRequest) {
	if request == nil || !hasDeferredResponsesTools(request.Tools) {
		return
	}
	var tools []json.RawMessage
	if err := common.Unmarshal(request.Tools, &tools); err != nil {
		return
	}
	catalog := relayconvert.NewInMemoryCatalog(tools)
	resolved, diagnostics := relayconvert.ResolveDeferredTools(request, catalog)
	for _, diagnostic := range diagnostics {
		logger.LogWarn(c, "deferred tools: %s %s", diagnostic.Code, diagnostic.Message)
	}
	if len(diagnostics) == 0 || !bytes.Equal(bytes.TrimSpace(resolved), bytes.TrimSpace(request.Tools)) {
		request.Tools = resolved
	}
}

// hasDeferredResponsesTools reports whether the tools list holds a member only a
// Responses upstream can read.
func hasDeferredResponsesTools(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false
	}
	var tools []json.RawMessage
	if err := common.Unmarshal(raw, &tools); err != nil {
		return false
	}
	for _, tool := range tools {
		var fields map[string]json.RawMessage
		if err := common.Unmarshal(tool, &fields); err != nil {
			continue
		}
		toolType, _ := jsonString(fields["type"])
		if toolType == "tool_search" {
			return true
		}
		if deferredToolFlag(fields["defer_loading"]) {
			return true
		}
	}
	return false
}

// deferredToolFlag reads a defer_loading flag; any other value is not a flag.
func deferredToolFlag(raw json.RawMessage) bool {
	var value bool
	if err := common.Unmarshal(raw, &value); err != nil {
		return false
	}
	return value
}
