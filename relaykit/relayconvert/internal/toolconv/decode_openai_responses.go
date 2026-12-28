package toolconv

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/relayconvert/convmeta"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

// decodeOpenAIResponsesDefinitions decodes one Responses tool. A namespace
// tool expands into its member tools, each renamed with
// convmeta.NamespacedToolName and described with the namespace description.
func decodeOpenAIResponsesDefinitions(raw json.RawMessage) ([]Definition, error) {
	var namespace struct {
		Type        string           `json:"type"`
		Name        string           `json:"name"`
		Description string           `json:"description"`
		Tools       []map[string]any `json:"tools"`
	}
	if err := kitutil.Unmarshal(raw, &namespace); err != nil || strings.TrimSpace(namespace.Type) != "namespace" {
		definition, err := decodeOpenAIResponsesDefinition(raw)
		if err != nil {
			return nil, err
		}
		return []Definition{definition}, nil
	}
	namespaceName := strings.TrimSpace(namespace.Name)
	if namespaceName == "" {
		return nil, fmt.Errorf("namespace tool requires name")
	}
	definitions := make([]Definition, 0, len(namespace.Tools))
	for index, tool := range namespace.Tools {
		name := strings.TrimSpace(kitutil.Interface2String(tool["name"]))
		if name != "" {
			tool["name"] = convmeta.NamespacedToolName(namespaceName, name)
		}
		description := strings.TrimSpace(kitutil.Interface2String(tool["description"]))
		if namespaceDescription := strings.TrimSpace(namespace.Description); namespaceDescription != "" {
			description = strings.TrimSpace(namespaceDescription + "\n\n" + description)
		}
		if description != "" {
			tool["description"] = description
		}
		encoded, err := kitutil.Marshal(tool)
		if err != nil {
			return nil, err
		}
		definition, err := decodeOpenAIResponsesDefinition(encoded)
		if err != nil {
			return nil, fmt.Errorf("namespace %q tools[%d]: %w", namespaceName, index, err)
		}
		definition.Namespace = namespaceName
		if definition.Name == "" {
			definition.Name = kitutil.Interface2String(tool["name"])
		}
		definitions = append(definitions, definition)
	}
	return definitions, nil
}

func decodeOpenAIResponsesDefinition(raw json.RawMessage) (Definition, error) {
	var tool map[string]any
	if err := kitutil.Unmarshal(raw, &tool); err != nil {
		return Definition{}, err
	}
	toolType := strings.TrimSpace(kitutil.Interface2String(tool["type"]))
	if toolType == "function" {
		return Definition{
			Kind:      KindFunction,
			Execution: ExecutionClient,
			Name:      strings.TrimSpace(kitutil.Interface2String(tool["name"])),
			Raw:       cloneRaw(raw),
			Function: &Function{
				Name:        strings.TrimSpace(kitutil.Interface2String(tool["name"])),
				Description: kitutil.Interface2String(tool["description"]),
				Parameters:  kitutil.ObjectMember(raw, "parameters"),
				Strict:      boolPointer(tool, "strict"),
			},
		}, nil
	}
	if isOpenAIResponsesWebSearchType(toolType) {
		webSearch := &WebSearch{
			SearchContextSize: strings.TrimSpace(kitutil.Interface2String(tool["search_context_size"])),
			ExternalWebAccess: boolPointer(tool, "external_web_access"),
		}
		if value, exists := tool["return_token_budget"]; exists {
			encoded, err := rawJSON(value)
			if err != nil {
				return Definition{}, err
			}
			webSearch.ReturnTokenBudget = encoded
		}
		if filters, ok := tool["filters"].(map[string]any); ok {
			webSearch.AllowedDomains = stringSlice(filters["allowed_domains"])
		}
		if location, ok := tool["user_location"].(map[string]any); ok {
			webSearch.Location = locationFromMap(location)
		}
		return Definition{
			Kind:       KindWebSearch,
			Execution:  ExecutionServer,
			NativeType: toolType,
			WebSearch:  webSearch,
			Raw:        cloneRaw(raw),
		}, nil
	}
	return Definition{
		Kind:       kindFromNativeType(toolType),
		Execution:  executionFromNativeType(toolType),
		NativeType: toolType,
		Raw:        cloneRaw(raw),
	}, nil
}

func decodeOpenAIResponsesChoice(raw json.RawMessage) (*Choice, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if kitutil.GetJsonType(raw) == "string" {
		var text string
		if err := kitutil.Unmarshal(raw, &text); err != nil {
			return nil, err
		}
		return choiceFromString(text), nil
	}
	var value map[string]any
	if err := kitutil.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("invalid Responses tool_choice: %w", err)
	}
	toolType := strings.TrimSpace(kitutil.Interface2String(value["type"]))
	if toolType == "function" {
		name := strings.TrimSpace(kitutil.Interface2String(value["name"]))
		if name == "" {
			return nil, fmt.Errorf("Responses function tool_choice requires name")
		}
		name = convmeta.NamespacedToolName(strings.TrimSpace(kitutil.Interface2String(value["namespace"])), name)
		return &Choice{Mode: ChoiceNamed, Kind: KindFunction, Name: name}, nil
	}
	if isOpenAIResponsesWebSearchType(toolType) {
		return &Choice{Mode: ChoiceNamed, Kind: KindWebSearch, Name: "web_search", NativeType: toolType, Raw: cloneRaw(raw)}, nil
	}
	return &Choice{Mode: ChoiceOpaque, Kind: kindFromNativeType(toolType), NativeType: toolType, Raw: cloneRaw(raw)}, nil
}

func isOpenAIResponsesWebSearchType(toolType string) bool {
	switch toolType {
	case "web_search", "web_search_2025_08_26", "web_search_preview", "web_search_preview_2025_03_11":
		return true
	default:
		return false
	}
}

func isResponsesHostedHistoryType(itemType string) bool {
	switch strings.TrimSpace(itemType) {
	case "web_search_call", "file_search_call", "code_interpreter_call", "computer_call", "computer_call_output", "image_generation_call", "local_shell_call", "local_shell_call_output", "apply_patch_call", "apply_patch_call_output", "mcp_call", "mcp_list_tools", "mcp_approval_request", "mcp_approval_response":
		return true
	default:
		return false
	}
}
