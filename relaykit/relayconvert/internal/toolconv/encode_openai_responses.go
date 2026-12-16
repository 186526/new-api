package toolconv

import (
	json "encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func attachOpenAIResponsesRequest(request any, set Set, options *convmeta.Options) (any, []types.ConversionDiagnostic, error) {
	target, ok := request.(*dto.OpenAIResponsesRequest)
	if !ok || target == nil {
		return nil, nil, fmt.Errorf("expected OpenAI Responses request, got %T", request)
	}
	tools := make([]any, 0, len(set.Definitions))
	var diagnostics []types.ConversionDiagnostic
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
			tool := map[string]any{
				"type":        "function",
				"name":        definition.Function.Name,
				"description": definition.Function.Description,
				"parameters":  parameters,
			}
			if definition.Function.Strict != nil {
				tool["strict"] = *definition.Function.Strict
			}
			deleteEmptyStrings(tool)
			tools = append(tools, tool)
		case KindWebSearch:
			if set.Source == types.RelayFormatGemini {
				diagnostics = append(diagnostics, geminiNativeWebSearchDiagnostics(index, definition, types.RelayFormatOpenAIResponses)...)
			}
			call := newWebSearchCall(set, index, definition, types.RelayFormatOpenAIResponses)
			call.Responses = target
			handled, err := appendEncodedWebSearch(&tools, &diagnostics, call, options)
			if err != nil {
				return nil, diagnostics, err
			}
			if handled {
				continue
			}
			webSearch := definition.WebSearch
			toolType := "web_search"
			if set.Source == types.RelayFormatOpenAIResponses && definition.NativeType != "" {
				toolType = definition.NativeType
			}
			tool := map[string]any{"type": toolType}
			if webSearch != nil {
				if webSearch.SearchContextSize != "" {
					tool["search_context_size"] = webSearch.SearchContextSize
				}
				if webSearch.Location != nil {
					location := locationMap(webSearch.Location)
					location["type"] = "approximate"
					tool["user_location"] = location
				}
				if len(webSearch.AllowedDomains) > 0 {
					tool["filters"] = map[string]any{"allowed_domains": webSearch.AllowedDomains}
				}
				if webSearch.ExternalWebAccess != nil {
					tool["external_web_access"] = *webSearch.ExternalWebAccess
				}
				if len(webSearch.ReturnTokenBudget) > 0 {
					var budget any
					// Reads the client's request: the decoder stores this member's own
					// bytes, so any failure here belongs to the client. Marked because
					// it is the only decoder of this member in the function, and a
					// decoder that rejected an unreadable value earlier is an
					// implementation detail this line must not depend on.
					if err := kitutil.Unmarshal(webSearch.ReturnTokenBudget, &budget); err != nil {
						return nil, diagnostics, reasoning.AsClientError(fmt.Errorf("tools[%d].return_token_budget: %w", index, err))
					}
					tool["return_token_budget"] = budget
				}
				diagnostics = append(diagnostics, openAIResponsesWebSearchDiagnostics(index, webSearch)...)
			}
			tools = append(tools, tool)
		default:
			if set.Source == types.RelayFormatOpenAIResponses && len(definition.Raw) > 0 {
				var tool any
				if err := kitutil.Unmarshal(definition.Raw, &tool); err != nil {
					return nil, diagnostics, err
				}
				tools = append(tools, tool)
				continue
			}
			diagnostics = append(diagnostics, semanticLoss(
				fmt.Sprintf("tools[%d]", index),
				"unsupported_hosted_tool",
				fmt.Sprintf("OpenAI Responses has no verified mapping for hosted tool %q", definition.NativeType),
			))
		}
	}
	historyDiagnostics, err := appendHostedHistoryToOpenAIResponses(target, set)
	if err != nil {
		return nil, diagnostics, err
	}
	diagnostics = append(diagnostics, historyDiagnostics...)
	if len(tools) == 0 {
		return target, append(diagnostics, toolChoiceWithoutToolsDiagnostics(set)...), nil
	}
	encoded, err := kitutil.Marshal(tools)
	if err != nil {
		return nil, diagnostics, err
	}
	target.Tools = encoded
	normalizedChoice, allowedChoiceDiagnostics := narrowAllowedFunctionChoice(set.Choice, types.RelayFormatOpenAIResponses)
	choice, choiceDiagnostics, err := encodeOpenAIResponsesChoice(normalizedChoice, set.Source)
	if err != nil {
		return nil, diagnostics, err
	}
	target.ToolChoice = choice
	if set.ParallelAllowed != nil {
		target.ParallelToolCalls, _ = kitutil.Marshal(*set.ParallelAllowed)
	}
	diagnostics = append(diagnostics, allowedChoiceDiagnostics...)
	diagnostics = append(diagnostics, choiceDiagnostics...)
	return target, diagnostics, nil
}

// appendHostedHistoryToOpenAIResponses rewrites the hosted-tool continuation
// items of a request as Responses input items.
//
// Every rejection below is marked as a client error: the history entries come
// from the client's own body (hostedHistoryItem and extractClaudeHostedHistory
// both build them from the request), so a member this function cannot decode is
// the client's bytes, not an upstream answer.
func appendHostedHistoryToOpenAIResponses(target *dto.OpenAIResponsesRequest, set Set) ([]types.ConversionDiagnostic, error) {
	if len(set.History) == 0 {
		return nil, nil
	}
	input, err := responsesInputItems(target.Input)
	if err != nil {
		return nil, err
	}
	itemsBySourceIndex := make(map[int][]map[string]any)
	mixedBySourceIndex := make(map[int]bool)
	convertedByID := make(map[string]map[string]any)
	var diagnostics []types.ConversionDiagnostic
	for index, history := range set.History {
		if history.MessageHasRegular {
			mixedBySourceIndex[history.MessageIndex] = true
		}
		var item map[string]any
		if set.Source == types.RelayFormatOpenAIResponses && len(history.Raw) > 0 {
			if err := kitutil.Unmarshal(history.Raw, &item); err != nil {
				return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d]: %w", index, err))
			}
		} else {
			outputType := responsesTypeFromHostedKind(history.Kind)
			if outputType == "" {
				diagnostics = append(diagnostics, semanticLoss(
					fmt.Sprintf("hosted_history[%d]", index),
					"hosted_tool_history_unsupported",
					fmt.Sprintf("%s cannot preserve hosted-tool continuation item %q", types.RelayFormatOpenAIResponses, history.NativeType),
				))
				continue
			}
			id := history.ID
			if id == "" {
				id = history.CallID
			}
			if strings.HasSuffix(history.NativeType, "_tool_result") || history.NativeType == "mcp_tool_result" {
				if call, exists := convertedByID[history.CallID]; exists {
					failed := history.Status == "failed"
					if failed {
						call["status"] = "failed"
					} else {
						call["status"] = "completed"
					}
					if history.Kind == KindMCP {
						if len(history.Results) > 0 {
							var (
								encoded    json.RawMessage
								normalized bool
								err        error
							)
							if failed {
								encoded, normalized, err = responsesMCPErrorFromClaudeContent(history.Results, "")
							} else {
								encoded, normalized, err = responsesMCPStringFromClaudeContent(history.Results)
							}
							if err != nil {
								diagnostics = append(diagnostics, semanticLoss(
									fmt.Sprintf("hosted_history[%d].content", index),
									"mcp_result_unrepresentable",
									err.Error(),
								))
								continue
							}
							var value string
							if err := kitutil.Unmarshal(encoded, &value); err != nil {
								return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].content: %w", index, err))
							}
							if failed {
								call["error"] = value
							} else {
								call["output"] = value
							}
							if normalized {
								diagnostics = append(diagnostics, presentationLoss(
									fmt.Sprintf("hosted_history[%d].content", index),
									"mcp_text_result_normalized",
									"Claude's single MCP text block was normalized to a Responses output string",
								))
							}
						}
					} else if history.Kind == KindWebSearch && len(history.Results) > 0 {
						diagnostics = append(diagnostics, presentationLoss(
							fmt.Sprintf("hosted_history[%d].content", index),
							"web_search_result_omitted",
							"Claude web-search result content has no field on a Responses web_search_call",
						))
					}
					continue
				}
			}
			item = map[string]any{
				"type":   outputType,
				"id":     id,
				"status": history.Status,
			}
			if item["status"] == "" {
				item["status"] = "in_progress"
			}
			switch history.Kind {
			case KindWebSearch:
				action, err := dto.NormalizeResponsesWebSearchAction(history.Action)
				if err != nil {
					return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].action: %w", index, err))
				}
				var actionValue any
				if err := kitutil.Unmarshal(action, &actionValue); err != nil {
					return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].action: %w", index, err))
				}
				item["action"] = actionValue
			case KindMCP:
				if strings.TrimSpace(history.Name) == "" || strings.TrimSpace(history.ServerName) == "" {
					diagnostics = append(diagnostics, semanticLoss(
						fmt.Sprintf("hosted_history[%d]", index),
						"mcp_identity_missing",
						"Claude MCP history requires both name and server_name for Responses mapping",
					))
					continue
				}
				item["name"] = history.Name
				item["server_label"] = history.ServerName
				if len(history.Action) > 0 {
					arguments, err := responsesMCPArgumentsFromClaude(history.Action)
					if err != nil {
						diagnostics = append(diagnostics, semanticLoss(
							fmt.Sprintf("hosted_history[%d].input", index),
							"mcp_arguments_unrepresentable",
							err.Error(),
						))
						continue
					}
					var value string
					if err := kitutil.Unmarshal(arguments, &value); err != nil {
						return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].input: %w", index, err))
					}
					item["arguments"] = value
				} else {
					diagnostics = append(diagnostics, semanticLoss(
						fmt.Sprintf("hosted_history[%d].input", index),
						"mcp_arguments_missing",
						"Claude MCP history has no input object",
					))
					continue
				}
				if len(history.Results) > 0 {
					failed := history.Status == "failed"
					var encoded json.RawMessage
					var normalized bool
					if failed {
						encoded, normalized, err = responsesMCPErrorFromClaudeContent(history.Results, "")
					} else {
						encoded, normalized, err = responsesMCPStringFromClaudeContent(history.Results)
					}
					if err != nil {
						diagnostics = append(diagnostics, semanticLoss(
							fmt.Sprintf("hosted_history[%d].content", index),
							"mcp_result_unrepresentable",
							err.Error(),
						))
						continue
					}
					var value string
					if err := kitutil.Unmarshal(encoded, &value); err != nil {
						return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].content: %w", index, err))
					}
					if failed {
						item["error"] = value
						item["status"] = "failed"
					} else {
						item["output"] = value
						item["status"] = "completed"
					}
					if normalized {
						diagnostics = append(diagnostics, presentationLoss(
							fmt.Sprintf("hosted_history[%d].content", index),
							"mcp_text_result_normalized",
							"Claude's single MCP text block was normalized to a Responses output string",
						))
					}
				}
				if len(history.Caller) > 0 {
					var caller any
					if err := kitutil.Unmarshal(history.Caller, &caller); err != nil {
						return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].caller: %w", index, err))
					}
					item["caller"] = caller
				}
			}
			if id != "" {
				convertedByID[id] = item
			}
		}
		itemsBySourceIndex[history.MessageIndex] = append(itemsBySourceIndex[history.MessageIndex], item)
	}
	if len(itemsBySourceIndex) == 0 {
		if len(diagnostics) > 0 {
			return diagnostics, nil
		}
		return unsupportedHostedHistoryDiagnostics(types.RelayFormatOpenAIResponses, set.History), nil
	}
	merged := make([]map[string]any, 0, len(input)+len(set.History))
	inputIndex := 0
	maxSourceIndex := 0
	for _, history := range set.History {
		if history.MessageIndex > maxSourceIndex {
			maxSourceIndex = history.MessageIndex
		}
	}
	for sourceIndex := 0; sourceIndex <= maxSourceIndex || inputIndex < len(input); sourceIndex++ {
		if hostedItems := itemsBySourceIndex[sourceIndex]; len(hostedItems) > 0 {
			if !mixedBySourceIndex[sourceIndex] {
				merged = append(merged, hostedItems...)
				continue
			}
			merged = append(merged, hostedItems...)
			if inputIndex < len(input) {
				merged = append(merged, input[inputIndex])
				inputIndex++
			}
			diagnostics = append(diagnostics, semanticLoss(
				fmt.Sprintf("hosted_history[%d]", sourceIndex),
				"hosted_tool_order_unrepresentable",
				"hosted and ordinary blocks share one source message, but Responses represents hosted calls as separate input items",
			))
			continue
		}
		if inputIndex < len(input) {
			merged = append(merged, input[inputIndex])
			inputIndex++
		}
	}
	encoded, err := kitutil.Marshal(merged)
	if err != nil {
		return nil, err
	}
	target.Input = encoded
	diagnostics = append(diagnostics, presentationLoss(
		"input",
		"hosted_tool_history_approximated",
		"hosted-tool continuation state is preserved, but provider-specific item fields may differ",
	))
	return diagnostics, nil
}

func responsesInputItems(raw json.RawMessage) ([]map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	switch kitutil.GetJsonType(raw) {
	case "array":
		var input []map[string]any
		if err := kitutil.Unmarshal(raw, &input); err != nil {
			return nil, fmt.Errorf("invalid Responses input: %w", err)
		}
		return input, nil
	case "string":
		var text string
		if err := kitutil.Unmarshal(raw, &text); err != nil {
			return nil, fmt.Errorf("invalid Responses input: %w", err)
		}
		return []map[string]any{{"role": "user", "content": text}}, nil
	default:
		return nil, fmt.Errorf("cannot append hosted-tool history to Responses input type %q", kitutil.GetJsonType(raw))
	}
}

func openAIResponsesWebSearchDiagnostics(index int, search *WebSearch) []types.ConversionDiagnostic {
	if search == nil {
		return nil
	}
	path := fmt.Sprintf("tools[%d]", index)
	var diagnostics []types.ConversionDiagnostic
	if search.MaxUses != nil {
		diagnostics = append(diagnostics, semanticLoss(path+".max_uses", "unsupported_search_limit", "OpenAI Responses cannot preserve Claude max_uses"))
	}
	if len(search.BlockedDomains) > 0 {
		diagnostics = append(diagnostics, semanticLoss(path+".blocked_domains", "unsupported_blocked_domains", "OpenAI Responses web search supports allow filters but not Claude blocked_domains"))
	}
	if len(search.AllowedCallers) > 0 {
		diagnostics = append(diagnostics, semanticLoss(path, "unsupported_search_controls", "OpenAI Responses cannot preserve Claude caller constraints"))
	}
	if search.ResponseInclusion != "" {
		diagnostics = append(diagnostics, presentationLoss(path+".response_inclusion", "unsupported_search_tuning", "OpenAI Responses cannot preserve Claude response-inclusion tuning"))
	}
	return diagnostics
}

func encodeOpenAIResponsesChoice(choice *Choice, source types.RelayFormat) (json.RawMessage, []types.ConversionDiagnostic, error) {
	if choice == nil {
		return nil, nil, nil
	}
	var value any
	switch choice.Mode {
	case ChoiceAuto, ChoiceNone, ChoiceRequired:
		value = string(choice.Mode)
	case ChoiceNamed:
		if len(choice.Raw) > 0 && choice.NativeType != "" {
			return append(json.RawMessage(nil), choice.Raw...), nil, nil
		}
		switch choice.Kind {
		case KindFunction:
			value = map[string]any{"type": "function", "name": choice.Name}
		case KindWebSearch:
			value = map[string]any{"type": "web_search"}
		default:
			return nil, []types.ConversionDiagnostic{semanticLoss("tool_choice", "unsupported_tool_choice", "OpenAI Responses has no verified hosted tool-choice mapping")}, nil
		}
	case ChoiceOpaque:
		if source == types.RelayFormatOpenAIResponses && len(choice.Raw) > 0 {
			return append(json.RawMessage(nil), choice.Raw...), nil, nil
		}
		return nil, []types.ConversionDiagnostic{semanticLoss("tool_choice", "unsupported_tool_choice", "OpenAI Responses cannot reconstruct the source complex tool choice")}, nil
	}
	encoded, err := kitutil.Marshal(value)
	return encoded, nil, err
}
