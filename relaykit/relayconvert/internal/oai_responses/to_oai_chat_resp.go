package oairesponses

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	sharedopenai "github.com/186526/new-api/relaykit/relayconvert/internal/shared/openai"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

const (
	responsesEventCreated         = "response.created"
	responsesEventCompleted       = "response.completed"
	responsesEventDone            = "response.done"
	responsesEventIncomplete      = "response.incomplete"
	responsesEventFailed          = "response.failed"
	responsesEventError           = "response.error"
	responsesEventOutputTextDelta = "response.output_text.delta"
	// responsesEventRefusalDelta carries the words of a refusal streamed as
	// its own delta. Billing already counts it as output, so dropping it here
	// would charge for text the client never receives.
	responsesEventRefusalDelta              = "response.refusal.delta"
	responsesEventOutputTextAnnotationAdded = "response.output_text.annotation.added"
	responsesEventOutputItemAdded           = "response.output_item.added"
	responsesEventOutputItemDone            = "response.output_item.done"
	responsesEventFunctionArgsDelta         = "response.function_call_arguments.delta"
	responsesEventFunctionArgsDone          = "response.function_call_arguments.done"
	responsesEventCustomToolInputDelta      = "response.custom_tool_call_input.delta"
	responsesEventCustomToolInputDone       = "response.custom_tool_call_input.done"
	responsesEventReasoningSummaryDelta     = "response.reasoning_summary_text.delta"
	responsesEventReasoningSummaryDone      = "response.reasoning_summary_text.done"
	responsesEventReasoningTextDelta        = "response.reasoning_text.delta"
	responsesEventReasoningTextDone         = "response.reasoning_text.done"
	responsesOutputTypeFunctionCall         = "function_call"
	responsesOutputTypeCustomToolCall       = "custom_tool_call"
	responsesOutputTypeMessage              = "message"
	responsesOutputTypeReasoning            = "reasoning"
	responsesIncompleteReasonContentFilter  = "content_filter"
	responsesIncompleteReasonMaxTokens      = "max_output_tokens"
)

func ResponsesFinishReasonFromStatus(resp *dto.OpenAIResponsesResponse) (string, bool) {
	if resp == nil {
		return "", false
	}

	status := resp.StatusString()
	if status != "incomplete" {
		return "", false
	}

	reason := ""
	if resp.IncompleteDetails != nil {
		reason = strings.TrimSpace(resp.IncompleteDetails.Reason)
	}
	if reason == responsesIncompleteReasonContentFilter {
		return "content_filter", true
	}
	return "length", true
}

// responsesFailureMessage is the upstream error message of a failed response.
// Chat's finish_reason is a closed enum that has no "failed" member, so the
// failure is delivered as the assistant text while finish_reason stays "stop".
func responsesFailureMessage(resp *dto.OpenAIResponsesResponse) string {
	if resp == nil || resp.StatusString() != "failed" {
		return ""
	}
	if oaiError := resp.GetOpenAIError(); oaiError != nil {
		if message := strings.TrimSpace(oaiError.Message); message != "" {
			return message
		}
	}
	return ""
}

func ResponsesResponseToChatCompletionsResponse(resp *dto.OpenAIResponsesResponse, id string) (*dto.OpenAITextResponse, *dto.Usage, error) {
	if resp == nil {
		return nil, nil, errors.New("response is nil")
	}

	text := ExtractAssistantTextFromResponses(resp)
	if text == "" {
		// A failed response carries its explanation in `error`, not in output.
		// Chat has no error field on the message, so the message becomes the
		// assistant text rather than an answer with no content at all.
		text = responsesFailureMessage(resp)
	}
	reasoning := ExtractReasoningTextFromResponses(resp)

	usage := UsageFromResponsesUsage(resp.Usage)

	created := int64(resp.CreatedAt)

	var toolCalls []dto.ToolCallResponse
	if len(resp.Output) > 0 {
		for _, out := range resp.Output {
			if !isResponsesToolOutputType(out.Type) {
				continue
			}
			arguments, ok := validToolInput(&out)
			if !ok || resp.FailureType() != "" {
				continue
			}
			name := strings.TrimSpace(out.Name)
			callId := responsesToolCallID(out.CallId, out.ID)
			toolCalls = append(toolCalls, dto.ToolCallResponse{
				ID:   callId,
				Type: "function",
				Function: dto.FunctionResponse{
					Name:      name,
					Arguments: arguments,
				},
			})
		}
	}

	finishReason := "stop"
	if mappedReason, ok := ResponsesFinishReasonFromStatus(resp); ok {
		finishReason = mappedReason
	} else if len(toolCalls) > 0 {
		finishReason = "tool_calls"
	}

	msg := dto.Message{
		Role:    "assistant",
		Content: text,
	}
	if annotations, err := responsesAnnotationsToChat(resp); err != nil {
		return nil, nil, err
	} else if len(annotations) > 0 {
		msg.Annotations = annotations
	}
	if reasoning != "" {
		msg.ReasoningContent = &reasoning
	}
	if len(toolCalls) > 0 {
		msg.SetToolCalls(toolCalls)
	}

	out := &dto.OpenAITextResponse{
		Id:      id,
		Object:  "chat.completion",
		Created: created,
		Model:   resp.Model,
		Choices: []dto.OpenAITextResponseChoice{
			{
				Index:        0,
				Message:      msg,
				FinishReason: finishReason,
			},
		},
		Usage: *usage,
	}

	return out, usage, nil
}

func responsesAnnotationsToChat(resp *dto.OpenAIResponsesResponse) ([]byte, error) {
	annotations := make([]any, 0)
	for _, output := range resp.Output {
		if output.Type != responsesOutputTypeMessage {
			continue
		}
		for _, content := range output.Content {
			for _, annotation := range content.Annotations {
				converted, err := responseAnnotationToChat(annotation)
				if err != nil {
					return nil, err
				}
				annotations = append(annotations, converted)
			}
		}
	}
	if len(annotations) == 0 {
		return nil, nil
	}
	return kitutil.Marshal(annotations)
}

func responseAnnotationToChat(annotation any) (map[string]any, error) {
	value, ok := annotation.(map[string]any)
	if !ok {
		converted, err := kitutil.Any2Type[map[string]any](annotation)
		if err != nil {
			return nil, fmt.Errorf("invalid Responses annotation: %w", err)
		}
		value = converted
	}
	if strings.TrimSpace(kitutil.Interface2String(value["type"])) != "url_citation" {
		return value, nil
	}
	citation := make(map[string]any, len(value)-1)
	for key, item := range value {
		if key != "type" {
			citation[key] = item
		}
	}
	return map[string]any{
		"type":         "url_citation",
		"url_citation": citation,
	}, nil
}

func UsageFromResponsesUsage(src *dto.Usage) *dto.Usage {
	return usageFromResponsesUsage(src, true)
}

// NormalizeResponsesUsage maps Responses usage into the shared accounting
// shape without creating a BillingUsage snapshot. Native Responses handlers
// use it so passthrough traffic preserves an existing snapshot but does not
// introduce a conversion sidecar solely for local settlement.
func NormalizeResponsesUsage(src *dto.Usage) *dto.Usage {
	return usageFromResponsesUsage(src, false)
}

func usageFromResponsesUsage(src *dto.Usage, createBillingSnapshot bool) *dto.Usage {
	usage := &dto.Usage{}
	if src == nil {
		return usage
	}
	usage.UsageSemantic = src.UsageSemantic
	usage.UsageSource = src.UsageSource
	usage.BillingUsage = dto.CloneBillingUsage(src.BillingUsage)
	if usage.BillingUsage == nil && createBillingSnapshot {
		usage.BillingUsage = dto.NewOpenAIResponsesBillingUsage(src)
	}
	usage.Cost = src.Cost
	if src.InputTokens != 0 {
		usage.PromptTokens = src.InputTokens
		usage.InputTokens = src.InputTokens
	}
	if src.OutputTokens != 0 {
		usage.CompletionTokens = src.OutputTokens
		usage.OutputTokens = src.OutputTokens
	}
	if src.TotalTokens != 0 {
		usage.TotalTokens = src.TotalTokens
	} else {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	if src.InputTokensDetails != nil {
		usage.PromptTokensDetails = src.InputTokensDetails.Clone()
	}
	if src.CompletionTokenDetails.ReasoningTokens != 0 ||
		src.CompletionTokenDetails.TextTokens != 0 ||
		src.CompletionTokenDetails.AudioTokens != 0 ||
		src.CompletionTokenDetails.ImageTokens != 0 {
		usage.CompletionTokenDetails.ReasoningTokens = src.CompletionTokenDetails.ReasoningTokens
		usage.CompletionTokenDetails.TextTokens = src.CompletionTokenDetails.TextTokens
		usage.CompletionTokenDetails.AudioTokens = src.CompletionTokenDetails.AudioTokens
		usage.CompletionTokenDetails.ImageTokens = src.CompletionTokenDetails.ImageTokens
	}
	// A native Responses upstream reports its output breakdown as
	// output_tokens_details. The pointer is the discriminator: non-nil means
	// the provider sent this dialect, and an explicit zero inside it is a real
	// reported zero, so it replaces the completion_tokens_details copy instead
	// of merging field by field. Merging two dialects would invent a breakdown
	// no provider reported and could sum the same reasoning count twice.
	// ApplyResponsesUsage (service/responses_usage.go) applies the same
	// overwrite. normalizeOpenAIUsage (relay/channel/openai/relay_image.go)
	// does too but warns against reusing it on chat paths; that warning covers
	// its prompt/completion token totals, not this detail object, which is the
	// only thing replaced here. Downstream Chat-shaped readers and
	// UsageFromOpenAI read completion_tokens_details, so the native count is
	// mirrored there.
	//
	// The native object also keeps its own place on the shared usage, as a
	// copy rather than the source pointer: a later mutation of the parsed
	// upstream body must not rewrite a usage already handed downstream.
	if src.OutputTokensDetails != nil {
		outputDetails := *src.OutputTokensDetails
		usage.CompletionTokenDetails = outputDetails
		usage.OutputTokensDetails = &outputDetails
	}
	usage.ClaudeCacheCreation5mTokens = src.ClaudeCacheCreation5mTokens
	usage.ClaudeCacheCreation1hTokens = src.ClaudeCacheCreation1hTokens
	return usage
}

// ExtractAssistantTextFromResponses excludes reasoning, which can have its own deltas.
func ExtractAssistantTextFromResponses(resp *dto.OpenAIResponsesResponse) string {
	return extractOutputText(resp, false)
}

// ExtractOutputTextFromResponses keeps the full fallback for callers that
// estimate usage when the upstream omits it.
func ExtractOutputTextFromResponses(resp *dto.OpenAIResponsesResponse) string {
	return extractOutputText(resp, true)
}

func extractOutputText(resp *dto.OpenAIResponsesResponse, includeReasoning bool) string {
	if resp == nil || len(resp.Output) == 0 {
		return ""
	}

	var sb strings.Builder

	// Prefer assistant message outputs.
	for _, out := range resp.Output {
		if out.Type != responsesOutputTypeMessage {
			continue
		}
		if out.Role != "" && out.Role != "assistant" {
			continue
		}
		var outputText strings.Builder
		for _, c := range out.Content {
			if c.Type == "output_text" || c.Type == "refusal" {
				outputText.WriteString(responsesContentText(c))
			}
		}
		appendSeparatedText(&sb, outputText.String())
	}
	if sb.Len() > 0 {
		return sb.String()
	}
	for _, out := range resp.Output {
		if out.Type == responsesOutputTypeReasoning {
			if includeReasoning {
				// Empty terminal streams are reconstructed as summaries. Prefer
				// reasoning content when both forms describe the same output.
				appendSeparatedText(&sb, reasoningOutputText(&out))
			}
			continue
		}
		var outputText strings.Builder
		for _, c := range out.Content {
			if includeReasoning || c.Type != "reasoning_text" {
				outputText.WriteString(responsesContentText(c))
			}
		}
		appendSeparatedText(&sb, outputText.String())
	}
	return sb.String()
}

// responsesContentText is the client-visible text of one Responses content
// part. A refusal part carries its words in `refusal` rather than `text`, and
// Chat Completions has no refusal field of its own, so it joins the text in
// part order; dropping it would answer an upstream refusal with empty content.
func responsesContentText(content dto.ResponsesOutputContent) string {
	switch content.Type {
	case "output_text", "input_text", "text", "":
		return content.Text
	case "refusal":
		if content.Refusal != "" {
			return content.Refusal
		}
		return content.Text
	default:
		return content.Text
	}
}

func ExtractReasoningTextFromResponses(resp *dto.OpenAIResponsesResponse) string {
	if resp == nil || len(resp.Output) == 0 {
		return ""
	}

	var sb strings.Builder
	for _, out := range resp.Output {
		if out.Type != responsesOutputTypeReasoning {
			continue
		}
		appendSeparatedText(&sb, reasoningOutputText(&out))
	}
	return sb.String()
}

func reasoningOutputText(output *dto.ResponsesOutput) string {
	if output == nil {
		return ""
	}
	var text strings.Builder
	hasContentText := false
	for _, part := range output.Content {
		if part.Text != "" {
			hasContentText = true
			break
		}
	}
	if hasContentText {
		for _, part := range output.Content {
			appendSeparatedText(&text, part.Text)
		}
		return text.String()
	}
	for _, part := range output.Summary {
		appendSeparatedText(&text, part.Text)
	}
	return text.String()
}

func appendSeparatedText(builder *strings.Builder, text string) {
	if builder == nil || text == "" {
		return
	}
	if builder.Len() > 0 {
		current := builder.String()
		trailingNewlines := 0
		for index := len(current) - 1; index >= 0 && trailingNewlines < 2 && current[index] == '\n'; index-- {
			trailingNewlines++
		}
		leadingNewlines := 0
		for leadingNewlines < len(text) && leadingNewlines < 2 && text[leadingNewlines] == '\n' {
			leadingNewlines++
		}
		for missing := 2 - trailingNewlines - leadingNewlines; missing > 0; missing-- {
			builder.WriteByte('\n')
		}
	}
	builder.WriteString(text)
}

func ensureIncompleteResponse(resp *dto.OpenAIResponsesResponse) *dto.OpenAIResponsesResponse {
	if resp == nil {
		resp = &dto.OpenAIResponsesResponse{}
	}
	resp.MarkIncomplete()
	return resp
}

func responsesToolCallID(callID, itemID string) string {
	return cmp.Or(strings.TrimSpace(callID), strings.TrimSpace(itemID))
}

func isResponsesToolOutputType(outputType string) bool {
	return outputType == responsesOutputTypeFunctionCall || outputType == responsesOutputTypeCustomToolCall
}

func responseStreamEventItemID(event *dto.ResponsesStreamResponse) string {
	if event == nil {
		return ""
	}
	if event.Item != nil {
		if itemID := strings.TrimSpace(event.Item.ID); itemID != "" {
			return itemID
		}
	}
	return strings.TrimSpace(event.ItemID)
}

func fallbackToolKey(itemID string, callID string, outputIndex *int) string {
	if outputIndex != nil {
		return fmt.Sprintf("output:%d", *outputIndex)
	}
	if strings.TrimSpace(itemID) != "" {
		return "item:" + strings.TrimSpace(itemID)
	}
	if strings.TrimSpace(callID) != "" {
		return "call:" + strings.TrimSpace(callID)
	}
	return ""
}

func validToolInput(out *dto.ResponsesOutput) (string, bool) {
	if strings.TrimSpace(out.Name) == "" || responsesToolCallID(out.CallId, out.ID) == "" || (out.Status != "" && out.Status != "completed") {
		return "", false
	}
	if out.Type == responsesOutputTypeCustomToolCall {
		return customToolInput(out)
	}
	args := out.ArgumentsString()
	return args, sharedopenai.IsToolArgumentObject(args)
}
