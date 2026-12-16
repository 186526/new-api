package toolconv

import (
	json "encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	sharedgemini "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/gemini"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func attachGeminiRequest(request any, set Set, options *convmeta.Options) (any, []types.ConversionDiagnostic, error) {
	target, ok := request.(*dto.GeminiChatRequest)
	if !ok || target == nil {
		return nil, nil, fmt.Errorf("expected Gemini generateContent request, got %T", request)
	}
	if set.Source == types.RelayFormatGemini {
		tools, err := rebuildGeminiToolGroups(set.Definitions)
		if err != nil {
			return nil, nil, err
		}
		if len(tools) > 0 {
			target.Tools, err = kitutil.Marshal(tools)
			if err != nil {
				return nil, nil, err
			}
		}
		if len(set.NativeToolConfig) > 0 {
			var config dto.ToolConfig
			if err := kitutil.Unmarshal(set.NativeToolConfig, &config); err != nil {
				return nil, nil, fmt.Errorf("toolConfig: %w", err)
			}
			target.ToolConfig = &config
		}
		return target, unsupportedHostedHistoryDiagnostics(types.RelayFormatGemini, set.History), nil
	}
	var (
		functions  []map[string]any
		tools      []any
		rawSchemas []dto.GeminiRawToolSchema
	)
	jsonSchema := options != nil && options.Gemini.SupportsJSONSchemaModel(set.Model)
	customTools, diagnostics := responsesCustomTools(set)
	for index, definition := range set.Definitions {
		switch definition.Kind {
		case KindFunction:
			if definition.Function == nil {
				continue
			}
			parametersField, parameters := "parameters", any(nil)
			if definition.Function.Parameters != nil {
				var schema any
				// Reads the client's request. A Chat or Responses client sends
				// parameters as any JSON value, and a number too large for float64
				// passes the request decode and fails here, so this rejection is
				// reachable from a client body.
				if err := kitutil.Unmarshal(definition.Function.Parameters, &schema); err != nil {
					return nil, diagnostics, reasoning.AsClientError(fmt.Errorf("tools[%d].parameters: %w", index, err))
				}
				var misfits []string
				parametersField, parameters, misfits = sharedgemini.FunctionParameters(schema, jsonSchema)
				if parametersField == "parametersJsonSchema" {
					// The schema goes unchanged; send the client's bytes and property order.
					parameters = definition.Function.Parameters
					rawSchemas = append(rawSchemas, dto.GeminiRawToolSchema{
						DeclarationIndex: len(functions),
						Parameters:       definition.Function.Parameters,
					})
				}
				if len(misfits) > 0 {
					diagnostics = append(diagnostics, presentationLoss(fmt.Sprintf("tools[%d].parameters", index), "gemini_schema_keyword_dropped",
						fmt.Sprintf("Gemini function parameters cannot carry %s", strings.Join(misfits, ", "))))
				}
			}
			function := map[string]any{
				"name":          definition.Function.Name,
				"description":   definition.Function.Description,
				parametersField: parameters,
			}
			deleteEmptyStrings(function)
			functions = append(functions, function)
			if definition.Function.Strict != nil {
				diagnostics = append(diagnostics, presentationLoss(fmt.Sprintf("tools[%d].strict", index), "unsupported_function_strict", "Gemini does not expose OpenAI function strictness"))
			}
		case KindWebSearch:
			call := newWebSearchCall(set, index, definition, types.RelayFormatGemini)
			call.Gemini = target
			handled, err := appendEncodedWebSearch(&tools, &diagnostics, call, options)
			if err != nil {
				return nil, diagnostics, err
			}
			if handled {
				continue
			}
			if set.Source == types.RelayFormatGemini && len(definition.Raw) > 0 {
				var tool map[string]any
				if err := kitutil.Unmarshal(definition.Raw, &tool); err != nil {
					return nil, diagnostics, err
				}
				tools = append(tools, tool)
			} else {
				tools = append(tools, map[string]any{"googleSearch": map[string]any{}})
			}
			if definition.WebSearch != nil {
				diagnostics = append(diagnostics, geminiWebSearchDiagnostics(index, definition.WebSearch)...)
			}
		case KindCodeExecution:
			if set.Source == types.RelayFormatGemini || definition.NativeType == "codeExecution" {
				tools = append(tools, map[string]any{"codeExecution": map[string]any{}})
				continue
			}
			diagnostics = append(diagnostics, semanticLoss(fmt.Sprintf("tools[%d]", index), "unverified_tool_mapping", "code execution semantics differ across providers"))
		case KindURLContext:
			if set.Source == types.RelayFormatGemini || definition.NativeType == "urlContext" {
				tools = append(tools, map[string]any{"urlContext": map[string]any{}})
				continue
			}
			diagnostics = append(diagnostics, semanticLoss(fmt.Sprintf("tools[%d]", index), "unverified_tool_mapping", "URL context has no verified mapping from the source protocol"))
		default:
			if set.Source == types.RelayFormatGemini && len(definition.Raw) > 0 {
				var tool map[string]any
				if err := kitutil.Unmarshal(definition.Raw, &tool); err != nil {
					return nil, diagnostics, err
				}
				tools = append(tools, tool)
				continue
			}
			if tool, handled := customTools[index]; handled {
				if tool != nil {
					functions = append(functions, map[string]any{
						"name":        tool.name,
						"description": tool.description,
						"parameters":  sharedgemini.CleanFunctionParameters(tool.inputSchema()),
					})
				}
				continue
			}
			// Other opaque tools may be server-executed and remain a semantic
			// loss under the default Safe policy.
			if set.Source == types.RelayFormatOpenAIResponses && definition.Kind == KindNative {
				diagnostics = append(diagnostics, semanticLoss(
					fmt.Sprintf("tools[%d]", index),
					"unsupported_opaque_tool",
					fmt.Sprintf("Gemini cannot represent OpenAI opaque tool %q; the definition was omitted", definition.NativeType),
				))
				continue
			}
			diagnostics = append(diagnostics, semanticLoss(
				fmt.Sprintf("tools[%d]", index),
				"unsupported_hosted_tool",
				fmt.Sprintf("Gemini generateContent has no verified mapping for hosted tool %q", definition.NativeType),
			))
		}
	}
	if len(functions) > 0 {
		for index := range rawSchemas {
			rawSchemas[index].ToolIndex = len(tools)
		}
		target.RawToolSchemas = rawSchemas
		tools = append(tools, map[string]any{"functionDeclarations": functions})
	}
	if len(tools) > 0 {
		encoded, err := kitutil.Marshal(tools)
		if err != nil {
			return nil, diagnostics, err
		}
		target.Tools = encoded
	}
	if len(functions) == 0 {
		diagnostics = append(diagnostics, unsupportedHostedHistoryDiagnostics(types.RelayFormatGemini, set.History)...)
		return target, append(diagnostics, toolChoiceWithoutToolsDiagnostics(set)...), nil
	}
	config, choiceDiagnostics := encodeGeminiChoice(responsesCustomToolChoice(set.Choice, customTools))
	target.ToolConfig = config
	diagnostics = append(diagnostics, choiceDiagnostics...)
	if set.ParallelAllowed != nil && !*set.ParallelAllowed {
		diagnostics = append(diagnostics, semanticLoss(
			"parallel_tool_calls",
			"unsupported_parallel_tool_control",
			"Gemini generateContent does not expose a request field equivalent to parallel_tool_calls",
		))
	}
	diagnostics = append(diagnostics, unsupportedHostedHistoryDiagnostics(types.RelayFormatGemini, set.History)...)
	return target, diagnostics, nil
}

func rebuildGeminiToolGroups(definitions []Definition) ([]map[string]any, error) {
	groups := make(map[int]map[string]any)
	indexes := make([]int, 0)
	for index, definition := range definitions {
		if len(definition.Raw) == 0 {
			return nil, fmt.Errorf("tools[%d]: missing native Gemini tool payload", index)
		}
		var fragment map[string]any
		if err := kitutil.Unmarshal(definition.Raw, &fragment); err != nil {
			return nil, fmt.Errorf("tools[%d]: %w", index, err)
		}
		group, exists := groups[definition.Group]
		if !exists {
			group = make(map[string]any)
			groups[definition.Group] = group
			indexes = append(indexes, definition.Group)
		}
		for key, value := range fragment {
			if key == "functionDeclarations" {
				existing, _ := group[key].([]any)
				incoming, ok := value.([]any)
				if !ok {
					return nil, fmt.Errorf("tools[%d].functionDeclarations must be an array", index)
				}
				group[key] = append(existing, incoming...)
				continue
			}
			group[key] = value
		}
	}
	sort.Ints(indexes)
	tools := make([]map[string]any, 0, len(indexes))
	for _, index := range indexes {
		tools = append(tools, groups[index])
	}
	return tools, nil
}

func geminiWebSearchDiagnostics(index int, search *WebSearch) []types.ConversionDiagnostic {
	if search == nil {
		return nil
	}
	path := fmt.Sprintf("tools[%d]", index)
	if search.Location == nil && len(search.AllowedDomains) == 0 && len(search.BlockedDomains) == 0 && search.SearchContextSize == "" && search.MaxUses == nil && len(search.AllowedCallers) == 0 && search.ResponseInclusion == "" && search.ExternalWebAccess == nil && len(search.ReturnTokenBudget) == 0 {
		return nil
	}
	var diagnostics []types.ConversionDiagnostic
	if len(search.AllowedDomains) > 0 || len(search.BlockedDomains) > 0 || search.ExternalWebAccess != nil || search.MaxUses != nil || len(search.AllowedCallers) > 0 {
		diagnostics = append(diagnostics, semanticLoss(path, "unsupported_search_constraints", "Gemini Google Search cannot preserve source web-search access or execution constraints"))
	}
	if search.Location != nil || search.SearchContextSize != "" || search.ResponseInclusion != "" || len(search.ReturnTokenBudget) > 0 {
		diagnostics = append(diagnostics, presentationLoss(path, "unsupported_search_tuning", "Gemini Google Search cannot preserve source web-search location or result tuning"))
	}
	return diagnostics
}

func geminiNativeWebSearchDiagnostics(index int, definition Definition, target types.RelayFormat) []types.ConversionDiagnostic {
	path := fmt.Sprintf("tools[%d]", index)
	switch definition.NativeType {
	case "googleSearch":
		if !geminiNativeToolHasConfiguration(definition) {
			return nil
		}
		return []types.ConversionDiagnostic{semanticLoss(
			path+".googleSearch",
			"unsupported_native_search_config",
			fmt.Sprintf("%s cannot preserve Gemini googleSearch configuration", target),
		)}
	case "googleSearchRetrieval":
		return []types.ConversionDiagnostic{semanticLoss(
			path+".googleSearchRetrieval",
			"legacy_search_semantics_unrepresentable",
			fmt.Sprintf("%s cannot preserve Gemini legacy dynamic-retrieval semantics", target),
		)}
	case "enterpriseWebSearch":
		return []types.ConversionDiagnostic{semanticLoss(
			path+".enterpriseWebSearch",
			"enterprise_search_semantics_unrepresentable",
			fmt.Sprintf("%s cannot replace Gemini enterprise search with public web search without changing its data source", target),
		)}
	default:
		return []types.ConversionDiagnostic{semanticLoss(
			path,
			"unverified_search_mapping",
			fmt.Sprintf("%s has no verified mapping for Gemini search tool %q", target, definition.NativeType),
		)}
	}
}

func geminiNativeToolHasConfiguration(definition Definition) bool {
	if len(definition.Raw) == 0 {
		return false
	}
	var wrapper map[string]json.RawMessage
	if kitutil.Unmarshal(definition.Raw, &wrapper) != nil {
		return true
	}
	payload := wrapper[definition.NativeType]
	if !rawJSONPresent(payload) {
		return false
	}
	if kitutil.GetJsonType(payload) != "object" {
		return true
	}
	var fields map[string]json.RawMessage
	return kitutil.Unmarshal(payload, &fields) != nil || len(fields) > 0
}

func encodeGeminiChoice(choice *Choice) (*dto.ToolConfig, []types.ConversionDiagnostic) {
	if choice == nil {
		return nil, nil
	}
	config := &dto.ToolConfig{FunctionCallingConfig: &dto.FunctionCallingConfig{}}
	if len(choice.AllowedNames) > 0 {
		config.FunctionCallingConfig.Mode = "ANY"
		config.FunctionCallingConfig.AllowedFunctionNames = append([]string(nil), choice.AllowedNames...)
		return config, nil
	}
	switch choice.Mode {
	case ChoiceAuto:
		config.FunctionCallingConfig.Mode = "AUTO"
	case ChoiceNone:
		config.FunctionCallingConfig.Mode = "NONE"
	case ChoiceRequired:
		config.FunctionCallingConfig.Mode = "ANY"
	case ChoiceNamed:
		if choice.Kind != KindFunction {
			return nil, []types.ConversionDiagnostic{semanticLoss("tool_choice", "unsupported_tool_choice", "Gemini generateContent does not expose an equivalent hosted-tool choice")}
		}
		config.FunctionCallingConfig.Mode = "ANY"
		config.FunctionCallingConfig.AllowedFunctionNames = []string{choice.Name}
	case ChoiceOpaque:
		return nil, []types.ConversionDiagnostic{semanticLoss("tool_choice", "unsupported_tool_choice", "Gemini cannot represent the source complex tool-choice policy")}
	}
	return config, nil
}
