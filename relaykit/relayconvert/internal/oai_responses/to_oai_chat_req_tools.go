package oairesponses

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

const responsesToolTypeFunction = "function"

// responsesHostedToolTypes are the Responses tools whose execution happens on
// the provider side. Chat Completions has no tools[] entry for any of them and
// rejects the whole request when one appears, so they are stripped instead of
// forwarded. The list is explicit so a known type is reported as a lost hosted
// capability and an unrecognised one as an unknown type; both are stripped.
//
// web_fetch and web_fetch_20250910 are absent on purpose. They are Anthropic
// tool names (the Claude lane writes {"type":"web_fetch_20250910"} at
// service/websearch/hosted_claude.go:71), and no OpenAI-family document lists
// either as a Responses tools[].type, so a Responses request cannot carry one as
// a hosted definition this list would have to name.
var responsesHostedToolTypes = []string{
	"web_search",
	"web_search_2025_08_26",
	"web_search_preview",
	"web_search_preview_2025_03_11",
	"file_search",
	"code_interpreter",
	"image_generation",
	"computer_use",
	"computer_use_preview",
	"mcp",
	"local_shell",
	"apply_patch",
}

// ResponsesHostedToolTypes returns the hosted tool types this package strips.
// The native Responses lane reads the same list: both lanes must agree on what
// counts as hosted, or a type one lane removes still reaches an upstream
// through the other.
func ResponsesHostedToolTypes() []string {
	return append([]string(nil), responsesHostedToolTypes...)
}

func responsesRequestToolsToChat(ctx context.Context, raw json.RawMessage) ([]dto.ToolCallRequest, bool, error) {
	if !rawJSONPresent(raw) {
		return nil, false, nil
	}

	var tools []json.RawMessage
	if err := kitutil.Unmarshal(raw, &tools); err != nil {
		return nil, false, clientInputError(fmt.Errorf("invalid tools: %w", err))
	}

	out := make([]dto.ToolCallRequest, 0, len(tools))
	stripped := false
	for index, rawTool := range tools {
		var tool map[string]any
		if err := kitutil.Unmarshal(rawTool, &tool); err != nil {
			return nil, false, clientInputError(fmt.Errorf("invalid tools: %w", err))
		}
		toolType := strings.TrimSpace(kitutil.Interface2String(tool["type"]))
		if toolType == responsesToolTypeFunction {
			out = append(out, dto.ToolCallRequest{
				Type: responsesToolTypeFunction,
				Function: dto.FunctionRequest{
					Name:        strings.TrimSpace(kitutil.Interface2String(tool["name"])),
					Description: kitutil.Interface2String(tool["description"]),
					Parameters:  kitutil.ObjectMember(rawTool, "parameters"),
					Strict:      responsesToolStrict(tool),
				},
			})
			continue
		}

		stripped = true
		// A hosted tool runs on the provider side and has no Chat tools[]
		// entry; forwarding its raw object makes the upstream reject the whole
		// request, which the relay then reports as every channel failing. An
		// unrecognised type is stripped the same way, because Chat validation
		// rejects it just as it rejects a known hosted one.
		code, message := "unsupported_hosted_tool", "the hosted tool %q has no OpenAI Chat Completions equivalent; the tool was omitted"
		if !slices.Contains(responsesHostedToolTypes, toolType) {
			code, message = "unsupported_tool_type", "OpenAI Chat Completions has no tool of type %q; the tool was omitted"
		}
		convdiag.Add(ctx, types.ConversionDiagnostic{
			Code:     code,
			Path:     fmt.Sprintf("tools[%d]", index),
			Message:  fmt.Sprintf(message, toolType),
			Severity: types.ConversionDiagnosticWarning,
		})
	}

	if len(out) == 0 {
		// Chat rejects an empty tools array, so nothing is sent instead.
		return nil, stripped, nil
	}
	return out, stripped, nil
}

// responsesToolStrict reads a function tool's strict flag. The flag rides on
// the tool object in Responses, while Chat carries it inside the function, so
// the conversion moves it to dto.FunctionRequest.Strict where the Chat
// encoder writes it back.
func responsesToolStrict(tool map[string]any) *bool {
	strict, ok := tool["strict"].(bool)
	if !ok {
		return nil
	}
	return &strict
}

// responsesToolChoiceToChatSurviving drops a tool_choice the request can no
// longer satisfy once a tool was stripped. Chat rejects a choice that names a
// tool it was not sent, and rejects "required" without tools, which is the
// same upstream failure the stripped tool would have caused. parallel_tool_calls
// follows the same rule at the call site.
func responsesToolChoiceToChatSurviving(ctx context.Context, choice any, tools []dto.ToolCallRequest) any {
	if choice == nil {
		return nil
	}
	names := make(map[string]struct{}, len(tools))
	for _, tool := range tools {
		names[tool.Function.Name] = struct{}{}
	}
	unsatisfied := func(reason string) any {
		convdiag.Add(ctx, types.ConversionDiagnostic{
			Code:     "tool_choice_without_tools",
			Path:     "tool_choice",
			Message:  reason,
			Severity: types.ConversionDiagnosticWarning,
		})
		return nil
	}

	if mode, ok := choice.(string); ok {
		if mode == "required" && len(tools) == 0 {
			return unsatisfied("the request carries no function tool after conversion, so tool_choice \"required\" was omitted")
		}
		return choice
	}
	named, ok := choice.(map[string]any)
	if !ok {
		return choice
	}
	function, ok := named["function"].(map[string]any)
	if !ok {
		return unsatisfied(fmt.Sprintf("tool_choice named a tool that was omitted, so it was dropped: %v", named["type"]))
	}
	name := strings.TrimSpace(kitutil.Interface2String(function["name"]))
	if _, survives := names[name]; !survives {
		return unsatisfied(fmt.Sprintf("tool_choice named tool %q, which was omitted", name))
	}
	return choice
}

func responsesRequestToolChoiceToChat(raw json.RawMessage) (any, error) {
	if !rawJSONPresent(raw) {
		return nil, nil
	}
	if kitutil.GetJsonType(raw) == "string" {
		var choice string
		if err := kitutil.Unmarshal(raw, &choice); err != nil {
			return nil, clientInputError(fmt.Errorf("invalid tool_choice: %w", err))
		}
		return choice, nil
	}

	var choice map[string]any
	if err := kitutil.Unmarshal(raw, &choice); err != nil {
		return nil, clientInputError(fmt.Errorf("invalid tool_choice: %w", err))
	}
	if kitutil.Interface2String(choice["type"]) == "function" {
		name := strings.TrimSpace(kitutil.Interface2String(choice["name"]))
		if name != "" {
			return map[string]any{
				"type": "function",
				"function": map[string]any{
					"name": name,
				},
			}, nil
		}
	}
	return choice, nil
}

func RequestToolChoiceToChat(raw json.RawMessage) (any, error) {
	return responsesRequestToolChoiceToChat(raw)
}
