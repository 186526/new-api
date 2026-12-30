package ir

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/186526/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (route Route) Sample(raw []byte, temperature *float64, tokens *int) ([]byte, error) {
	var err error
	if temperature != nil {
		maximum := 2.0
		if route.Protocol == types.RelayFormatClaude {
			maximum = 1
		}
		if *temperature < 0 || *temperature > maximum {
			return nil, errors.New("invalid temperature")
		}
		raw, err = sjson.SetBytes(raw, wirePath(route, raw, "temperature"), *temperature)
		if err != nil {
			return nil, err
		}
	}
	if tokens != nil {
		if *tokens < 1 || *tokens > 1<<30 {
			return nil, errors.New("invalid maxTokens")
		}
		raw, err = sjson.SetBytes(raw, wirePath(route, raw, "max_tokens"), *tokens)
	}
	return raw, err
}

// User turns, rather than individual array entries, keep tool results with
// their generating calls. System and developer instructions survive trimming.
func (route Route) Turns(raw []byte) (string, []gjson.Result, []int) {
	path := wirePath(route, raw, "messages")
	messages := gjson.GetBytes(raw, path).Array()
	var starts []int
	for position, message := range messages {
		role := message.Get("role").String()
		if role != "user" && !(role == "" && path == "contents") {
			continue
		}
		if message.Get("content.#(type==\"tool_result\")").Exists() || message.Get("parts.#(functionResponse)").Exists() || message.Get("parts.#(function_response)").Exists() {
			continue
		}
		starts = append(starts, position)
	}
	return path, messages, starts
}

func KeepTurns(raw []byte, path string, messages []gjson.Result, start int) ([]byte, error) {
	kept := make([]json.RawMessage, 0, len(messages))
	for position, message := range messages {
		role := message.Get("role").String()
		if position >= start || role == "developer" || role == "system" {
			kept = append(kept, json.RawMessage(message.Raw))
		}
	}
	return sjson.SetBytes(raw, path, kept)
}

func declarationName(tool gjson.Result) string {
	if name := firstString(tool, "function.name", "name", "type"); name != "" {
		return name
	}
	var key string
	tool.ForEach(func(member, _ gjson.Result) bool { key = member.String(); return false })
	return key
}

func groupKey(tool gjson.Result) string {
	for _, key := range []string{"functionDeclarations", "function_declarations"} {
		if tool.Get(key).IsArray() {
			return key
		}
	}
	return ""
}

func ToolNames(raw []byte) []string {
	var names []string
	for _, tool := range gjson.GetBytes(raw, "tools").Array() {
		if key := groupKey(tool); key != "" {
			for _, declaration := range tool.Get(key).Array() {
				names = append(names, declarationName(declaration))
			}
			continue
		}
		names = append(names, declarationName(tool))
	}
	return names
}

func filterTool(tool gjson.Result, allowed []string) (json.RawMessage, error) {
	key := groupKey(tool)
	if key == "" {
		if !slices.Contains(allowed, declarationName(tool)) {
			return nil, nil
		}
		return json.RawMessage(tool.Raw), nil
	}
	var kept []json.RawMessage
	for _, declaration := range tool.Get(key).Array() {
		if slices.Contains(allowed, declarationName(declaration)) {
			kept = append(kept, json.RawMessage(declaration.Raw))
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	return sjson.SetBytes([]byte(tool.Raw), key, kept)
}

func (route Route) FilterTools(raw []byte, allowed []string, choice string) ([]byte, error) {
	if !slices.Contains([]string{"", "auto", "none", "required"}, choice) {
		return nil, errors.New("invalid choice")
	}
	var kept []json.RawMessage
	for _, tool := range gjson.GetBytes(raw, "tools").Array() {
		result, err := filterTool(tool, allowed)
		if err != nil {
			return nil, err
		}
		if result != nil {
			kept = append(kept, result)
		}
	}
	if choice == "required" && len(kept) == 0 {
		return nil, errors.New("required tool unavailable")
	}
	path := "tool_choice"
	if route.Protocol == types.RelayFormatGemini {
		path = "toolConfig.functionCallingConfig"
		if gjson.GetBytes(raw, "tool_config").Exists() {
			path = "tool_config.function_calling_config"
		}
	}
	var err error
	raw, err = sjson.DeleteBytes(raw, path)
	if err != nil {
		return nil, err
	}
	if len(kept) == 0 {
		return sjson.DeleteBytes(raw, "tools")
	}
	raw, err = sjson.SetBytes(raw, "tools", kept)
	if err != nil || choice == "" {
		return raw, err
	}
	switch route.Protocol {
	case types.RelayFormatGemini:
		if choice == "required" {
			choice = "any"
		}
		return sjson.SetBytes(raw, path, map[string]string{"mode": strings.ToUpper(choice)})
	case types.RelayFormatClaude:
		if choice == "required" {
			choice = "any"
		}
		return sjson.SetBytes(raw, path, map[string]string{"type": choice})
	default:
		return sjson.SetBytes(raw, path, choice)
	}
}
