package oairesponses

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func responsesRequestMessagesToChat(ctx context.Context, req *dto.OpenAIResponsesRequest) ([]dto.Message, error) {
	messages := make([]dto.Message, 0)
	if rawJSONPresent(req.Instructions) {
		instructions, err := responsesJSONString(req.Instructions)
		if err != nil {
			return nil, clientInputError(fmt.Errorf("invalid instructions: %w", err))
		}
		if strings.TrimSpace(instructions) != "" {
			messages = append(messages, dto.Message{Role: "system", Content: instructions})
		}
	}

	if !rawJSONPresent(req.Input) {
		return messages, nil
	}

	switch kitutil.GetJsonType(req.Input) {
	case "string":
		input, err := responsesJSONString(req.Input)
		if err != nil {
			return nil, clientInputError(fmt.Errorf("invalid input string: %w", err))
		}
		messages = append(messages, dto.Message{Role: "user", Content: input})
		return messages, nil
	case "array":
		// A compaction item this relay wrote holds its summary in the blob, which
		// no message converter reads. Expand it here so this path drops nothing
		// even when the body did not pass the HTTP validators.
		items, _, err := dto.ResponsesInputItems(req.Input)
		if err != nil {
			return nil, clientInputError(err)
		}
		// Chat Completions keeps one assistant turn as one message carrying both
		// its text and its tool_calls, with that turn's tool messages directly
		// after it. Responses splits the same turn into a message item plus
		// separate function_call items, so the whole tool turn is buffered here
		// and written in Chat order when the turn ends.
		var batch chatToolTurn
		for _, item := range items {
			if err := batch.consume(ctx, item, &messages); err != nil {
				return nil, err
			}
		}
		messages = batch.flush(messages)
		return messages, nil
	default:
		return nil, clientInputError(fmt.Errorf("unsupported responses input type %q", kitutil.GetJsonType(req.Input)))
	}
}

// chatToolTurn accumulates one Responses assistant tool turn into the single
// Chat assistant message that carries its text and all of its tool_calls,
// followed by the tool messages answering them.
type chatToolTurn struct {
	assistant     dto.Message
	assistantOpen bool
	outputs       []dto.Message
	media         []any
	// pendingText holds assistant text seen before it is known whether a tool
	// turn follows it.
	pendingText     dto.Message
	pendingTextOpen bool
}

func (t *chatToolTurn) consume(ctx context.Context, item map[string]any, messages *[]dto.Message) error {
	itemType := strings.TrimSpace(kitutil.Interface2String(item["type"]))
	switch itemType {
	case responsesInputTypeReasoning, responsesInputTypeItemReference:
		// Reasoning state and references to items the upstream holds have no
		// Chat message form; skipping keeps them from becoming empty turns.
		return nil
	case responsesInputTypeFunctionCall, responsesInputTypeCustomToolCall:
		var toolCall dto.ToolCallRequest
		var err error
		if itemType == responsesInputTypeCustomToolCall {
			toolCall, err = responsesCustomToolCallItemToChatToolCall(item)
		} else {
			toolCall, err = responsesFunctionCallItemToChatToolCall(item)
		}
		if err != nil {
			return err
		}
		t.openAssistant()
		toolCalls := t.assistant.ParseToolCalls()
		toolCalls = append(toolCalls, toolCall)
		t.assistant.SetToolCalls(toolCalls)
		return nil
	case responsesInputTypeFunctionCallOutput, responsesInputTypeCustomToolOutput:
		callID := strings.TrimSpace(kitutil.Interface2String(item["call_id"]))
		content, media := responsesToolOutputToChat(ctx, item["output"])
		t.openAssistant()
		t.outputs = append(t.outputs, dto.Message{Role: "tool", ToolCallId: callID, Content: content})
		t.media = append(t.media, media...)
		return nil
	}

	turn, ok, err := responsesRequestMessagesToChatTurn(ctx, item)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if turn.Role == "assistant" {
		t.consumeAssistantText(turn.Content, messages)
		return nil
	}

	*messages = t.flush(*messages)
	*messages = append(*messages, turn)
	return nil
}

// consumeAssistantText holds assistant text until the turn is known. Responses
// writes the text of a tool turn as a message item that precedes its
// function_call items, while Chat expects one assistant message carrying both,
// so the text waits for the next item and moves into the tool message if one
// follows.
func (t *chatToolTurn) consumeAssistantText(content any, messages *[]dto.Message) {
	if t.assistantOpen && len(t.outputs) == 0 {
		// Text that precedes this turn's function_call items belongs to the
		// same assistant message.
		t.appendAssistantContent(content)
		return
	}
	if t.assistantOpen {
		// The tool turn is already answered; this text starts a new turn.
		*messages = t.flush(*messages)
		*messages = append(*messages, dto.Message{Role: "assistant", Content: content})
		return
	}
	if !t.pendingTextOpen {
		t.pendingText = dto.Message{Role: "assistant"}
		t.pendingTextOpen = true
	}
	t.pendingText.Content = appendChatContent(t.pendingText.Content, content)
}

func appendChatContent(existing any, content any) any {
	if existing == nil {
		return content
	}
	parts := make([]any, 0, 2)
	switch current := existing.(type) {
	case string:
		parts = append(parts, map[string]any{"type": dto.ContentTypeText, "text": current})
	case []any:
		parts = append(parts, current...)
	default:
		parts = append(parts, current)
	}
	switch addition := content.(type) {
	case string:
		parts = append(parts, map[string]any{"type": dto.ContentTypeText, "text": addition})
	case []any:
		parts = append(parts, addition...)
	default:
		parts = append(parts, addition)
	}
	return parts
}

func (t *chatToolTurn) openAssistant() {
	if t.assistantOpen {
		return
	}
	t.assistant = dto.Message{Role: "assistant"}
	if t.pendingTextOpen {
		// The held text belongs to this tool turn.
		t.assistant.Content = t.pendingText.Content
		t.pendingText = dto.Message{}
		t.pendingTextOpen = false
	}
	t.assistantOpen = true
}

func (t *chatToolTurn) appendAssistantContent(content any) {
	t.assistant.Content = appendChatContent(t.assistant.Content, content)
}

func (t *chatToolTurn) flush(messages []dto.Message) []dto.Message {
	if t.pendingTextOpen {
		if !isEmptyChatContent(t.pendingText.Content) {
			messages = append(messages, t.pendingText)
		}
		t.pendingText = dto.Message{}
		t.pendingTextOpen = false
	}
	if t.assistantOpen {
		if len(t.assistant.ParseToolCalls()) > 0 || !isEmptyChatContent(t.assistant.Content) {
			messages = append(messages, t.assistant)
		}
		messages = append(messages, t.outputs...)
		if len(t.media) > 0 {
			messages = append(messages, dto.Message{Role: "user", Content: t.media})
		}
	}
	*t = chatToolTurn{}
	return messages
}

func isEmptyChatContent(content any) bool {
	switch value := content.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(value) == ""
	case []any:
		return len(value) == 0
	default:
		return false
	}
}

// responsesRequestMessagesToChatTurn converts one Responses input message item
// into the Chat message it stands for. An empty turn reports ok=false: Chat
// upstreams reject a null or empty content, and the turn carries nothing a
// model can read.
func responsesRequestMessagesToChatTurn(ctx context.Context, item map[string]any) (dto.Message, bool, error) {
	role := strings.TrimSpace(kitutil.Interface2String(item["role"]))
	if role == "" {
		role = "user"
	}
	content, err := responsesInputContentToChatContent(ctx, item["content"])
	if err != nil {
		return dto.Message{}, false, err
	}
	if isEmptyChatContent(content) {
		return dto.Message{}, false, nil
	}
	// Responses accepts the same "developer" role Chat does for newer OpenAI
	// models. The Chat-side converter already answers it as "system" (see
	// oai_chat/to_claude_messages_req.go:126), and this path does the same so an
	// OpenAI-compatible Chat upstream that predates the role still gets one it
	// accepts.
	if role == "developer" {
		role = "system"
	}
	return dto.Message{Role: role, Content: content}, true, nil
}

func responsesInputContentToChatContent(ctx context.Context, content any) (any, error) {
	if content == nil {
		return "", nil
	}

	switch value := content.(type) {
	case string:
		return value, nil
	case []any:
		return responsesContentPartsToChatContent(ctx, value)
	case []map[string]any:
		parts := make([]any, 0, len(value))
		for _, part := range value {
			parts = append(parts, part)
		}
		return responsesContentPartsToChatContent(ctx, parts)
	default:
		return content, nil
	}
}

func responsesContentPartsToChatContent(ctx context.Context, parts []any) (any, error) {
	chatParts := make([]any, 0, len(parts))
	var textOnly strings.Builder
	onlyText := true
	droppedFile := false

	for _, rawPart := range parts {
		part, ok := rawPart.(map[string]any)
		if !ok {
			onlyText = false
			chatParts = append(chatParts, rawPart)
			continue
		}

		partType := strings.TrimSpace(kitutil.Interface2String(part["type"]))
		switch partType {
		case "input_text", "output_text", "text":
			text := kitutil.Interface2String(part["text"])
			textOnly.WriteString(text)
			chatParts = append(chatParts, map[string]any{
				"type": dto.ContentTypeText,
				"text": text,
			})
		case "input_image":
			onlyText = false
			chatParts = append(chatParts, map[string]any{
				"type":      dto.ContentTypeImageURL,
				"image_url": responsesImagePartToChatImageURL(part),
			})
		case "input_file":
			onlyText = false
			chatPart, reason := responsesFilePartToChat(ctx, part)
			if reason != "" {
				convdiag.Add(ctx, types.ConversionDiagnostic{
					Code:     "unsupported_media_type",
					Path:     "input.content",
					Message:  reason + "; the file was omitted",
					Severity: types.ConversionDiagnosticError,
				})
				droppedFile = true
				continue
			}
			chatParts = append(chatParts, chatPart)
		case "input_audio":
			onlyText = false
			chatParts = append(chatParts, map[string]any{
				"type":        dto.ContentTypeInputAudio,
				"input_audio": responsesPartPayload(part, "input_audio"),
			})
		case "input_video":
			onlyText = false
			chatParts = append(chatParts, map[string]any{
				"type":      dto.ContentTypeVideoUrl,
				"video_url": responsesVideoPartToChatVideoURL(part),
			})
		default:
			onlyText = false
			chatParts = append(chatParts, part)
		}
	}

	if onlyText {
		return textOnly.String(), nil
	}
	if len(chatParts) == 0 && droppedFile {
		// Chat rejects an empty content array; name what was omitted instead.
		return "[file]", nil
	}
	return chatParts, nil
}
