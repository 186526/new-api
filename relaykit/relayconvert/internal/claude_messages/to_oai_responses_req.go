package claudemessages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func ClaudeMessagesRequestToOpenAIResponses(ctx context.Context, claudeRequest dto.ClaudeRequest, info convmeta.Meta) (*dto.OpenAIResponsesRequest, error) {
	if strings.TrimSpace(claudeRequest.Model) == "" {
		// The host writes the upstream model name into the request before this
		// converter runs, so a release build never reaches this: the check is
		// for a direct caller, which is still reading the client's own field.
		return nil, reasoning.AsClientError(errors.New("model is required"))
	}

	input, err := claudeMessagesToResponsesInput(ctx, claudeRequest.Messages)
	if err != nil {
		return nil, err
	}
	instructions, err := claudeSystemToResponsesInstructions(&claudeRequest)
	if err != nil {
		return nil, err
	}
	tools, err := claudeToolsToResponsesTools(claudeRequest.Tools)
	if err != nil {
		return nil, err
	}
	toolChoice, parallelToolCalls, err := claudeToolChoiceToResponses(claudeRequest.ToolChoice)
	if err != nil {
		return nil, err
	}

	// Claude context_management is an object containing protocol-specific edit
	// strategies. Responses expects an array of compaction entries, so copying
	// the raw Claude value would produce an invalid upstream request.
	responsesRequest := &dto.OpenAIResponsesRequest{
		Model:             claudeRequest.Model,
		PromptCacheKey:    claudePromptCacheKeyRaw(claudeRequest.Metadata),
		Input:             input,
		Instructions:      instructions,
		Metadata:          append(json.RawMessage(nil), claudeRequest.Metadata...),
		ServiceTier:       claudeRequest.ServiceTier,
		Stream:            claudeRequest.Stream,
		Temperature:       claudeRequest.Temperature,
		Tools:             tools,
		ToolChoice:        toolChoice,
		ParallelToolCalls: parallelToolCalls,
		TopP:              claudeRequest.TopP,
		Text:              claudeOutputFormatToResponsesText(ctx, claudeRequest.OutputFormat),
	}
	if info != nil && !convmeta.OptionsOf(info).OpenRouterDialect {
		// Keep the outgoing -thinking suffix so a cascaded downstream new-api
		// can recover reasoning intent from the model name. This is an
		// emission-side policy, not converter-side suffix parsing.
		thinkingSuffix := "-thinking"
		if strings.HasSuffix(info.GetOriginModelName(), thinkingSuffix) && !strings.HasSuffix(responsesRequest.Model, thinkingSuffix) {
			responsesRequest.Model += thinkingSuffix
		}
	}
	if claudeRequest.MaxTokens != nil {
		maxOutputTokens := *claudeRequest.MaxTokens
		responsesRequest.MaxOutputTokens = &maxOutputTokens
	} else if claudeRequest.MaxTokensToSample != nil {
		maxOutputTokens := *claudeRequest.MaxTokensToSample
		responsesRequest.MaxOutputTokens = &maxOutputTokens
	}

	reasoningIntent, effectiveEffort, err := claudeRequestReasoningIntent(ctx, &claudeRequest, info)
	if err != nil {
		return nil, reasoning.AsClientError(err)
	}
	if err := reasoning.ApplyToOpenAIResponses(responsesRequest, reasoningIntent); err != nil {
		return nil, reasoning.AsClientError(err)
	}
	if info != nil && effectiveEffort != "" {
		info.SetReasoningEffort(string(effectiveEffort))
	}

	return responsesRequest, nil
}

func claudeRequestReasoningIntent(ctx context.Context, claudeRequest *dto.ClaudeRequest, info convmeta.Meta) (reasoning.Intent, reasoning.Effort, error) {
	reasoningIntent, diagnostics, err := reasoning.FromClaude(claudeRequest)
	if err != nil {
		return reasoning.Intent{}, "", err
	}
	convdiag.Add(ctx, diagnostics...)
	sourceModel := claudeRequest.Model
	if info != nil && info.GetOriginModelName() != "" {
		sourceModel = info.GetOriginModelName()
	}
	if suffix := reasoning.IntentFromState(convmeta.ReasoningStateOf(info)); !suffix.IsEmpty() {
		reasoningIntent, diagnostics, err = reasoning.MergeExplicitAndSuffix(reasoningIntent, suffix, sourceModel)
		if err != nil {
			return reasoning.Intent{}, "", err
		}
		convdiag.Add(ctx, diagnostics...)
	}
	reasoningIntent = reasoning.ResolveClaudeDefault(sourceModel, reasoningIntent)
	return reasoningIntent, reasoning.EffectiveEffort(reasoningIntent), nil
}

func claudeSystemToResponsesInstructions(request *dto.ClaudeRequest) (json.RawMessage, error) {
	if request == nil || request.System == nil {
		return nil, nil
	}
	if request.IsStringSystem() {
		return kitutil.Marshal(request.GetStringSystem())
	}

	var instructions strings.Builder
	systemBlocks, err := kitutil.Any2Type[[]dto.ClaudeMediaMessage](request.System)
	if err != nil {
		// The system member is the client's own, and no toolconv decoder reads
		// it, so this is the only rejection of it on the way to a Responses
		// channel: unmarked, a malformed system answered 500.
		return nil, reasoning.AsClientError(fmt.Errorf("invalid Claude system content: %w", err))
	}
	for _, block := range systemBlocks {
		if block.Type == "text" || block.Type == "input_text" || block.Type == "" {
			instructions.WriteString(block.GetText())
		}
	}
	if instructions.Len() == 0 {
		return nil, nil
	}
	return kitutil.Marshal(instructions.String())
}

func claudeMessagesToResponsesInput(ctx context.Context, messages []dto.ClaudeMessage) (json.RawMessage, error) {
	input := make([]map[string]any, 0, len(messages))
	for messageIndex := range messages {
		message := messages[messageIndex]
		role := strings.TrimSpace(message.Role)
		if role == "" {
			continue
		}
		if message.IsStringContent() {
			input = append(input, map[string]any{
				"role":    role,
				"content": message.GetStringContent(),
			})
			continue
		}

		blocks, err := message.ParseContent()
		if err != nil {
			// toolconv's Claude decoder reads the same member first, but only
			// as arbitrary JSON objects; a block it accepts and this typed
			// decode refuses (a text that is not a string, for one) reaches
			// here, and it is still the client's bytes.
			return nil, reasoning.AsClientError(fmt.Errorf("messages[%d].content: %w", messageIndex, err))
		}
		contentParts := make([]map[string]any, 0, len(blocks))
		flushContent := func() {
			if len(contentParts) == 0 {
				return
			}
			input = append(input, map[string]any{
				"role":    role,
				"content": contentParts,
			})
			contentParts = nil
		}

		for blockIndex := range blocks {
			block := blocks[blockIndex]
			switch block.Type {
			case "text", "input_text":
				partType := "input_text"
				if role == "assistant" {
					partType = "output_text"
				}
				contentParts = append(contentParts, map[string]any{
					"type": partType,
					"text": block.GetText(),
				})
			case "image":
				url := claudeSourceURL(block.Source)
				if url == "" {
					convdiag.Add(ctx, unsupportedMediaDiagnostic(
						fmt.Sprintf("messages[%d].content[%d].source", messageIndex, blockIndex),
						"OpenAI Responses cannot reference a Claude image with source type %q; the image was omitted",
						claudeSourceType(block.Source),
					))
					continue
				}
				contentParts = append(contentParts, map[string]any{
					"type":      "input_image",
					"image_url": url,
					"detail":    relaymedia.DefaultResponsesImageDetail,
				})
			case "document":
				if block.Source != nil && block.Source.Type == "text" {
					// A plain-text document is text, not a file: Responses has no
					// input_file form for it, and an input_text part keeps the content.
					contentParts = append(contentParts, map[string]any{
						"type": "input_text",
						"text": kitutil.Interface2String(block.Source.Data),
					})
					continue
				}
				inputFile, reason := claudeSourceToResponsesInputFile(block.Source)
				if inputFile == nil {
					convdiag.Add(ctx, unsupportedMediaDiagnostic(
						fmt.Sprintf("messages[%d].content[%d].source", messageIndex, blockIndex),
						"OpenAI Responses cannot carry this Claude document: %s; the document was omitted",
						reason,
					))
					continue
				}
				contentParts = append(contentParts, inputFile)
			case "tool_use":
				flushContent()
				arguments, err := kitutil.Marshal(block.Input)
				if err != nil {
					// The input is JSON the client sent and this converter
					// re-encodes, so it can only fail on a value JSON cannot
					// carry. Marked for symmetry with the members below: an
					// unmarked rejection here would answer 500.
					return nil, reasoning.AsClientError(fmt.Errorf("messages[%d].content[%d].input: %w", messageIndex, blockIndex, err))
				}
				if block.Input == nil {
					arguments = []byte("{}")
				}
				input = append(input, map[string]any{
					"type":      "function_call",
					"call_id":   block.Id,
					"name":      block.Name,
					"arguments": string(arguments),
				})
			case "tool_result":
				flushContent()
				output, err := claudeToolResultToResponsesOutput(ctx, block.Content, fmt.Sprintf("messages[%d].content[%d].content", messageIndex, blockIndex))
				if err != nil {
					// claudeToolResultToResponsesOutput reports what it cannot
					// carry as a diagnostic and returns no error today. The
					// marker stays so a future refusal there is the client's,
					// not the channel's.
					return nil, reasoning.AsClientError(fmt.Errorf("messages[%d].content[%d].content: %w", messageIndex, blockIndex, err))
				}
				input = append(input, map[string]any{
					"type":    "function_call_output",
					"call_id": block.ToolUseId,
					"output":  output,
				})
			case "redacted_thinking":
				// Encrypted thinking state is protocol-native continuation data
				// with no Responses input form; report it under the code the
				// response-side inspector uses for the same loss.
				convdiag.Add(ctx, types.ConversionDiagnostic{
					Code:     "continuation_state_lost",
					Path:     fmt.Sprintf("messages[%d].content[%d]", messageIndex, blockIndex),
					Message:  "Claude encrypted thinking state has no OpenAI Responses input representation; the block was omitted",
					Severity: types.ConversionDiagnosticError,
				})
			default:
				// Provider-hosted tool blocks and any future block type have no
				// Responses input form; dropping them silently would lose tool
				// semantics without telling the caller.
				convdiag.Add(ctx, types.ConversionDiagnostic{
					Code:     "unsupported_content_block",
					Path:     fmt.Sprintf("messages[%d].content[%d]", messageIndex, blockIndex),
					Message:  fmt.Sprintf("OpenAI Responses input carries no Claude content block of type %q; the block was omitted", strings.TrimSpace(block.Type)),
					Severity: types.ConversionDiagnosticWarning,
				})
			}
		}
		flushContent()
	}
	return kitutil.Marshal(input)
}

func claudeToolsToResponsesTools(value any) (json.RawMessage, error) {
	if value == nil {
		return nil, nil
	}
	tools, err := kitutil.Any2Type[[]dto.Tool](value)
	if err != nil {
		// The registry clears this member before the converter runs, so on the
		// production path decodeClaudeDefinition rejects a malformed tool
		// first. The marker stays for a direct caller and so both halves of
		// the same member classify identically.
		return nil, reasoning.AsClientError(fmt.Errorf("invalid Claude tools: %w", err))
	}
	converted := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		function := map[string]any{
			"type":        "function",
			"name":        tool.Name,
			"description": tool.Description,
			"parameters":  tool.InputSchema,
		}
		if tool.Strict != nil {
			function["strict"] = *tool.Strict
		}
		converted = append(converted, function)
	}
	return kitutil.Marshal(converted)
}

func claudeToolChoiceToResponses(value any) (json.RawMessage, json.RawMessage, error) {
	if value == nil {
		return nil, nil, nil
	}
	choice, err := kitutil.Any2Type[dto.ClaudeToolChoice](value)
	if err != nil {
		// As with tools above: the registry clears this member and
		// decodeClaudeChoice rejects it first on the production path.
		return nil, nil, reasoning.AsClientError(fmt.Errorf("invalid Claude tool_choice: %w", err))
	}

	var converted any
	switch choice.Type {
	case "", "auto":
		converted = "auto"
	case "any":
		converted = "required"
	case "none":
		converted = "none"
	case "tool":
		converted = map[string]any{"type": "function", "name": choice.Name}
	default:
		// The registry reads an unknown type as an opaque choice and clears the
		// member, so this branch is defensive on the production path; a direct
		// caller reaching it is still reading the client's own type string.
		return nil, nil, reasoning.AsClientError(fmt.Errorf("unsupported Claude tool_choice type %q", choice.Type))
	}
	toolChoice, err := kitutil.Marshal(converted)
	if err != nil {
		return nil, nil, err
	}

	var parallelToolCalls json.RawMessage
	if choice.DisableParallelToolUse && choice.Type != "none" {
		parallelToolCalls, err = kitutil.Marshal(false)
		if err != nil {
			return nil, nil, err
		}
	}
	return toolChoice, parallelToolCalls, nil
}

// claudeToolResultToResponsesOutput maps a Claude tool_result payload onto the
// Responses function_call_output output. Responses accepts only a string or an
// array of input_text/input_image/input_file parts, so every other shape is
// marshalled into a string: forwarding a raw object, number, boolean, or array
// of strings makes the upstream reject the whole request.
func claudeToolResultToResponsesOutput(ctx context.Context, content any, path string) (any, error) {
	if content == nil {
		return "", nil
	}
	if text, ok := content.(string); ok {
		return text, nil
	}
	blocks, err := kitutil.Any2Type[[]dto.ClaudeMediaMessage](content)
	if err != nil {
		return stringifyToolResultContent(content), nil
	}
	parts := make([]map[string]any, 0, len(blocks))
	var omitted []string
	for _, block := range blocks {
		switch block.Type {
		case "text", "input_text":
			parts = append(parts, map[string]any{"type": "input_text", "text": block.GetText()})
		case "image":
			url := claudeSourceURL(block.Source)
			if url == "" {
				omitted = append(omitted, fmt.Sprintf("image with source type %q", claudeSourceType(block.Source)))
				continue
			}
			parts = append(parts, map[string]any{
				"type":      "input_image",
				"image_url": url,
				"detail":    relaymedia.DefaultResponsesImageDetail,
			})
		case "document":
			inputFile, reason := claudeSourceToResponsesInputFile(block.Source)
			if inputFile == nil {
				omitted = append(omitted, reason)
				continue
			}
			parts = append(parts, inputFile)
		default:
			omitted = append(omitted, fmt.Sprintf("content block of type %q", strings.TrimSpace(block.Type)))
		}
	}
	if len(parts) == 0 {
		// Nothing usable survived, so there is no parts array to send. The JSON
		// text keeps every block visible in a shape Responses accepts.
		if len(omitted) > 0 {
			convdiag.Add(ctx, unsupportedMediaDiagnostic(
				path,
				"OpenAI Responses cannot express %s as tool-result parts; the whole result was sent as JSON text",
				strings.Join(omitted, ", "),
			))
		}
		return stringifyToolResultContent(content), nil
	}
	if len(omitted) > 0 {
		// A block the part union cannot express is dropped on its own. Sending
		// the rest as parts keeps every expressible block readable to the model,
		// which a whole-result JSON fallback would bury in escaped text.
		convdiag.Add(ctx, unsupportedMediaDiagnostic(
			path,
			"OpenAI Responses cannot express %s as a tool-result part; the block was omitted",
			strings.Join(omitted, ", "),
		))
	}
	return parts, nil
}

func stringifyToolResultContent(content any) string {
	encoded, err := kitutil.Marshal(content)
	if err != nil {
		return fmt.Sprintf("%v", content)
	}
	return string(encoded)
}

// unsupportedMediaDiagnostic reports media the target protocol cannot carry.
// The path names the dropped source and the details come from the caller.
func unsupportedMediaDiagnostic(path string, format string, args ...any) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{
		Code:     "unsupported_media_source",
		Path:     path,
		Message:  fmt.Sprintf(format, args...),
		Severity: types.ConversionDiagnosticError,
	}
}

func claudeSourceType(source *dto.ClaudeMessageSource) string {
	if source == nil {
		return ""
	}
	return source.Type
}

// claudeSourceURL is the image URL for a Claude image source, or "" when the
// source has no URL-borne form the Responses protocol can carry.
func claudeSourceURL(source *dto.ClaudeMessageSource) string {
	if source == nil {
		return ""
	}
	switch source.Type {
	case "url":
		return strings.TrimSpace(source.Url)
	case "base64":
		data := kitutil.Interface2String(source.Data)
		if data == "" {
			return ""
		}
		if strings.HasPrefix(data, "data:") {
			return data
		}
		return fmt.Sprintf("data:%s;base64,%s", source.MediaType, data)
	case "":
		// A source written without a type is either a URL or inline data;
		// accept both, as the historical reader did.
		if url := strings.TrimSpace(source.Url); url != "" {
			return url
		}
		data := kitutil.Interface2String(source.Data)
		if data == "" {
			return ""
		}
		if strings.HasPrefix(data, "data:") {
			return data
		}
		return fmt.Sprintf("data:%s;base64,%s", source.MediaType, data)
	default:
		// "file" (Files API reference), "text", and unknown source types have
		// no input_image or input_file form.
		return ""
	}
}

// claudeSourceToResponsesInputFile maps a Claude document source onto a
// Responses input_file part. Responses input_file carries PDF bytes; a URL
// source would need a file_url field the relay does not emit, and a Files API
// reference carries an id the relay cannot resolve back to bytes. A text
// document is not a file at all and is handled as an input_text part.
func claudeSourceToResponsesInputFile(source *dto.ClaudeMessageSource) (map[string]any, string) {
	if source == nil {
		return nil, "the document has no source"
	}
	switch source.Type {
	case "text":
		return nil, "a text document is not a file"
	case "base64":
		data := kitutil.Interface2String(source.Data)
		if data == "" {
			return nil, "the base64 document source has no data"
		}
		if source.MediaType != "" && source.MediaType != "application/pdf" {
			return nil, fmt.Sprintf("Responses input_file carries PDF data, not %q", source.MediaType)
		}
		if strings.HasPrefix(data, "data:") {
			return map[string]any{"type": "input_file", "file_data": data}, ""
		}
		return map[string]any{
			"type":      "input_file",
			"file_data": "data:application/pdf;base64," + data,
		}, ""
	default:
		return nil, fmt.Sprintf("a %q document source has no Responses input_file form", source.Type)
	}
}
