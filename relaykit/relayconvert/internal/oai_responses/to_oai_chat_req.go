package oairesponses

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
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

const (
	responsesInputTypeFunctionCall       = "function_call"
	responsesInputTypeFunctionCallOutput = "function_call_output"
	responsesInputTypeCustomToolCall     = "custom_tool_call"
	responsesInputTypeCustomToolOutput   = "custom_tool_call_output"
)

const (
	ResponsesInputTypeFunctionCall       = responsesInputTypeFunctionCall
	ResponsesInputTypeFunctionCallOutput = responsesInputTypeFunctionCallOutput
	ResponsesInputTypeCustomToolCall     = responsesInputTypeCustomToolCall
	ResponsesInputTypeCustomToolOutput   = responsesInputTypeCustomToolOutput
)

// clientInputError marks a conversion failure caused by what the client sent.
// The host answers such a failure as the client's own invalid request: the same
// request fails the same way on every channel, so it is neither retried on
// another channel nor counted against this one. The marker is the one
// reasoning.IsClientError already reads, so a host handler keeps a single check
// rather than a second classifier beside it.
func clientInputError(err error) error {
	return reasoning.AsClientError(err)
}

func ResponsesRequestToChatCompletionsRequest(ctx context.Context, req *dto.OpenAIResponsesRequest) (*dto.GeneralOpenAIRequest, error) {
	if req == nil {
		return nil, errors.New("request is nil")
	}
	if req.Model == "" {
		return nil, errors.New("model is required")
	}
	if err := validateResponsesRequestChatUnsupportedFields(req); err != nil {
		return nil, err
	}

	messages, err := responsesRequestMessagesToChat(ctx, req)
	if err != nil {
		return nil, err
	}

	tools, stripped, err := responsesRequestToolsToChat(ctx, req.Tools)
	if err != nil {
		return nil, err
	}

	toolChoice, err := responsesRequestToolChoiceToChat(req.ToolChoice)
	if err != nil {
		return nil, err
	}
	if stripped {
		toolChoice = responsesToolChoiceToChatSurviving(ctx, toolChoice, tools)
	}
	// Upstreams reject tool_choice and parallel_tool_calls in a request without
	// tools, so both go when the last tool was stripped: the rule relaykit's own
	// Chat encoder states in toolconv.toolChoiceWithoutToolsDiagnostics.
	dropToolControls := stripped && len(tools) == 0
	if dropToolControls {
		toolChoice = nil
	}

	responseFormat, err := responsesRequestTextToChatResponseFormat(req.Text)
	if err != nil {
		return nil, err
	}

	out := &dto.GeneralOpenAIRequest{
		Model:                req.Model,
		Messages:             messages,
		Stream:               req.Stream,
		StreamOptions:        req.StreamOptions,
		MaxCompletionTokens:  req.MaxOutputTokens,
		Temperature:          req.Temperature,
		TopP:                 req.TopP,
		TopLogProbs:          req.TopLogProbs,
		ResponseFormat:       responseFormat,
		Tools:                tools,
		ToolChoice:           toolChoice,
		User:                 req.User,
		Store:                req.Store,
		Metadata:             req.Metadata,
		SafetyIdentifier:     req.SafetyIdentifier,
		PromptCacheRetention: req.PromptCacheRetention,
		EnableThinking:       req.EnableThinking,
		ThinkingBudget:       req.ThinkingBudget,
	}

	out.FrequencyPenalty, err = responsesRawFloat(req.FrequencyPenalty)
	if err != nil {
		return nil, clientInputError(fmt.Errorf("invalid frequency_penalty: %w", err))
	}
	out.PresencePenalty, err = responsesRawFloat(req.PresencePenalty)
	if err != nil {
		return nil, clientInputError(fmt.Errorf("invalid presence_penalty: %w", err))
	}

	reasoningIntent, diagnostics, err := reasoning.FromOpenAIResponses(req)
	if err != nil {
		return nil, reasoning.AsClientError(err)
	}
	convdiag.Add(ctx, diagnostics...)
	if err := reasoning.ApplyToOpenAIChat(out, reasoningIntent); err != nil {
		return nil, reasoning.AsClientError(err)
	}
	if req.ServiceTier != "" {
		out.ServiceTier, _ = kitutil.Marshal(req.ServiceTier)
	}
	if !dropToolControls && len(req.ParallelToolCalls) > 0 && kitutil.GetJsonType(req.ParallelToolCalls) == "boolean" {
		var parallelToolCalls bool
		if err := kitutil.Unmarshal(req.ParallelToolCalls, &parallelToolCalls); err == nil {
			out.ParallelTooCalls = &parallelToolCalls
		}
	}
	if len(req.PromptCacheKey) > 0 && kitutil.GetJsonType(req.PromptCacheKey) == "string" {
		var promptCacheKey string
		if err := kitutil.Unmarshal(req.PromptCacheKey, &promptCacheKey); err == nil {
			out.PromptCacheKey = promptCacheKey
		}
	}

	return out, nil
}

func validateResponsesRequestChatUnsupportedFields(req *dto.OpenAIResponsesRequest) error {
	unsupported := make([]string, 0, 4)
	if rawJSONPresent(req.Conversation) {
		unsupported = append(unsupported, "conversation")
	}
	if strings.TrimSpace(req.PreviousResponseID) != "" {
		unsupported = append(unsupported, "previous_response_id")
	}
	if rawJSONPresent(req.Prompt) {
		unsupported = append(unsupported, "prompt")
	}
	if rawJSONPresent(req.ContextManagement) {
		unsupported = append(unsupported, "context_management")
	}
	if len(unsupported) > 0 {
		return clientInputError(fmt.Errorf("responses to chat conversion does not support stateful fields: %s", strings.Join(unsupported, ", ")))
	}
	return nil
}

func ValidateRequestChatUnsupportedFields(req *dto.OpenAIResponsesRequest) error {
	return validateResponsesRequestChatUnsupportedFields(req)
}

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

func responsesFunctionCallItemToChatToolCall(item map[string]any) (dto.ToolCallRequest, error) {
	name := responsesCallName(item)
	if name == "" {
		return dto.ToolCallRequest{}, clientInputError(errors.New("function_call item is missing name"))
	}
	return dto.ToolCallRequest{
		ID:   responsesCallID(item),
		Type: "function",
		Function: dto.FunctionRequest{
			Name:      name,
			Arguments: responsesArgumentsString(item["arguments"]),
		},
	}, nil
}

// responsesCustomToolCallItemToChatToolCall encodes a custom tool call the same
// way its definition reaches Chat Completions: a function call whose arguments
// carry the raw input under the single "input" key.
func responsesCustomToolCallItemToChatToolCall(item map[string]any) (dto.ToolCallRequest, error) {
	name := responsesCallName(item)
	if name == "" {
		return dto.ToolCallRequest{}, clientInputError(errors.New("custom_tool_call item is missing name"))
	}
	arguments, err := kitutil.Marshal(map[string]string{
		convmeta.CustomToolInputArgument: responsesArgumentsString(item["input"]),
	})
	if err != nil {
		return dto.ToolCallRequest{}, err
	}
	return dto.ToolCallRequest{
		ID:   responsesCallID(item),
		Type: "function",
		Function: dto.FunctionRequest{
			Name:      name,
			Arguments: string(arguments),
		},
	}, nil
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

// chatJSONSchema is dto.FormatJsonSchema with each member kept as the bytes the
// client wrote: a decoded schema would be re-encoded with sorted properties,
// and the model fills a schema's properties in the order it lists them.
type chatJSONSchema struct {
	Description json.RawMessage `json:"description,omitempty"`
	Name        json.RawMessage `json:"name,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	Strict      json.RawMessage `json:"strict,omitempty"`
}

func responsesRequestTextToChatResponseFormat(raw json.RawMessage) (*dto.ResponseFormat, error) {
	if !rawJSONPresent(raw) {
		return nil, nil
	}

	var textConfig map[string]json.RawMessage
	if err := kitutil.Unmarshal(raw, &textConfig); err != nil {
		return nil, clientInputError(fmt.Errorf("invalid text config: %w", err))
	}
	format := textConfig["format"]
	if kitutil.GetJsonType(format) != "object" {
		return nil, nil
	}

	var formatFields map[string]json.RawMessage
	if err := kitutil.Unmarshal(format, &formatFields); err != nil {
		return nil, fmt.Errorf("invalid text format: %w", err)
	}

	formatType := strings.TrimSpace(kitutil.JsonRawMessageToString(formatFields["type"]))
	switch formatType {
	case "", "text":
		// Chat generates plain text unless told otherwise, and upstreams that
		// reject an explicit {"type":"text"} (DeepSeek, older vLLM) then fail
		// the request. Leaving response_format out asks for the same default
		// in the one form every Chat upstream accepts.
		return nil, nil
	case "json_schema":
		jsonSchema, err := responsesFormatToChatJSONSchema(formatFields)
		if err != nil {
			return nil, err
		}
		return &dto.ResponseFormat{Type: formatType, JsonSchema: jsonSchema}, nil
	default:
		return &dto.ResponseFormat{Type: formatType}, nil
	}
}

// responsesFormatToChatJSONSchema builds the Chat response_format.json_schema
// object out of the Responses text.format object. format's own "type" member
// must not be copied inside: Responses declares the format kind at its top
// level, while Chat's json_schema object holds only name, schema, strict and
// description, and an upstream that validates it strictly rejects the extra
// member — Mistral's Pydantic model, for one, enforces extra="forbid" and
// answers 422 "Extra inputs are not permitted at
// response_format.json_schema.type", which the retry loop then exhausts into
// a 500.
func responsesFormatToChatJSONSchema(format map[string]json.RawMessage) (json.RawMessage, error) {
	present := func(key string) json.RawMessage {
		value := format[key]
		if kitutil.GetJsonType(value) == "null" {
			return nil
		}
		return value
	}
	out := chatJSONSchema{
		Description: present("description"),
		Name:        present("name"),
		Schema:      present("schema"),
		Strict:      present("strict"),
	}
	encoded, err := kitutil.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("invalid text format: %w", err)
	}
	return encoded, nil
}

func RequestTextToChatResponseFormat(raw json.RawMessage) (*dto.ResponseFormat, error) {
	return responsesRequestTextToChatResponseFormat(raw)
}

func responsesImagePartToChatImageURL(part map[string]any) any {
	if imageURL, ok := part["image_url"]; ok {
		// Chat Completions takes the URL inside an object. detail is left out:
		// Chat upstreams that validate it with older OpenAI SDKs reject newer
		// values such as "original".
		if url, ok := imageURL.(string); ok {
			return map[string]any{"url": url}
		}
		return imageURL
	}
	imageURL := map[string]any{}
	for _, key := range []string{"url", "file_id", "detail"} {
		if value, ok := part[key]; ok {
			imageURL[key] = value
		}
	}
	if len(imageURL) == 0 {
		return part
	}
	return imageURL
}

// responsesFilePartToChat maps a Responses input_file onto Chat Completions,
// whose file part takes only PDF data or an uploaded file_id and no file URL.
// Files given by data or URL are loaded through the media resolver: PDF
// becomes a Chat file part with inline data and text files become a text
// part. A non-empty reason means Chat cannot carry the file.
func responsesFilePartToChat(ctx context.Context, part map[string]any) (map[string]any, string) {
	fields := part
	if nested, ok := part["file"].(map[string]any); ok {
		fields = nested
	}
	filename := strings.TrimSpace(kitutil.Interface2String(fields["filename"]))
	source := ContentPartToFileSource(part)
	if source == nil {
		fileID := strings.TrimSpace(kitutil.Interface2String(fields["file_id"]))
		if fileID == "" {
			return nil, "input_file carries no file_data, file_url, or file_id"
		}
		file := map[string]any{"file_id": fileID}
		if filename != "" {
			file["filename"] = filename
		}
		return map[string]any{"type": dto.ContentTypeFile, "file": file}, ""
	}
	base64Data, mimeType, err := relaymedia.ResolveBase64Data(ctx, source, "formatting Responses input file for Chat")
	if err != nil {
		return nil, fmt.Sprintf("input_file could not be loaded: %s", err.Error())
	}
	mediaType, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mimeType)), ";")
	mediaType = strings.TrimSpace(mediaType)
	switch {
	case mediaType == "application/pdf":
		if filename == "" {
			filename = "document.pdf"
		}
		return map[string]any{"type": dto.ContentTypeFile, "file": map[string]any{
			"filename":  filename,
			"file_data": "data:application/pdf;base64," + base64Data,
		}}, ""
	case relaymedia.IsTextMimeType(mediaType):
		text, ok := relaymedia.DecodeText(base64Data)
		if !ok {
			return nil, fmt.Sprintf("input_file of MIME type %q could not be decoded as UTF-8 text", mimeType)
		}
		return map[string]any{"type": dto.ContentTypeText, "text": text}, ""
	}
	return nil, fmt.Sprintf("OpenAI Chat Completions file parts accept only PDF, not %q", mimeType)
}

func responsesVideoPartToChatVideoURL(part map[string]any) any {
	if videoURL, ok := part["video_url"]; ok {
		if videoURLMap, ok := videoURL.(map[string]any); ok {
			if url := kitutil.Interface2String(videoURLMap["url"]); url != "" {
				return url
			}
		}
		return videoURL
	}
	if url := kitutil.Interface2String(part["url"]); url != "" {
		return url
	}
	return responsesPartPayload(part, "video_url")
}

func responsesPartPayload(part map[string]any, key string) any {
	if value, ok := part[key]; ok {
		return value
	}
	payload := make(map[string]any, len(part))
	for k, value := range part {
		if k == "type" {
			continue
		}
		payload[k] = value
	}
	return payload
}

func responsesCallID(item map[string]any) string {
	callID := strings.TrimSpace(kitutil.Interface2String(item["call_id"]))
	if callID != "" {
		return callID
	}
	return strings.TrimSpace(kitutil.Interface2String(item["id"]))
}

func CallID(item map[string]any) string {
	return responsesCallID(item)
}

// responsesCallName is the upstream function name of a function_call or
// custom_tool_call item: a call made in a tool namespace uses the name its
// flattened definition was sent with.
func responsesCallName(item map[string]any) string {
	name := strings.TrimSpace(kitutil.Interface2String(item["name"]))
	if name == "" {
		return ""
	}
	return convmeta.NamespacedToolName(strings.TrimSpace(kitutil.Interface2String(item["namespace"])), name)
}

func responsesArgumentsString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		raw, err := kitutil.Marshal(v)
		if err != nil {
			return kitutil.Interface2String(v)
		}
		return string(raw)
	}
}

func responseToolOutputToChatContent(value any) any {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		raw, err := kitutil.Marshal(v)
		if err != nil {
			return fmt.Sprintf("%v", v)
		}
		return string(raw)
	}
}

// responsesToolOutputToChat maps a function_call_output payload onto Chat Completions, where a
// tool message may only carry text. A Responses content-part array keeps its text on the tool
// message and returns the media parts in Chat shape for the caller to hoist into a user message;
// stringifying them instead would hand base64 image data to the upstream text tokenizer. Any
// other payload shape (string, object, plain JSON array) keeps the historical stringified form.
func responsesToolOutputToChat(ctx context.Context, value any) (any, []any) {
	rawParts, ok := value.([]any)
	if !ok || len(rawParts) == 0 {
		return responseToolOutputToChatContent(value), nil
	}

	texts := make([]string, 0, len(rawParts))
	mediaParts := make([]any, 0, len(rawParts))
	labels := make([]string, 0, len(rawParts))
	for _, rawPart := range rawParts {
		part, ok := rawPart.(map[string]any)
		if !ok {
			return responseToolOutputToChatContent(value), nil
		}
		partType := strings.TrimSpace(kitutil.Interface2String(part["type"]))
		switch partType {
		case "input_text", "output_text", "text":
			if text := kitutil.Interface2String(part["text"]); text != "" {
				texts = append(texts, text)
			}
		case "input_image", "input_file", "input_audio", "input_video":
			mediaParts = append(mediaParts, part)
			label := "[" + strings.TrimPrefix(partType, "input_") + "]"
			if !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
		default:
			return responseToolOutputToChatContent(value), nil
		}
	}
	if len(mediaParts) == 0 {
		return strings.Join(texts, "\n"), nil
	}

	converted, err := responsesContentPartsToChatContent(ctx, mediaParts)
	if err != nil {
		return responseToolOutputToChatContent(value), nil
	}
	media, _ := converted.([]any)
	if len(texts) == 0 {
		// Upstreams reject empty tool content; the media itself rides on the hoisted user message.
		return strings.Join(labels, " "), media
	}
	return strings.Join(texts, "\n"), media
}

func responsesRawFloat(raw json.RawMessage) (*float64, error) {
	if !rawJSONPresent(raw) {
		return nil, nil
	}
	var value float64
	if err := kitutil.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	return &value, nil
}

func responsesJSONString(raw json.RawMessage) (string, error) {
	if kitutil.GetJsonType(raw) != "string" {
		return string(raw), nil
	}
	var value string
	if err := kitutil.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value, nil
}

func rawJSONPresent(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	return kitutil.GetJsonType(raw) != "null"
}

func JSONString(raw json.RawMessage) (string, error) {
	return responsesJSONString(raw)
}

func RawJSONPresent(raw json.RawMessage) bool {
	return rawJSONPresent(raw)
}
