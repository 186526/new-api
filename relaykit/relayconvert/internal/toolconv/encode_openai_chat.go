package toolconv

import (
	"fmt"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func attachOpenAIChatRequest(request any, set Set, options *convmeta.Options) (any, []types.ConversionDiagnostic, error) {
	target, ok := request.(*dto.GeneralOpenAIRequest)
	if !ok || target == nil {
		return nil, nil, fmt.Errorf("expected OpenAI chat completions request, got %T", request)
	}
	customTools, diagnostics := responsesCustomTools(set)
	// chatWebSearchEncoded reports that the host encoder handled the hosted
	// web search; it may have written a tools[] entry or top-level fields
	// instead of web_search_options.
	chatWebSearchEncoded := false
	for index, definition := range set.Definitions {
		switch definition.Kind {
		case KindFunction:
			if definition.Function == nil {
				continue
			}
			parameters, schemaDiagnostics, err := jsonSchemaParameters(index, definition.Function)
			if err != nil {
				return nil, diagnostics, err
			}
			diagnostics = append(diagnostics, schemaDiagnostics...)
			target.Tools = append(target.Tools, dto.ToolCallRequest{
				Type: "function",
				Function: dto.FunctionRequest{
					Name:        definition.Function.Name,
					Description: definition.Function.Description,
					Parameters:  parameters,
					Strict:      definition.Function.Strict,
				},
			})
		case KindWebSearch:
			if set.Source == types.RelayFormatGemini {
				diagnostics = append(diagnostics, geminiNativeWebSearchDiagnostics(index, definition, types.RelayFormatOpenAI)...)
			}
			if target.WebSearchOptions != nil || chatWebSearchEncoded {
				diagnostics = append(diagnostics, semanticLoss(
					fmt.Sprintf("tools[%d]", index),
					"duplicate_hosted_web_search",
					"Chat Completions carries one hosted web search; this definition was dropped",
				))
				continue
			}
			call := newWebSearchCall(set, index, definition, types.RelayFormatOpenAI)
			call.Chat = target
			tool, encoderDiagnostics, handled, err := encodeWebSearch(call, options)
			if err != nil {
				return nil, diagnostics, err
			}
			if handled {
				diagnostics = append(diagnostics, encoderDiagnostics...)
				chatWebSearchEncoded = true
				if tool != nil {
					chatTool, ok := tool.(dto.ToolCallRequest)
					if !ok {
						return nil, diagnostics, fmt.Errorf("%s: Chat web-search encoder returned %T, want dto.ToolCallRequest", call.Path(), tool)
					}
					target.Tools = append(target.Tools, chatTool)
				}
				continue
			}
			webSearchOptions := &dto.WebSearchOptions{}
			if definition.WebSearch != nil {
				webSearchOptions.SearchContextSize = definition.WebSearch.SearchContextSize
				if definition.WebSearch.Location != nil {
					location := map[string]any{
						"type":        "approximate",
						"approximate": locationMap(definition.WebSearch.Location),
					}
					webSearchOptions.UserLocation, _ = kitutil.Marshal(location)
				}
				diagnostics = append(diagnostics, openAIChatWebSearchDiagnostics(index, definition.WebSearch)...)
			}
			target.WebSearchOptions = webSearchOptions
		default:
			if tool, handled := customTools[index]; handled {
				if tool != nil {
					target.Tools = append(target.Tools, tool.chatTool())
				}
				continue
			}
			diagnostics = append(diagnostics, semanticLoss(
				fmt.Sprintf("tools[%d]", index),
				"unsupported_hosted_tool",
				fmt.Sprintf("OpenAI Chat Completions cannot represent hosted tool %q", definition.NativeType),
			))
		}
	}

	diagnostics = append(diagnostics, unsupportedHostedHistoryDiagnostics(types.RelayFormatOpenAI, set.History)...)
	if chatWebSearchEncoded && forcedWebSearch(set.Choice) {
		// The encoder received Forced and expressed it in its own encoding.
		set.Choice = nil
	}
	if len(target.Tools) == 0 {
		return target, append(diagnostics, toolChoiceWithoutToolsDiagnostics(set)...), nil
	}
	normalizedChoice, allowedChoiceDiagnostics := narrowAllowedFunctionChoice(responsesCustomToolChoice(set.Choice, customTools), types.RelayFormatOpenAI)
	choice, choiceDiagnostics := encodeOpenAIChatChoice(normalizedChoice)
	target.ToolChoice = choice
	target.ParallelTooCalls = set.ParallelAllowed
	diagnostics = append(diagnostics, allowedChoiceDiagnostics...)
	diagnostics = append(diagnostics, choiceDiagnostics...)
	return target, diagnostics, nil
}

func openAIChatWebSearchDiagnostics(index int, search *WebSearch) []types.ConversionDiagnostic {
	if search == nil {
		return nil
	}
	path := fmt.Sprintf("tools[%d]", index)
	var diagnostics []types.ConversionDiagnostic
	if len(search.AllowedDomains) > 0 || len(search.BlockedDomains) > 0 {
		diagnostics = append(diagnostics, semanticLoss(path+".domains", "unsupported_domain_filter", "Chat Completions web_search_options cannot preserve domain access constraints"))
	}
	if search.MaxUses != nil {
		diagnostics = append(diagnostics, semanticLoss(path+".max_uses", "unsupported_search_limit", "Chat Completions cannot preserve Claude max_uses"))
	}
	if len(search.AllowedCallers) > 0 || search.ExternalWebAccess != nil {
		diagnostics = append(diagnostics, semanticLoss(path, "unsupported_search_controls", "Chat Completions cannot preserve caller or external-access constraints"))
	}
	if search.ResponseInclusion != "" || len(search.ReturnTokenBudget) > 0 {
		diagnostics = append(diagnostics, presentationLoss(path, "unsupported_search_tuning", "Chat Completions cannot preserve response-inclusion or return-token tuning"))
	}
	return diagnostics
}

func encodeOpenAIChatChoice(choice *Choice) (any, []types.ConversionDiagnostic) {
	if choice == nil {
		return nil, nil
	}
	switch choice.Mode {
	case ChoiceAuto:
		return "auto", nil
	case ChoiceNone:
		return "none", nil
	case ChoiceRequired:
		return "required", nil
	case ChoiceNamed:
		if choice.Kind == KindFunction {
			return map[string]any{"type": "function", "function": map[string]any{"name": choice.Name}}, nil
		}
		if choice.Kind == KindWebSearch {
			return nil, []types.ConversionDiagnostic{presentationLoss("tool_choice", "implicit_search_choice", "Chat Completions expresses hosted search through web_search_options instead of tool_choice")}
		}
	}
	return nil, []types.ConversionDiagnostic{semanticLoss("tool_choice", "unsupported_tool_choice", "Chat Completions cannot represent the source hosted tool choice")}
}
