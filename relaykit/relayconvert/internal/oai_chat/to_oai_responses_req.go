package oaichat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/samber/lo"
)

func normalizeChatImageURLToString(v any) any {
	switch vv := v.(type) {
	case string:
		return vv
	case map[string]any:
		if url := kitutil.Interface2String(vv["url"]); url != "" {
			return url
		}
		return v
	case dto.MessageImageUrl:
		if vv.Url != "" {
			return vv.Url
		}
		return v
	case *dto.MessageImageUrl:
		if vv != nil && vv.Url != "" {
			return vv.Url
		}
		return v
	default:
		return v
	}
}

// convertChatResponseFormatToResponsesText builds the Responses `text` object.
// `format` carries the structured-output request; `verbosity` has no field of
// its own on the Responses request and is nested here beside `format`.
func convertChatResponseFormatToResponsesText(reqFormat *dto.ResponseFormat, verbosity json.RawMessage) json.RawMessage {
	text := map[string]any{}
	if reqFormat != nil && strings.TrimSpace(reqFormat.Type) != "" {
		format := map[string]any{
			"type": reqFormat.Type,
		}

		if reqFormat.Type == "json_schema" && len(reqFormat.JsonSchema) > 0 {
			// Members stay raw JSON: the model fills the schema properties in
			// their order, and a decoded map would sort them.
			var chatSchema map[string]json.RawMessage
			if err := kitutil.Unmarshal(reqFormat.JsonSchema, &chatSchema); err == nil {
				for key, value := range chatSchema {
					if key == "type" {
						continue
					}
					format[key] = value
				}

				var nested map[string]json.RawMessage
				if err := kitutil.Unmarshal(chatSchema["json_schema"], &nested); err == nil && nested != nil {
					for key, value := range nested {
						if _, exists := format[key]; !exists {
							format[key] = value
						}
					}
					delete(format, "json_schema")
				}
			} else {
				format["json_schema"] = reqFormat.JsonSchema
			}
		}

		text["format"] = format
	}
	if len(verbosity) > 0 && kitutil.GetJsonType(verbosity) != "null" {
		text["verbosity"] = verbosity
	}
	if len(text) == 0 {
		return nil
	}

	textRaw, _ := kitutil.Marshal(text)
	return textRaw
}

// chatServiceTierString decodes the Chat request's raw service_tier into the
// plain string the Responses request carries. The value decides upstream
// billing tier, so it is forwarded whenever the client sent a non-empty string
// and left unset for a null, empty, or non-string payload.
func chatServiceTierString(raw json.RawMessage) string {
	if len(raw) == 0 || kitutil.GetJsonType(raw) != "string" {
		return ""
	}
	var value string
	if err := kitutil.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

// appendFunctionCalls writes one assistant turn's tool calls as Responses
// function_call items, in the order the calls were made.
func appendFunctionCalls(inputItems []map[string]any, msg dto.Message) []map[string]any {
	for _, tc := range msg.ParseToolCalls() {
		if strings.TrimSpace(tc.ID) == "" {
			continue
		}
		if tc.Type != "" && tc.Type != "function" {
			continue
		}
		name := strings.TrimSpace(tc.Function.Name)
		if name == "" {
			continue
		}
		inputItems = append(inputItems, map[string]any{
			"type":      "function_call",
			"call_id":   tc.ID,
			"name":      name,
			"arguments": tc.Function.Arguments,
		})
	}
	return inputItems
}

func ChatCompletionsRequestToResponsesRequest(ctx context.Context, req *dto.GeneralOpenAIRequest) (*dto.OpenAIResponsesRequest, error) {
	// The two rejections below read the client's own Chat body: the model it
	// named and the number of choices it asked for. Marking them is what makes
	// the host answer 400 instead of blaming the channel; a bridge that reaches
	// this converter from another protocol carries the choice count over, and
	// that count is the client's too. The nil check stays plain because reaching
	// this converter with no request at all is the host's own calling mistake.
	if req == nil {
		return nil, errors.New("request is nil")
	}
	if req.Model == "" {
		return nil, reasoning.AsClientError(errors.New("model is required"))
	}
	if lo.FromPtrOr(req.N, 1) > 1 {
		return nil, reasoning.AsClientError(fmt.Errorf("n>1 is not supported in responses compatibility mode"))
	}

	var instructionsParts []string
	inputItems := make([]map[string]any, 0, len(req.Messages))

	for _, msg := range req.Messages {
		role := strings.TrimSpace(msg.Role)
		if role == "" {
			continue
		}

		if role == "tool" || role == "function" {
			callID := strings.TrimSpace(msg.ToolCallId)

			var output any
			if msg.Content == nil {
				output = ""
			} else if msg.IsStringContent() {
				output = msg.StringContent()
			} else {
				if b, err := kitutil.Marshal(msg.Content); err == nil {
					output = string(b)
				} else {
					output = fmt.Sprintf("%v", msg.Content)
				}
			}

			if callID == "" {
				inputItems = append(inputItems, map[string]any{
					"role":    "user",
					"content": fmt.Sprintf("[tool_output_missing_call_id] %v", output),
				})
				continue
			}

			inputItems = append(inputItems, map[string]any{
				"type":    "function_call_output",
				"call_id": callID,
				"output":  output,
			})
			continue
		}

		// Prefer mapping system/developer messages into `instructions`.
		if role == "system" || role == "developer" {
			if msg.Content == nil {
				continue
			}
			if msg.IsStringContent() {
				if s := strings.TrimSpace(msg.StringContent()); s != "" {
					instructionsParts = append(instructionsParts, s)
				}
				continue
			}
			parts := msg.ParseContent()
			var sb strings.Builder
			for _, part := range parts {
				if part.Type == dto.ContentTypeText && strings.TrimSpace(part.Text) != "" {
					if sb.Len() > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString(part.Text)
				}
			}
			if s := strings.TrimSpace(sb.String()); s != "" {
				instructionsParts = append(instructionsParts, s)
			}
			continue
		}

		item := map[string]any{
			"role": role,
		}

		if msg.Content == nil {
			// An assistant turn that only carries tool calls has no message
			// item: a Responses message needs text, and an empty one adds an
			// empty turn to the conversation the model reads back.
			if role == "assistant" {
				inputItems = appendFunctionCalls(inputItems, msg)
				continue
			}
			item["content"] = ""
			inputItems = append(inputItems, item)
			continue
		}

		if msg.IsStringContent() {
			item["content"] = msg.StringContent()
			inputItems = append(inputItems, item)
			if role == "assistant" {
				inputItems = appendFunctionCalls(inputItems, msg)
			}
			continue
		}

		parts := msg.ParseContent()
		contentParts := make([]map[string]any, 0, len(parts))
		for _, part := range parts {
			switch part.Type {
			case dto.ContentTypeText:
				textType := "input_text"
				if role == "assistant" {
					textType = "output_text"
				}
				contentParts = append(contentParts, map[string]any{
					"type": textType,
					"text": part.Text,
				})
			case dto.ContentTypeImageURL:
				var sourceDetail string
				if img := part.GetImageMedia(); img != nil {
					sourceDetail = img.Detail
				}
				contentParts = append(contentParts, map[string]any{
					"type":      "input_image",
					"image_url": normalizeChatImageURLToString(part.ImageUrl),
					"detail":    relaymedia.ResponsesImageDetail(sourceDetail),
				})
			case dto.ContentTypeInputAudio:
				contentParts = append(contentParts, map[string]any{
					"type":        "input_audio",
					"input_audio": part.InputAudio,
				})
			case dto.ContentTypeFile:
				// Responses carries the file fields on the input_file part itself.
				inputFile := map[string]any{"type": "input_file"}
				if file := part.GetFile(); file != nil {
					if file.FileName != "" {
						inputFile["filename"] = file.FileName
					}
					if file.FileData != "" {
						inputFile["file_data"] = file.FileData
					}
					if file.FileId != "" {
						inputFile["file_id"] = file.FileId
					}
				}
				contentParts = append(contentParts, inputFile)
			case dto.ContentTypeVideoUrl:
				contentParts = append(contentParts, map[string]any{
					"type":      "input_video",
					"video_url": part.VideoUrl,
				})
			default:
				contentParts = append(contentParts, map[string]any{
					"type": part.Type,
				})
			}
		}
		// Content parts that all map to nothing (an empty array, or parts no
		// Responses input form can carry) must not become a text-less message
		// item either.
		if len(contentParts) == 0 && role == "assistant" {
			inputItems = appendFunctionCalls(inputItems, msg)
			continue
		}
		item["content"] = contentParts
		inputItems = append(inputItems, item)

		if role == "assistant" {
			inputItems = appendFunctionCalls(inputItems, msg)
		}
	}

	inputRaw, err := kitutil.Marshal(inputItems)
	if err != nil {
		return nil, err
	}

	var instructionsRaw json.RawMessage
	if len(instructionsParts) > 0 {
		instructions := strings.Join(instructionsParts, "\n\n")
		instructionsRaw, _ = kitutil.Marshal(instructions)
	}

	var toolsRaw json.RawMessage
	if req.Tools != nil {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, tool := range req.Tools {
			switch tool.Type {
			case "function":
				tools = append(tools, map[string]any{
					"type":        "function",
					"name":        tool.Function.Name,
					"description": tool.Function.Description,
					"parameters":  tool.Function.Parameters,
				})
			default:
				// Best-effort: keep original tool shape for unknown types.
				var m map[string]any
				if b, err := kitutil.Marshal(tool); err == nil {
					_ = kitutil.Unmarshal(b, &m)
				}
				if len(m) == 0 {
					m = map[string]any{"type": tool.Type}
				}
				tools = append(tools, m)
			}
		}
		toolsRaw, _ = kitutil.Marshal(tools)
	}

	var toolChoiceRaw json.RawMessage
	if req.ToolChoice != nil {
		switch v := req.ToolChoice.(type) {
		case string:
			toolChoiceRaw, _ = kitutil.Marshal(v)
		default:
			var m map[string]any
			if b, err := kitutil.Marshal(v); err == nil {
				_ = kitutil.Unmarshal(b, &m)
			}
			if m == nil {
				toolChoiceRaw, _ = kitutil.Marshal(v)
			} else if t, _ := m["type"].(string); t == "function" {
				// Chat: {"type":"function","function":{"name":"..."}}
				// Responses: {"type":"function","name":"..."}
				if name, ok := m["name"].(string); ok && name != "" {
					toolChoiceRaw, _ = kitutil.Marshal(map[string]any{
						"type": "function",
						"name": name,
					})
				} else if fn, ok := m["function"].(map[string]any); ok {
					if name, ok := fn["name"].(string); ok && name != "" {
						toolChoiceRaw, _ = kitutil.Marshal(map[string]any{
							"type": "function",
							"name": name,
						})
					} else {
						toolChoiceRaw, _ = kitutil.Marshal(v)
					}
				} else {
					toolChoiceRaw, _ = kitutil.Marshal(v)
				}
			} else {
				toolChoiceRaw, _ = kitutil.Marshal(v)
			}
		}
	}

	var parallelToolCallsRaw json.RawMessage
	if req.ParallelTooCalls != nil {
		parallelToolCallsRaw, _ = kitutil.Marshal(*req.ParallelTooCalls)
	}

	textRaw := convertChatResponseFormatToResponsesText(req.ResponseFormat, req.Verbosity)

	maxOutputTokens := lo.FromPtrOr(req.MaxTokens, uint(0))
	if req.MaxCompletionTokens != nil {
		maxOutputTokens = *req.MaxCompletionTokens
	}
	// OpenAI Responses API rejects max_output_tokens < 16 when explicitly provided.
	//if maxOutputTokens > 0 && maxOutputTokens < 16 {
	//	maxOutputTokens = 16
	//}

	var topP *float64
	if req.TopP != nil {
		topP = kitutil.GetPointer(lo.FromPtr(req.TopP))
	}

	var frequencyPenaltyRaw, presencePenaltyRaw json.RawMessage
	if req.FrequencyPenalty != nil {
		frequencyPenaltyRaw, _ = kitutil.Marshal(req.FrequencyPenalty)
	}
	if req.PresencePenalty != nil {
		presencePenaltyRaw, _ = kitutil.Marshal(req.PresencePenalty)
	}

	var promptCacheKeyRaw json.RawMessage
	if req.PromptCacheKey != "" {
		promptCacheKeyRaw, err = kitutil.Marshal(req.PromptCacheKey)
		if err != nil {
			return nil, fmt.Errorf("marshal prompt_cache_key: %w", err)
		}
	}

	out := &dto.OpenAIResponsesRequest{
		Model:             req.Model,
		Input:             inputRaw,
		Instructions:      instructionsRaw,
		Stream:            req.Stream,
		Temperature:       req.Temperature,
		Text:              textRaw,
		ToolChoice:        toolChoiceRaw,
		Tools:             toolsRaw,
		TopP:              topP,
		TopLogProbs:       req.TopLogProbs,
		FrequencyPenalty:  frequencyPenaltyRaw,
		PresencePenalty:   presencePenaltyRaw,
		User:              req.User,
		ParallelToolCalls: parallelToolCallsRaw,
		Store:             req.Store,
		Metadata:          req.Metadata,
		PromptCacheKey:    promptCacheKeyRaw,
		// safety_identifier is filtered by default unless the channel enables
		// allow_safety_identifier. The converter only forwards it; the channel
		// filter lives in relay/common/relay_info.go, so no check belongs here.
		SafetyIdentifier:     req.SafetyIdentifier,
		PromptCacheOptions:   req.PromptCacheOptions,
		PromptCacheRetention: req.PromptCacheRetention,
		EnableThinking:       req.EnableThinking,
		ThinkingBudget:       req.ThinkingBudget,
	}
	// stream_options is a shared Chat/Responses type, but include_usage is a
	// Chat-only member that the Responses schema does not accept. Copy just the
	// two members Responses understands: include_obfuscation, and Codex's
	// reasoning_summary_delivery extension (round-tripped by
	// relay/channel/codex/adaptor_test.go's TestResponsesReasoningSummaryDeliveryRoundTrip).
	if req.StreamOptions != nil {
		out.StreamOptions = &dto.StreamOptions{
			IncludeObfuscation:       req.StreamOptions.IncludeObfuscation,
			ReasoningSummaryDelivery: req.StreamOptions.ReasoningSummaryDelivery,
		}
		if !out.StreamOptions.IncludeObfuscation && len(out.StreamOptions.ReasoningSummaryDelivery) == 0 {
			out.StreamOptions = nil
		}
	}
	if req.MaxTokens != nil || req.MaxCompletionTokens != nil {
		out.MaxOutputTokens = lo.ToPtr(maxOutputTokens)
	}
	// relaycommon.RemoveDisabledFields (relay/common/relay_info.go, called from
	// relay/chat_completions_via_responses.go) deletes service_tier and
	// stream_options.include_obfuscation unless the channel enables
	// allow_service_tier / allow_include_obfuscation, so the converter forwards
	// them without re-implementing that policy.
	//
	// prompt_cache_options and prompt_cache_retention are not in that filter at
	// all: RemoveDisabledFields never touches them, so they cross unconditionally
	// and there is no channel setting that can suppress them.
	if serviceTier := chatServiceTierString(req.ServiceTier); serviceTier != "" {
		out.ServiceTier = serviceTier
	}

	reasoningIntent, diagnostics, err := reasoning.FromOpenAIChat(req)
	if err != nil {
		return nil, reasoning.AsClientError(err)
	}
	convdiag.Add(ctx, diagnostics...)
	if err := reasoning.ApplyToOpenAIResponses(out, reasoningIntent); err != nil {
		return nil, reasoning.AsClientError(err)
	}

	return out, nil
}
