package oairesponses

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/sanitize"
	sharedclaude "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/claude"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func convertOpenAIResponsesRequestToClaudeMessages(c context.Context, info convmeta.Meta, request any) (any, error) {
	responsesRequest, err := OpenAIResponsesRequestFromAny(request)
	if err != nil {
		return nil, err
	}
	return OpenAIResponsesRequestToClaudeMessages(c, info, responsesRequest)
}

func OpenAIResponsesRequestToClaudeMessages(c context.Context, info convmeta.Meta, req *dto.OpenAIResponsesRequest) (*dto.ClaudeRequest, error) {
	return FromInputToClaude(c, info, Input{DTO: req})
}

func FromInputToClaude(c context.Context, info convmeta.Meta, input Input) (*dto.ClaudeRequest, error) {
	req := input.DTO
	if req == nil {
		return nil, fmt.Errorf("request is nil")
	}
	if req.Model == "" {
		return nil, fmt.Errorf("model is required")
	}
	if err := ValidateRequestChatUnsupportedFields(req); err != nil {
		return nil, err
	}

	claudeRequest := &dto.ClaudeRequest{
		Model:       req.Model,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		Stream:      req.Stream,
	}
	// An explicit zero is forwarded as zero: Anthropic documents max_tokens
	// minimum 0 for cache pre-warm, so 0 is a request the client can mean.
	if req.MaxOutputTokens != nil {
		claudeRequest.MaxTokens = kitutil.GetPointer(*req.MaxOutputTokens)
	}
	functions, err := RequestFunctionDeclarations(req.Tools)
	if err != nil {
		return nil, err
	}
	if len(functions) > 0 {
		claudeRequest.Tools = responsesFunctionDeclarationsToClaudeTools(functions)
	}

	toolChoice, err := RequestToolChoiceToChat(req.ToolChoice)
	if err != nil {
		return nil, err
	}
	if toolChoice != nil || RawJSONPresent(req.ParallelToolCalls) {
		claudeRequest.ToolChoice = sharedclaude.MapOpenAIToolChoice(toolChoice, ParallelToolCalls(req.ParallelToolCalls))
	}
	sourceReasoning, diagnostics, err := reasoning.FromOpenAIResponses(req)
	if err != nil {
		return nil, reasoning.AsClientError(err)
	}
	convdiag.Add(c, diagnostics...)
	if err := sharedclaude.ApplyReasoning(c, claudeRequest, info, sourceReasoning, true); err != nil {
		return nil, reasoning.AsClientError(err)
	}
	if claudeRequest.MaxTokens == nil {
		if defaultMaxTokens, configured := convmeta.OptionsOf(info).Claude.DefaultMaxTokensFor(claudeRequest.Model); configured {
			value := uint(defaultMaxTokens)
			claudeRequest.MaxTokens = &value
		}
	}

	systemMessages := make([]dto.ClaudeMediaMessage, 0)
	if RawJSONPresent(req.Instructions) {
		instructions, err := JSONString(req.Instructions)
		if err != nil {
			return nil, reasoning.AsClientError(fmt.Errorf("invalid instructions: %w", err))
		}
		if strings.TrimSpace(instructions) != "" {
			systemMessages = append(systemMessages, dto.ClaudeMediaMessage{
				Type: "text",
				Text: kitutil.GetPointer(instructions),
			})
		}
	}

	inputItems, err := input.messages()
	if err != nil {
		return nil, err
	}
	for _, item := range inputItems {
		itemType := strings.TrimSpace(kitutil.Interface2String(item["type"]))
		switch itemType {
		case responsesInputTypeReasoning:
			appendClaudeReasoningItem(c, claudeRequest, item)
		case responsesInputTypeItemReference:
			convdiag.Add(c, types.ConversionDiagnostic{
				Code:     "item_reference_skipped",
				Path:     "input",
				Message:  fmt.Sprintf("item_reference %q names an item the upstream does not hold; it was skipped", kitutil.Interface2String(item["id"])),
				Severity: types.ConversionDiagnosticWarning,
			})
		case ResponsesInputTypeFunctionCall:
			if responsesCallName(item) == "" {
				return nil, reasoning.AsClientError(fmt.Errorf("function_call item is missing name"))
			}
			claudeRequest.Messages = appendClaudeToolUse(claudeRequest.Messages, responsesFunctionCallItemToClaudeToolUse(item))
		case ResponsesInputTypeCustomToolCall:
			name := responsesCallName(item)
			if name == "" {
				return nil, reasoning.AsClientError(fmt.Errorf("custom_tool_call item is missing name"))
			}
			// The custom tool is declared as a function taking one string
			// argument, so its raw input is replayed in that shape.
			claudeRequest.Messages = appendClaudeToolUse(claudeRequest.Messages, dto.ClaudeMediaMessage{
				Type:  "tool_use",
				Id:    CallID(item),
				Name:  name,
				Input: map[string]any{convmeta.CustomToolInputArgument: responsesArgumentsString(item["input"])},
			})
		case ResponsesInputTypeFunctionCallOutput, ResponsesInputTypeCustomToolOutput:
			claudeRequest.Messages = appendClaudeToolResult(claudeRequest.Messages, dto.ClaudeMediaMessage{
				Type:      "tool_result",
				ToolUseId: CallID(item),
				Content:   responsesToolOutputToClaude(c, item["output"]),
			})
		default:
			sourceRole := strings.TrimSpace(kitutil.Interface2String(item["role"]))
			role := responsesClaudeRole(sourceRole)
			parts, err := responsesInputContentToClaudeMediaMessages(c, item["content"])
			if err != nil {
				return nil, err
			}
			if sourceRole == "" && len(parts) == 0 {
				continue
			}
			if role == "system" {
				for _, part := range parts {
					if part.Type == "text" {
						systemMessages = append(systemMessages, part)
					}
				}
				continue
			}
			if len(parts) == 0 {
				parts = []dto.ClaudeMediaMessage{
					{
						Type: "text",
						Text: kitutil.GetPointer("..."),
					},
				}
			}
			claudeRequest.Messages = append(claudeRequest.Messages, dto.ClaudeMessage{
				Role:    role,
				Content: parts,
			})
		}
	}
	claudeRequest.Messages = omitTrailingAssistantText(c, claudeRequest.Messages,
		func(message dto.ClaudeMessage) bool { return message.Role == "user" },
		func(message dto.ClaudeMessage) bool {
			return message.Role == "assistant" && !slices.ContainsFunc(claudeMessageContentParts(message.Content), func(part dto.ClaudeMediaMessage) bool { return part.Type == "tool_use" })
		})

	if len(systemMessages) > 0 {
		claudeRequest.System = systemMessages
	}
	if len(claudeRequest.Messages) > 0 || len(systemMessages) > 0 {
		claudeRequest.Messages = ensureClaudeMessagesStartWithUser(claudeRequest.Messages)
	}
	if err := internal.ApplyConvertedContextManagement(c, claudeRequest); err != nil {
		return nil, err
	}
	sanitized, err := sanitize.ClaudeMessages(c, claudeRequest.Messages)
	if err != nil {
		return nil, err
	}
	claudeRequest.Messages = sanitized
	// Checked last so every injection path has had its chance to satisfy the
	// required field.
	if claudeRequest.MaxTokens == nil {
		return nil, sharedclaude.ErrMissingMaxTokens
	}
	return claudeRequest, nil
}

func responsesFunctionDeclarationsToClaudeTools(functions []dto.FunctionRequest) []any {
	tools := make([]any, 0, len(functions))
	for _, function := range functions {
		inputSchema, _, _ := sharedclaude.FunctionParametersToInputSchema(function.Parameters)
		tools = append(tools, &dto.Tool{
			Name:        function.Name,
			Description: function.Description,
			InputSchema: inputSchema,
		})
	}
	return tools
}

func responsesInputContentToClaudeMediaMessages(c context.Context, content any) ([]dto.ClaudeMediaMessage, error) {
	contentParts, err := ContentParts(content)
	if err != nil {
		return nil, err
	}

	parts := make([]dto.ClaudeMediaMessage, 0, len(contentParts))
	for _, contentPart := range contentParts {
		partType := strings.TrimSpace(kitutil.Interface2String(contentPart["type"]))
		switch partType {
		case "input_text", "output_text", "text":
			text := kitutil.Interface2String(contentPart["text"])
			if text != "" {
				parts = append(parts, dto.ClaudeMediaMessage{
					Type: "text",
					Text: kitutil.GetPointer(text),
				})
			}
		case "input_image", "input_file", "input_audio", "input_video":
			source := ContentPartToFileSource(contentPart)
			if source == nil {
				continue
			}
			// Claude content blocks carry images, PDF documents, and text
			// documents; audio and video have no Claude block.
			reason := fmt.Sprintf("Claude Messages cannot carry %s content", partType)
			var block dto.ClaudeMediaMessage
			if partType == "input_image" || partType == "input_file" {
				base64Data, mimeType, err := relaymedia.ResolveBase64Data(c, source, "formatting Responses input for Claude")
				if err != nil {
					return nil, responsesMediaReadError(source, fmt.Errorf("get file data failed: %w", err))
				}
				block, reason = sharedclaude.MediaBlock(base64Data, mimeType, partType == "input_image")
			}
			if reason != "" {
				convdiag.Add(c, types.ConversionDiagnostic{
					Code:     "unsupported_media_type",
					Path:     "input.content",
					Message:  reason + "; the part was omitted",
					Severity: types.ConversionDiagnosticError,
				})
				continue
			}
			parts = append(parts, block)
		}
	}
	return parts, nil
}

const (
	responsesInputTypeReasoning     = "reasoning"
	responsesInputTypeItemReference = "item_reference"
)

// appendClaudeReasoningItem decides what a replayed Responses reasoning item
// does on the way to a Claude upstream.
//
// Nothing from the item is written as a thinking block. A Claude thinking
// block is signed state: Anthropic verifies the signature against the
// conversation, and a block this gateway builds from a Responses summary has
// none, so a native upstream rejects the turn with 400. The summary is
// therefore reported as unsent, and an encrypted payload waits for the carry
// sidecar that seals it into a block the next hop can read. An item holding
// neither is skipped instead of becoming an empty user turn.
func appendClaudeReasoningItem(c context.Context, _ *dto.ClaudeRequest, item map[string]any) {
	if encrypted := strings.TrimSpace(kitutil.Interface2String(item["encrypted_content"])); encrypted != "" {
		convdiag.Add(c, types.ConversionDiagnostic{
			Code:     "continuation_state_unsent",
			Path:     "input",
			Message:  "encrypted reasoning content has no Claude field; the upstream continues from its own state",
			Severity: types.ConversionDiagnosticWarning,
		})
		return
	}
	if summary := responsesReasoningSummaryText(item["summary"]); summary != "" {
		convdiag.Add(c, types.ConversionDiagnostic{
			Code:     "reasoning_summary_unsent",
			Path:     "input",
			Message:  "a reasoning summary cannot become a Claude thinking block without the signature the upstream issued; it was omitted",
			Severity: types.ConversionDiagnosticWarning,
		})
		return
	}
	convdiag.Add(c, types.ConversionDiagnostic{
		Code:     "reasoning_item_skipped",
		Path:     "input",
		Message:  "a reasoning item carried neither encrypted content nor summary text; it was skipped",
		Severity: types.ConversionDiagnosticWarning,
	})
}

// responsesReasoningSummaryText joins the summary parts of a reasoning item.
// It accepts both a summary part array and the raw text a provider may write.
func responsesReasoningSummaryText(value any) string {
	switch summary := value.(type) {
	case nil:
		return ""
	case string:
		return summary
	case []any:
		texts := make([]string, 0, len(summary))
		for _, part := range summary {
			switch typed := part.(type) {
			case string:
				texts = append(texts, typed)
			case map[string]any:
				if text := kitutil.Interface2String(typed["text"]); text != "" {
					texts = append(texts, text)
				}
			}
		}
		return strings.Join(texts, "\n")
	case []dto.ResponsesReasoningSummaryPart:
		texts := make([]string, 0, len(summary))
		for _, part := range summary {
			if part.Text != "" {
				texts = append(texts, part.Text)
			}
		}
		return strings.Join(texts, "\n")
	default:
		return ""
	}
}

func responsesFunctionCallItemToClaudeToolUse(item map[string]any) dto.ClaudeMediaMessage {
	return dto.ClaudeMediaMessage{
		Type:  "tool_use",
		Id:    CallID(item),
		Name:  responsesCallName(item),
		Input: ObjectValue(item["arguments"], "arguments"),
	}
}

// responsesToolOutputToClaude maps a function_call_output payload onto Claude
// tool_result content. A Responses content-part array becomes the text, image,
// and document blocks tool_result accepts; stringifying it instead would hand
// base64 media to the upstream text tokenizer. An array holding any other part
// type, or media that cannot be resolved, keeps the stringified form, and other
// payload shapes pass through unchanged.
func responsesToolOutputToClaude(c context.Context, value any) any {
	rawParts, ok := value.([]any)
	if !ok || len(rawParts) == 0 {
		if value == nil {
			return ""
		}
		return value
	}
	labels := make([]string, 0, len(rawParts))
	for _, rawPart := range rawParts {
		part, isMap := rawPart.(map[string]any)
		if !isMap {
			return responseToolOutputToChatContent(value)
		}
		switch partType := strings.TrimSpace(kitutil.Interface2String(part["type"])); partType {
		case "input_text", "output_text", "text":
		case "input_image", "input_file", "input_audio", "input_video":
			if label := "[" + strings.TrimPrefix(partType, "input_") + "]"; !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
		default:
			return responseToolOutputToChatContent(value)
		}
	}
	blocks, err := responsesInputContentToClaudeMediaMessages(c, rawParts)
	if err != nil {
		return responseToolOutputToChatContent(value)
	}
	if len(blocks) == 0 {
		// Every media part was omitted with a diagnostic; name what was there
		// instead of sending the payload as text.
		return strings.Join(labels, " ")
	}
	return blocks
}

func appendClaudeToolUse(messages []dto.ClaudeMessage, toolUse dto.ClaudeMediaMessage) []dto.ClaudeMessage {
	if len(messages) > 0 && messages[len(messages)-1].Role == "assistant" {
		last := messages[len(messages)-1]
		parts := claudeMessageContentParts(last.Content)
		parts = append(parts, toolUse)
		last.Content = parts
		messages[len(messages)-1] = last
		return messages
	}
	return append(messages, dto.ClaudeMessage{
		Role:    "assistant",
		Content: []dto.ClaudeMediaMessage{toolUse},
	})
}

func appendClaudeToolResult(messages []dto.ClaudeMessage, toolResult dto.ClaudeMediaMessage) []dto.ClaudeMessage {
	if len(messages) > 0 && messages[len(messages)-1].Role == "user" {
		last := messages[len(messages)-1]
		parts := claudeMessageContentParts(last.Content)
		parts = append(parts, toolResult)
		last.Content = parts
		messages[len(messages)-1] = last
		return messages
	}
	return append(messages, dto.ClaudeMessage{
		Role:    "user",
		Content: []dto.ClaudeMediaMessage{toolResult},
	})
}

func claudeMessageContentParts(content any) []dto.ClaudeMediaMessage {
	switch typed := content.(type) {
	case []dto.ClaudeMediaMessage:
		return typed
	case string:
		if typed == "" {
			return nil
		}
		return []dto.ClaudeMediaMessage{
			{
				Type: "text",
				Text: kitutil.GetPointer(typed),
			},
		}
	default:
		parts, _ := kitutil.Any2Type[[]dto.ClaudeMediaMessage](content)
		return parts
	}
}

func responsesClaudeRole(role string) string {
	switch role {
	case "assistant":
		return "assistant"
	case "system", "developer":
		return "system"
	default:
		return "user"
	}
}

func ensureClaudeMessagesStartWithUser(messages []dto.ClaudeMessage) []dto.ClaudeMessage {
	if len(messages) > 0 && messages[0].Role == "user" {
		return messages
	}
	return append([]dto.ClaudeMessage{
		{
			Role: "user",
			Content: []dto.ClaudeMediaMessage{
				{
					Type: "text",
					Text: kitutil.GetPointer("..."),
				},
			},
		},
	}, messages...)
}
