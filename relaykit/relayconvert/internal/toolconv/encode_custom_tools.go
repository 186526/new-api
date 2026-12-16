package toolconv

import (
	json "encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// responsesCustomTool is a Responses custom (freeform) tool sent upstream as
// a function whose only argument is the raw input string.
type responsesCustomTool struct {
	name        string
	description string
}

// inputSchema is the parameters schema of the function that carries a custom
// tool: a single required string argument holding the raw input.
func (tool *responsesCustomTool) inputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			convmeta.CustomToolInputArgument: map[string]any{
				"type":        "string",
				"description": "Raw input for the tool.",
			},
		},
		"required":             []string{convmeta.CustomToolInputArgument},
		"additionalProperties": false,
	}
}

func (tool *responsesCustomTool) chatTool() dto.ToolCallRequest {
	parameters, _ := kitutil.Marshal(tool.inputSchema())
	return dto.ToolCallRequest{
		Type: "function",
		Function: dto.FunctionRequest{
			Name:        tool.name,
			Description: tool.description,
			Parameters:  parameters,
		},
	}
}

const responsesCustomToolType = "custom"

// ResponsesCustomToolNames returns the Responses custom tools that
// AttachRequest sends upstream as functions. The response side restores
// function calls with these names as custom_tool_call items.
func ResponsesCustomToolNames(set Set) map[string]struct{} {
	customTools, _ := responsesCustomTools(set)
	var names map[string]struct{}
	for _, tool := range customTools {
		if tool == nil {
			continue
		}
		if names == nil {
			names = make(map[string]struct{}, len(customTools))
		}
		names[tool.name] = struct{}{}
	}
	return names
}

// ResponsesToolNamespaces maps the upstream name of every tool flattened
// from a non-default Responses tool namespace to that namespace. The response
// side restores the namespace on calls to these tools.
func ResponsesToolNamespaces(set Set) map[string]string {
	if set.Source != types.RelayFormatOpenAIResponses {
		return nil
	}
	var namespaces map[string]string
	for _, definition := range set.Definitions {
		if definition.Namespace == "" || definition.Namespace == convmeta.DefaultResponsesToolNamespace || definition.Name == "" {
			continue
		}
		if namespaces == nil {
			namespaces = make(map[string]string)
		}
		namespaces[definition.Name] = definition.Namespace
	}
	return namespaces
}

// responsesCustomTools selects, by definition index, the Responses custom
// tools that the upstream receives as functions. A nil entry marks a custom
// tool that was dropped with a diagnostic; indexes without an entry fall back
// to the generic unsupported-tool loss. Request encoding and
// ResponsesCustomToolNames share this selection so the restored names always
// match the functions that were sent.
func responsesCustomTools(set Set) (map[int]*responsesCustomTool, []types.ConversionDiagnostic) {
	if set.Source != types.RelayFormatOpenAIResponses {
		return nil, nil
	}
	functionNames := make(map[string]struct{})
	for _, definition := range set.Definitions {
		if definition.Kind == KindFunction && definition.Function != nil {
			functionNames[definition.Function.Name] = struct{}{}
		}
	}
	var (
		tools       map[int]*responsesCustomTool
		diagnostics []types.ConversionDiagnostic
	)
	for index, definition := range set.Definitions {
		if definition.Kind != KindNative || definition.NativeType != responsesCustomToolType {
			continue
		}
		tool := decodeResponsesCustomTool(definition.Raw)
		if tool == nil {
			continue
		}
		if tools == nil {
			tools = make(map[int]*responsesCustomTool)
		}
		path := fmt.Sprintf("tools[%d]", index)
		if _, exists := functionNames[tool.name]; exists {
			tools[index] = nil
			diagnostics = append(diagnostics, semanticLoss(path, "custom_tool_name_conflict",
				fmt.Sprintf("custom tool %q shares its name with another tool, so the target protocol cannot tell their calls apart", tool.name)))
			continue
		}
		functionNames[tool.name] = struct{}{}
		tools[index] = tool
		diagnostics = append(diagnostics, presentationLoss(path, "custom_tool_as_function",
			fmt.Sprintf("the target protocol has no freeform tools; custom tool %q is sent as a function with one string argument and its input format becomes a description hint", tool.name)))
	}
	return tools, diagnostics
}

func decodeResponsesCustomTool(raw json.RawMessage) *responsesCustomTool {
	var value map[string]any
	if err := kitutil.Unmarshal(raw, &value); err != nil {
		return nil
	}
	name := strings.TrimSpace(kitutil.Interface2String(value["name"]))
	if name == "" {
		return nil
	}
	parts := make([]string, 0, 3)
	if description := strings.TrimSpace(kitutil.Interface2String(value["description"])); description != "" {
		parts = append(parts, description)
	}
	parts = append(parts, `This tool takes freeform text. Put the complete raw text in the "input" argument.`)
	if format, ok := value["format"].(map[string]any); ok && strings.TrimSpace(kitutil.Interface2String(format["type"])) == "grammar" {
		if definition := strings.TrimSpace(kitutil.Interface2String(format["definition"])); definition != "" {
			switch syntax := strings.TrimSpace(kitutil.Interface2String(format["syntax"])); syntax {
			case "lark":
				parts = append(parts, "The input must match this Lark grammar:\n"+definition)
			case "regex":
				parts = append(parts, "The input must match this regular expression:\n"+definition)
			default:
				parts = append(parts, fmt.Sprintf("The input must match this %s grammar:\n%s", syntax, definition))
			}
		}
	}
	return &responsesCustomTool{name: name, description: strings.Join(parts, "\n\n")}
}

// responsesCustomToolChoice rewrites a Responses {"type":"custom"} tool choice
// into a named function choice when that custom tool was sent as a function.
// Other choices are returned unchanged.
func responsesCustomToolChoice(choice *Choice, customTools map[int]*responsesCustomTool) *Choice {
	if choice == nil || choice.Mode != ChoiceOpaque || choice.NativeType != responsesCustomToolType {
		return choice
	}
	var value map[string]any
	if err := kitutil.Unmarshal(choice.Raw, &value); err != nil {
		return choice
	}
	name := convmeta.NamespacedToolName(strings.TrimSpace(kitutil.Interface2String(value["namespace"])), strings.TrimSpace(kitutil.Interface2String(value["name"])))
	for _, tool := range customTools {
		if tool != nil && tool.name == name {
			return &Choice{Mode: ChoiceNamed, Kind: KindFunction, Name: name}
		}
	}
	return choice
}
