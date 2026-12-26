package replay

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

const MaxSnapshotBytes = 2 << 20

// Only protocol vocabulary may survive. In particular user-defined object keys,
// function names, IDs and required[] references also carry free-form data.
type projection struct {
	names map[string]map[string]string
	nodes int
}

func Sanitize(raw []byte) (json.RawMessage, error) {
	if len(raw) == 0 || len(raw) > MaxSnapshotBytes {
		return nil, ErrInvalid
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil || document == nil {
		return nil, ErrInvalid
	}
	state := projection{names: make(map[string]map[string]string)}
	safe, err := state.value("", document, 0)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(safe)
	if err != nil || len(encoded) > MaxSnapshotBytes {
		return nil, ErrInvalid
	}
	return encoded, nil
}

func (state *projection) alias(category, value string) string {
	if value == "" {
		return ""
	}
	names := state.names[category]
	if names == nil {
		names = make(map[string]string)
		state.names[category] = names
	}
	if existing, ok := names[value]; ok {
		return existing
	}
	name := fmt.Sprintf("%s_%06d", category, len(names)+1)
	names[value] = name
	return name
}

func (state *projection) value(key string, value any, depth int) (any, error) {
	state.nodes++
	if depth > 48 || state.nodes > 65536 {
		return nil, ErrInvalid
	}
	switch item := value.(type) {
	case map[string]any:
		return state.object(key, item, depth)
	case []any:
		if len(item) > 4096 {
			return nil, ErrInvalid
		}
		items := make([]any, len(item))
		for index, element := range item {
			sanitized, err := state.value(key, element, depth+1)
			if err != nil {
				return nil, err
			}
			items[index] = sanitized
		}
		return items, nil
	case string:
		return state.text(key, item), nil
	case float64:
		switch key {
		case "max_tokens", "max_completion_tokens", "max_output_tokens", "maxOutputTokens", "budget_tokens", "thinkingBudget", "n", "candidateCount", "temperature", "top_p", "topP", "topK", "top_k", "index":
			if item >= -1 && item <= 1<<24 {
				return item, nil
			}
		}
		return 0, nil
	case bool:
		return item, nil
	default:
		return nil, nil
	}
}

func (state *projection) object(parent string, object map[string]any, depth int) (map[string]any, error) {
	if len(object) > 2048 {
		return nil, ErrInvalid
	}
	keys := make([]string, 0, len(object))
	for field := range object {
		keys = append(keys, field)
	}
	slices.Sort(keys)
	clean := make(map[string]any)
	for _, field := range keys {
		name := field
		switch parent {
		case "properties", "$defs", "definitions":
			name = state.alias("field", field)
		case "args", "response", "arguments", "tool_input", "output_data":
			name = state.alias("field", field)
			fieldValue, err := state.value("output_data", object[field], depth+1)
			if err != nil {
				return nil, err
			}
			clean[name] = fieldValue
			continue
		default:
			if !structuralField(field) {
				continue
			}
		}
		kind := name
		if field == "input" && object["type"] == "tool_use" {
			kind = "tool_input"
		}
		safe, err := state.value(kind, object[field], depth+1)
		if err != nil {
			return nil, err
		}
		clean[name] = safe
	}
	return clean, nil
}

func structuralField(key string) bool {
	switch key {
	case "model", "messages", "contents", "input", "instructions", "system", "systemInstruction", "system_instruction", "role", "parts", "content", "text", "type", "output", "summary", "status", "refusal", "thinking", "reasoning", "reasoning_content", "reasoning_effort", "effort", "budget_tokens", "thinkingConfig", "thinkingBudget", "thinkingLevel", "includeThoughts", "stream", "stream_options", "include_usage", "store", "parallel_tool_calls", "n", "candidateCount", "generationConfig", "generation_config", "max_tokens", "max_completion_tokens", "max_output_tokens", "maxOutputTokens", "temperature", "top_p", "topP", "topK", "top_k", "index", "stop_sequences", "stop", "service_tier", "verbosity":
		return true
	case "tools", "tool_choice", "tool_calls", "tool_call_id", "tool_use_id", "call_id", "id", "name", "namespace", "description", "function", "functions", "function_call", "arguments", "functionCall", "functionResponse", "args", "response", "functionDeclarations", "function_declarations", "toolConfig", "functionCallingConfig", "mode", "allowedFunctionNames", "is_error", "strict", "parameters", "parametersJsonSchema", "input_schema", "schema", "properties", "required", "additionalProperties", "items", "anyOf", "oneOf", "allOf", "enum", "nullable", "$defs", "definitions", "response_format", "responseSchema", "responseJsonSchema", "json_schema", "format", "cache_control", "ttl", "detail":
		return true
	}
	return false
}

func (state *projection) text(key, value string) string {
	switch key {
	case "name", "namespace", "allowedFunctionNames":
		return state.alias("tool", value)
	case "id", "tool_call_id", "tool_use_id", "call_id":
		return state.alias("call", value)
	case "required":
		return state.alias("field", value)
	case "arguments":
		return "{}"
	case "role":
		switch value {
		case "user", "assistant", "model", "system", "developer", "tool", "function":
			return value
		}
	case "type":
		switch value {
		case "message", "function", "custom", "namespace", "tool_search", "web_search", "web_search_preview", "web_search_20250305", "file_search", "mcp", "computer", "code_interpreter", "image_generation", "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output", "tool_use", "tool_result", "server_tool_use", "web_search_tool_result", "web_search_call", "text", "input_text", "output_text", "image", "input_image", "image_url", "document", "input_file", "file", "input_audio", "thinking", "redacted_thinking", "reasoning", "summary_text", "refusal", "compaction", "compaction_trigger", "ephemeral", "any", "auto", "none", "tool", "enabled", "disabled", "adaptive", "json_object", "json_schema", "object", "string", "integer", "boolean", "array", "number", "null", "OBJECT", "STRING", "INTEGER", "BOOLEAN", "ARRAY", "NUMBER", "NULL":
			return value
		}
	case "effort", "reasoning_effort", "thinkingLevel", "detail", "mode", "tool_choice", "service_tier", "verbosity", "ttl", "status":
		switch value {
		case "5m", "1h", "completed", "in_progress", "failed", "incomplete", "default", "standard", "priority", "flex", "auto", "any", "required", "none", "minimal", "low", "medium", "high", "xhigh", "max", "AUTO", "NONE", "ANY", "LOW", "MEDIUM", "HIGH", "MINIMAL":
			return value
		}
	}
	if value == "" {
		return ""
	}
	return strings.Repeat("x", min(128, len(value)))
}
