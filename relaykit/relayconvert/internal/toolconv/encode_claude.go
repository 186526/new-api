package toolconv

import (
	json "encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	sharedclaude "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/claude"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func attachClaudeRequest(request any, set Set, options *convmeta.Options) (any, []types.ConversionDiagnostic, error) {
	target, ok := request.(*dto.ClaudeRequest)
	if !ok || target == nil {
		return nil, nil, fmt.Errorf("expected Claude Messages request, got %T", request)
	}
	tools := make([]any, 0, len(set.Definitions))
	customTools, diagnostics := responsesCustomTools(set)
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
			// The client wrote these parameters, and Claude needs a base object
			// schema: this is the one branch of AttachRequest a plain OpenAI or
			// Responses client reaches by sending a parameters value that is not
			// an object.
			inputSchema, flattened, ok := sharedclaude.FunctionParametersToInputSchema(parameters)
			if !ok {
				return nil, diagnostics, reasoning.AsClientError(fmt.Errorf("tools[%d].input_schema: function parameters must be a JSON object", index))
			}
			if len(flattened) > 0 {
				diagnostics = append(diagnostics, presentationLoss(
					fmt.Sprintf("tools[%d].input_schema", index),
					"claude_top_level_schema_union_flattened",
					fmt.Sprintf("Claude input_schema does not support %s at the top level; the branches were merged into one object schema", strings.Join(flattened, ", ")),
				))
			}
			tools = append(tools, &dto.Tool{
				Name:        definition.Function.Name,
				Description: definition.Function.Description,
				InputSchema: inputSchema,
				Strict:      definition.Function.Strict,
			})
		case KindWebSearch:
			if set.Source == types.RelayFormatGemini {
				diagnostics = append(diagnostics, geminiNativeWebSearchDiagnostics(index, definition, types.RelayFormatClaude)...)
			}
			call := newWebSearchCall(set, index, definition, types.RelayFormatClaude)
			call.Claude = target
			handled, err := appendEncodedWebSearch(&tools, &diagnostics, call, options)
			if err != nil {
				return nil, diagnostics, err
			}
			if handled {
				continue
			}
			toolType := "web_search_20250305"
			if set.Source == types.RelayFormatClaude && isKnownClaudeWebSearchType(definition.NativeType) {
				toolType = definition.NativeType
			} else if options != nil && options.Claude.WebSearchToolVersion != "" {
				if !isKnownClaudeWebSearchType(options.Claude.WebSearchToolVersion) {
					return nil, diagnostics, fmt.Errorf("unsupported Claude web-search tool version %q", options.Claude.WebSearchToolVersion)
				}
				toolType = options.Claude.WebSearchToolVersion
			}
			webSearch := definition.WebSearch
			// Both checks are defensive and unreachable from any client body.
			// BlockedDomains and ResponseInclusion are assigned only by
			// decodeClaudeDefinition, which rejects the same two conditions at its
			// own decode site before this definition can reach AttachRequest, so
			// no request can carry a value that trips them here. They stay marked
			// so a decoder that stops checking cannot turn the rejection into a
			// 500, and so the pair is not mistaken for the live check it mirrors.
			if webSearch != nil && len(webSearch.AllowedDomains) > 0 && len(webSearch.BlockedDomains) > 0 {
				return nil, diagnostics, reasoning.AsClientError(fmt.Errorf("tools[%d]: allowed_domains and blocked_domains are mutually exclusive", index))
			}
			if webSearch != nil && webSearch.ResponseInclusion != "" && !claudeWebSearchSupportsResponseInclusion(toolType) {
				return nil, diagnostics, reasoning.AsClientError(fmt.Errorf("tools[%d].response_inclusion requires Claude web_search_20260318", index))
			}
			tool := map[string]any{"type": toolType, "name": "web_search"}
			if webSearch != nil {
				if webSearch.Location != nil {
					location := locationMap(webSearch.Location)
					location["type"] = "approximate"
					tool["user_location"] = location
				}
				if len(webSearch.AllowedDomains) > 0 {
					tool["allowed_domains"] = webSearch.AllowedDomains
				}
				if len(webSearch.BlockedDomains) > 0 {
					tool["blocked_domains"] = webSearch.BlockedDomains
				}
				if webSearch.MaxUses != nil {
					tool["max_uses"] = *webSearch.MaxUses
				}
				if len(webSearch.AllowedCallers) > 0 {
					tool["allowed_callers"] = webSearch.AllowedCallers
				}
				if webSearch.ResponseInclusion != "" {
					tool["response_inclusion"] = webSearch.ResponseInclusion
				}
				diagnostics = append(diagnostics, claudeWebSearchDiagnostics(index, webSearch)...)
			}
			tools = append(tools, tool)
		default:
			if set.Source == types.RelayFormatClaude && len(definition.Raw) > 0 {
				var tool any
				if err := kitutil.Unmarshal(definition.Raw, &tool); err != nil {
					return nil, diagnostics, err
				}
				tools = append(tools, tool)
				continue
			}
			if tool, handled := customTools[index]; handled {
				if tool != nil {
					inputSchema, _ := kitutil.Marshal(tool.inputSchema())
					tools = append(tools, &dto.Tool{
						Name:        tool.name,
						Description: tool.description,
						InputSchema: inputSchema,
					})
				}
				continue
			}
			diagnostics = append(diagnostics, semanticLoss(
				fmt.Sprintf("tools[%d]", index),
				"unsupported_hosted_tool",
				fmt.Sprintf("Claude Messages has no verified mapping for hosted tool %q", definition.NativeType),
			))
		}
	}
	historyDiagnostics, err := appendHostedHistoryToClaude(target, set)
	if err != nil {
		return nil, diagnostics, err
	}
	diagnostics = append(diagnostics, historyDiagnostics...)
	if len(tools) == 0 {
		return target, append(diagnostics, toolChoiceWithoutToolsDiagnostics(set)...), nil
	}
	target.Tools = tools
	normalizedChoice, allowedChoiceDiagnostics := narrowAllowedFunctionChoice(responsesCustomToolChoice(set.Choice, customTools), types.RelayFormatClaude)
	diagnostics = append(diagnostics, allowedChoiceDiagnostics...)
	forced := normalizedChoice != nil && (normalizedChoice.Mode == ChoiceRequired || normalizedChoice.Mode == ChoiceNamed)
	manualThinking := target.Thinking != nil && target.Thinking.Type == "enabled"
	if forced && manualThinking && set.Source != types.RelayFormatClaude {
		downgraded := *normalizedChoice
		downgraded.Mode = ChoiceAuto
		normalizedChoice = &downgraded
		diagnostics = append(diagnostics, semanticLoss("tool_choice", "forced_tool_choice_downgraded",
			"Claude rejects forced tool use while manual extended thinking is enabled; tool_choice was sent as auto, so the model may answer without calling a tool"))
	}
	choice, choiceDiagnostics := encodeClaudeChoice(normalizedChoice, set.ParallelAllowed, set.Source)
	target.ToolChoice = choice
	diagnostics = append(diagnostics, choiceDiagnostics...)
	return target, diagnostics, nil
}

// appendHostedHistoryToClaude rewrites the hosted-tool continuation items of a
// request as Claude messages.
//
// Every rejection below is marked as a client error for the same reason as the
// Responses counterpart: the history entries are built from the client's own
// body, so a member this function cannot decode is the client's bytes.
func appendHostedHistoryToClaude(target *dto.ClaudeRequest, set Set) ([]types.ConversionDiagnostic, error) {
	if len(set.History) == 0 {
		return nil, nil
	}
	blocksBySourceIndex := make(map[int][]any)
	mixedBySourceIndex := make(map[int]bool)
	var diagnostics []types.ConversionDiagnostic
	for index, history := range set.History {
		if history.MessageHasRegular {
			mixedBySourceIndex[history.MessageIndex] = true
		}
		var blocks []any
		if set.Source == types.RelayFormatClaude && len(history.Raw) > 0 {
			var block any
			if err := kitutil.Unmarshal(history.Raw, &block); err != nil {
				return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d]: %w", index, err))
			}
			blocksBySourceIndex[history.MessageIndex] = append(blocksBySourceIndex[history.MessageIndex], block)
			continue
		}
		if set.Source == types.RelayFormatOpenAIResponses && history.Kind == KindWebSearch {
			diagnostics = append(diagnostics, semanticLoss(
				fmt.Sprintf("hosted_history[%d]", index),
				"web_search_continuation_unrepresentable",
				"Responses web-search history cannot reconstruct Claude's encrypted web_search_tool_result continuation state",
			))
			continue
		}
		if history.Kind == KindMCP {
			if history.Name == "" || history.ServerName == "" {
				diagnostics = append(diagnostics, semanticLoss(
					fmt.Sprintf("hosted_history[%d]", index),
					"mcp_identity_missing",
					"Responses MCP history requires both name and server_label for Claude mapping",
				))
				continue
			}
			id := history.ID
			if id == "" {
				id = history.CallID
			}
			if id == "" {
				diagnostics = append(diagnostics, semanticLoss(
					fmt.Sprintf("hosted_history[%d].id", index),
					"hosted_tool_id_missing",
					"Responses MCP history has no id for pairing the call with its result",
				))
				continue
			}
			if history.Status != "" && history.Status != "in_progress" && history.Status != "completed" && history.Status != "failed" {
				diagnostics = append(diagnostics, semanticLoss(
					fmt.Sprintf("hosted_history[%d].status", index),
					"hosted_tool_status_unrepresentable",
					fmt.Sprintf("Claude cannot preserve Responses MCP status %q", history.Status),
				))
			}
			mcpResult := history.Results
			mcpFailed := history.Status == "failed"
			if len(history.Raw) > 0 {
				var rawFields struct {
					ApprovalRequestID string          `json:"approval_request_id"`
					Output            json.RawMessage `json:"output"`
					Error             json.RawMessage `json:"error"`
				}
				if err := kitutil.Unmarshal(history.Raw, &rawFields); err != nil {
					return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d]: %w", index, err))
				}
				if strings.TrimSpace(rawFields.ApprovalRequestID) != "" {
					diagnostics = append(diagnostics, semanticLoss(
						fmt.Sprintf("hosted_history[%d].approval_request_id", index),
						"mcp_approval_state_unrepresentable",
						"Claude MCP history cannot preserve a Responses approval_request_id",
					))
				}
				if rawJSONPresent(rawFields.Output) && rawJSONPresent(rawFields.Error) {
					diagnostics = append(diagnostics, semanticLoss(
						fmt.Sprintf("hosted_history[%d]", index),
						"mcp_result_ambiguous",
						"Responses MCP history contains both output and error",
					))
				}
				if rawJSONPresent(rawFields.Error) {
					mcpResult = rawFields.Error
					mcpFailed = true
				} else if rawJSONPresent(rawFields.Output) {
					mcpResult = rawFields.Output
				}
			}
			input, inputErr := claudeMCPInputFromResponses(history.Action)
			if inputErr != nil {
				diagnostics = append(diagnostics, semanticLoss(
					fmt.Sprintf("hosted_history[%d].arguments", index),
					"mcp_arguments_unrepresentable",
					inputErr.Error(),
				))
				continue
			}
			call := map[string]any{
				"type":        "mcp_tool_use",
				"id":          id,
				"name":        history.Name,
				"server_name": history.ServerName,
				"input":       input,
			}
			if len(history.Caller) > 0 {
				var caller any
				if err := kitutil.Unmarshal(history.Caller, &caller); err != nil {
					return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].caller: %w", index, err))
				}
				call["caller"] = caller
			}
			blocks = append(blocks, call)
			if rawJSONPresent(mcpResult) {
				content, resultErr := claudeMCPContentFromResponsesString(mcpResult)
				if resultErr != nil {
					diagnostics = append(diagnostics, semanticLoss(
						fmt.Sprintf("hosted_history[%d].output", index),
						"mcp_result_unrepresentable",
						resultErr.Error(),
					))
					continue
				}
				result := map[string]any{"type": "mcp_tool_result", "tool_use_id": id, "content": content}
				if mcpFailed {
					result["is_error"] = true
				}
				blocks = append(blocks, result)
			} else if history.Status == "completed" || mcpFailed {
				diagnostics = append(diagnostics, semanticLoss(
					fmt.Sprintf("hosted_history[%d]", index),
					"mcp_result_missing",
					fmt.Sprintf("Responses MCP history has status %q but no output or error", history.Status),
				))
			}
			blocksBySourceIndex[history.MessageIndex] = append(blocksBySourceIndex[history.MessageIndex], blocks...)
			continue
		}
		name := claudeNameFromHostedKind(history.Kind)
		if name == "" {
			diagnostics = append(diagnostics, semanticLoss(
				fmt.Sprintf("hosted_history[%d]", index),
				"hosted_tool_history_unsupported",
				fmt.Sprintf("%s cannot preserve hosted-tool continuation item %q", types.RelayFormatClaude, history.NativeType),
			))
			continue
		}
		id := history.ID
		if id == "" {
			id = history.CallID
		}
		var input any = map[string]any{}
		if history.Kind == KindWebSearch {
			webInput, inputErr := claudeWebSearchInputFromResponses(history.Action)
			if inputErr != nil {
				diagnostics = append(diagnostics, semanticLoss(
					fmt.Sprintf("hosted_history[%d].action", index),
					"web_search_action_unrepresentable",
					inputErr.Error(),
				))
				continue
			}
			input = webInput
		} else if len(history.Action) > 0 {
			if err := kitutil.Unmarshal(history.Action, &input); err != nil {
				return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].action: %w", index, err))
			}
		}
		call := map[string]any{
			"type":  "server_tool_use",
			"id":    id,
			"name":  name,
			"input": input,
		}
		if len(history.Caller) > 0 {
			var caller any
			if err := kitutil.Unmarshal(history.Caller, &caller); err != nil {
				return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].caller: %w", index, err))
			}
			call["caller"] = caller
		}
		blocks = append(blocks, call)
		if len(history.Results) > 0 && !(set.Source == types.RelayFormatOpenAIResponses && history.Kind == KindWebSearch) {
			var content any
			if err := kitutil.Unmarshal(history.Results, &content); err != nil {
				return nil, reasoning.AsClientError(fmt.Errorf("hosted_history[%d].results: %w", index, err))
			}
			blocks = append(blocks, map[string]any{
				"type":        claudeResultTypeFromHostedKind(history.Kind),
				"tool_use_id": id,
				"content":     content,
			})
		} else if len(history.Results) > 0 && history.Kind == KindWebSearch {
			diagnostics = append(diagnostics, presentationLoss(
				fmt.Sprintf("hosted_history[%d].results", index),
				"web_search_result_omitted",
				"Responses web-search source metadata cannot reconstruct Claude's encrypted web_search_tool_result",
			))
		}
		blocksBySourceIndex[history.MessageIndex] = append(blocksBySourceIndex[history.MessageIndex], blocks...)
	}
	if len(blocksBySourceIndex) == 0 {
		if len(diagnostics) > 0 {
			return diagnostics, nil
		}
		return unsupportedHostedHistoryDiagnostics(types.RelayFormatClaude, set.History), nil
	}
	messages := make([]dto.ClaudeMessage, 0, len(target.Messages)+len(blocksBySourceIndex))
	messageIndex := 0
	maxSourceIndex := 0
	for _, history := range set.History {
		if history.MessageIndex > maxSourceIndex {
			maxSourceIndex = history.MessageIndex
		}
	}
	for sourceIndex := 0; sourceIndex <= maxSourceIndex || messageIndex < len(target.Messages); sourceIndex++ {
		if blocks := blocksBySourceIndex[sourceIndex]; len(blocks) > 0 {
			role := "assistant"
			for _, history := range set.History {
				if history.MessageIndex == sourceIndex && history.Role != "" {
					role = history.Role
					break
				}
			}
			if !mixedBySourceIndex[sourceIndex] {
				messages = append(messages, dto.ClaudeMessage{Role: role, Content: blocks})
				continue
			}
			messages = append(messages, dto.ClaudeMessage{Role: role, Content: blocks})
			if messageIndex < len(target.Messages) {
				messages = append(messages, target.Messages[messageIndex])
				messageIndex++
			}
			diagnostics = append(diagnostics, semanticLoss(
				fmt.Sprintf("hosted_history[%d]", sourceIndex),
				"hosted_tool_order_unrepresentable",
				"hosted and ordinary content cannot be merged after the intermediate converter coalesced source blocks",
			))
			continue
		}
		if messageIndex < len(target.Messages) {
			messages = append(messages, target.Messages[messageIndex])
			messageIndex++
		}
	}
	target.Messages = messages
	diagnostics = append(diagnostics, presentationLoss(
		"messages",
		"hosted_tool_history_approximated",
		"hosted-tool continuation state is preserved, but provider-specific item fields may differ",
	))
	return diagnostics, nil
}

func claudeWebSearchDiagnostics(index int, search *WebSearch) []types.ConversionDiagnostic {
	if search == nil {
		return nil
	}
	path := fmt.Sprintf("tools[%d]", index)
	var diagnostics []types.ConversionDiagnostic
	if search.SearchContextSize != "" {
		diagnostics = append(diagnostics, presentationLoss(path+".search_context_size", "unsupported_search_context_size", "Claude has no equivalent for OpenAI search_context_size; max_uses is deliberately not inferred"))
	}
	if search.ExternalWebAccess != nil {
		diagnostics = append(diagnostics, semanticLoss(path+".external_web_access", "unsupported_search_controls", "Claude cannot preserve OpenAI external-web access constraints"))
	}
	if len(search.ReturnTokenBudget) > 0 {
		diagnostics = append(diagnostics, presentationLoss(path+".return_token_budget", "unsupported_search_tuning", "Claude cannot preserve OpenAI return-token tuning"))
	}
	return diagnostics
}

func encodeClaudeChoice(choice *Choice, parallelAllowed *bool, source types.RelayFormat) (any, []types.ConversionDiagnostic) {
	if choice == nil && parallelAllowed == nil {
		return nil, nil
	}
	if source == types.RelayFormatClaude && choice != nil && len(choice.Raw) > 0 {
		var value any
		if err := kitutil.Unmarshal(choice.Raw, &value); err != nil {
			return nil, []types.ConversionDiagnostic{semanticLoss("tool_choice", "invalid_native_tool_choice", "Claude tool_choice could not be restored from its native payload")}
		}
		return value, nil
	}
	value := map[string]any{}
	if choice != nil {
		switch choice.Mode {
		case ChoiceAuto:
			value["type"] = "auto"
		case ChoiceNone:
			value["type"] = "none"
		case ChoiceRequired:
			value["type"] = "any"
		case ChoiceNamed:
			if choice.Kind != KindFunction && choice.Kind != KindWebSearch {
				return nil, []types.ConversionDiagnostic{semanticLoss("tool_choice", "unsupported_tool_choice", "Claude has no verified hosted tool-choice mapping")}
			}
			value["type"] = "tool"
			value["name"] = choice.Name
		case ChoiceOpaque:
			return nil, []types.ConversionDiagnostic{semanticLoss("tool_choice", "unsupported_tool_choice", "Claude cannot represent the source complex tool-choice policy")}
		}
	}
	if value["type"] == nil && parallelAllowed != nil {
		value["type"] = "auto"
	}
	if parallelAllowed != nil && value["type"] != "none" {
		value["disable_parallel_tool_use"] = !*parallelAllowed
	} else if choice != nil && choice.DisableParallelToolUse != nil && value["type"] != "none" {
		value["disable_parallel_tool_use"] = *choice.DisableParallelToolUse
	}
	return value, nil
}
