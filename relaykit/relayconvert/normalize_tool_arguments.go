package relayconvert

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// NormalizeChatToolArguments rewrites the float-spelled integers in every
// assistant tool call whose schema declares the matching property as an
// integer. A strict OpenAI-compatible parser rejects "2500.0" where the schema
// says integer, and the value is exact, so the rewrite changes no meaning. A
// tool the request does not declare keeps its arguments as the client sent
// them. It reports whether any argument changed.
func NormalizeChatToolArguments(request *dto.GeneralOpenAIRequest) bool {
	if request == nil || len(request.Messages) == 0 {
		return false
	}
	schemas := chatToolSchemas(request.Tools)
	if len(schemas) == 0 {
		return false
	}
	changed := false
	for index := range request.Messages {
		message := &request.Messages[index]
		if message.Role != "assistant" {
			continue
		}
		toolCalls := message.ParseToolCalls()
		messageChanged := false
		for call := range toolCalls {
			toolCall := &toolCalls[call]
			schema, declared := schemas[toolCall.Function.Name]
			if !declared || toolCall.Function.Arguments == "" {
				continue
			}
			normalized, rewritten, err := NormalizeIntegerArguments(json.RawMessage(toolCall.Function.Arguments), schema)
			if err != nil || !rewritten {
				continue
			}
			toolCall.Function.Arguments = string(normalized)
			messageChanged = true
		}
		if messageChanged {
			message.SetToolCalls(toolCalls)
			changed = true
		}
	}
	return changed
}

// chatToolSchemas indexes the declared function tools by name, keeping each
// parameter schema's bytes.
func chatToolSchemas(tools any) map[string]json.RawMessage {
	schemas := make(map[string]json.RawMessage)
	declared, err := decodeJSONNumber(mustMarshal(tools))
	if err != nil {
		return schemas
	}
	entries, isArray := declared.([]any)
	if !isArray {
		return schemas
	}
	for _, entry := range entries {
		tool, isObject := entry.(map[string]any)
		if !isObject || tool["type"] != "function" {
			continue
		}
		function, isObject := tool["function"].(map[string]any)
		if !isObject {
			continue
		}
		name, _ := function["name"].(string)
		if name == "" || function["parameters"] == nil {
			continue
		}
		schemas[name] = mustMarshal(function["parameters"])
	}
	return schemas
}

// NormalizeClaudeToolArguments does the same for the tool_use blocks of a
// Claude conversation, reading the schemas from the request's own tools.
func NormalizeClaudeToolArguments(request *dto.ClaudeRequest) bool {
	if request == nil || len(request.Messages) == 0 {
		return false
	}
	schemas := claudeToolSchemas(request)
	if len(schemas) == 0 {
		return false
	}
	changed := false
	for index := range request.Messages {
		blocks, err := request.Messages[index].ParseContent()
		if err != nil {
			continue
		}
		messageChanged := false
		for blockIndex := range blocks {
			block := &blocks[blockIndex]
			if block.Type != "tool_use" {
				continue
			}
			schema, declared := schemas[block.Name]
			input, isRaw := block.Input.(json.RawMessage)
			if !declared || !isRaw || len(input) == 0 {
				continue
			}
			normalized, rewritten, err := NormalizeIntegerArguments(input, schema)
			if err != nil || !rewritten {
				continue
			}
			block.Input = normalized
			messageChanged = true
		}
		if messageChanged {
			request.Messages[index].SetContent(blocks)
			changed = true
		}
	}
	return changed
}

// claudeToolSchemas indexes the request's function tools by name. A server
// tool has no input schema the conversation can be checked against, so only a
// tool with a name and a schema survives.
func claudeToolSchemas(request *dto.ClaudeRequest) map[string]json.RawMessage {
	schemas := make(map[string]json.RawMessage)
	for _, tool := range request.GetTools() {
		typed, isTool := tool.(*dto.Tool)
		if !isTool || typed == nil || typed.Name == "" || len(typed.InputSchema) == 0 {
			continue
		}
		schemas[typed.Name] = typed.InputSchema
	}
	return schemas
}

func mustMarshal(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return encoded
}
