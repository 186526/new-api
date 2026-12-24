package claudemessages

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

const (
	webSearchMaxUsesLow    = 1
	webSearchMaxUsesMedium = 5
	webSearchMaxUsesHigh   = 10
)

type openRouterRequestReasoning struct {
	Enabled   *bool  `json:"enabled,omitempty"`
	Effort    string `json:"effort,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	Exclude   bool   `json:"exclude,omitempty"`
}

// claudeCacheControlOrNil reports the cache_control marker to copy onto the Chat
// part built from a Claude block. Only OpenRouter's Claude surface accepts it;
// every other upstream rejects or ignores unknown content-part fields.
// claudePromptCacheKeyOf derives the cache key a Chat or Responses upstream
// reads from the session id Claude Code declares. Claude Code writes either a
// top-level metadata.session_id, a JSON object in metadata.user_id such as
// {"device_id":"...","session_id":"..."} (sometimes itself JSON-encoded as a
// string), or the older compound string
// user_<hash>_account_<uuid>_session_<uuid>. A plain user_id names a user, not
// one conversation, so it is not a cache key; a missing or unreadable session
// id leaves the key empty.
func claudePromptCacheKeyOf(metadata json.RawMessage) string {
	var fields map[string]json.RawMessage
	if len(metadata) == 0 || kitutil.Unmarshal(metadata, &fields) != nil {
		return ""
	}
	sessionId := claudeFieldString(fields["session_id"])
	if sessionId == "" {
		sessionId = claudeUserIdSession(fields["user_id"])
	}
	sessionId = strings.TrimSpace(sessionId)
	// The cache key is capped in bytes, but the cut lands on a character
	// boundary so a multi-byte session id never becomes invalid UTF-8.
	if len(sessionId) > 64 {
		sessionId = strings.ToValidUTF8(sessionId[:64], "")
	}
	return sessionId
}

// claudeUserIdSession answers the session id a user_id carries, in either of
// the two shapes Claude Code has written: a JSON object (or a JSON string
// holding one) with session_id, and the compound
// user_<hash>_account_<uuid>_session_<uuid> string, whose session id is the
// tail.
func claudeUserIdSession(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if kitutil.GetJsonType(raw) != "string" {
		var members map[string]json.RawMessage
		if kitutil.Unmarshal(raw, &members) != nil {
			return ""
		}
		return claudeFieldString(members["session_id"])
	}
	var value string
	if kitutil.Unmarshal(raw, &value) != nil {
		return ""
	}
	var members map[string]json.RawMessage
	if kitutil.Unmarshal([]byte(value), &members) == nil {
		if sessionId := claudeFieldString(members["session_id"]); sessionId != "" {
			return sessionId
		}
	}
	return claudeCompoundSessionId(value)
}

// claudeCompoundSessionId reads the tail of the compound user id. The marker
// is looked up from the right, because the hash and the account id may contain
// the same substring.
func claudeCompoundSessionId(value string) string {
	const marker = "_session_"
	index := strings.LastIndex(value, marker)
	if index < 0 {
		return ""
	}
	sessionId := strings.TrimSpace(value[index+len(marker):])
	if sessionId == "" || strings.ContainsAny(sessionId, " \t\r\n") {
		return ""
	}
	return sessionId
}

// claudeFieldString answers a JSON string member, or the empty string for any
// other shape.
func claudeFieldString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if kitutil.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

// claudePromptCacheKeyRaw is claudePromptCacheKeyOf in the raw form a Responses
// request carries; an absent key stays absent instead of becoming null.
func claudePromptCacheKeyRaw(metadata json.RawMessage) json.RawMessage {
	key := claudePromptCacheKeyOf(metadata)
	if key == "" {
		return nil
	}
	encoded, err := kitutil.Marshal(key)
	if err != nil {
		return nil
	}
	return encoded
}

func claudeCacheControlOrNil(openRouterClaude bool, cacheControl json.RawMessage) json.RawMessage {
	if !openRouterClaude || len(cacheControl) == 0 {
		return nil
	}
	return cacheControl
}

func ClaudeMessagesRequestToOpenAIChat(ctx context.Context, claudeRequest dto.ClaudeRequest, info convmeta.Meta) (*dto.GeneralOpenAIRequest, error) {
	openAIRequest := dto.GeneralOpenAIRequest{
		Model:          claudeRequest.Model,
		Temperature:    claudeRequest.Temperature,
		PromptCacheKey: claudePromptCacheKeyOf(claudeRequest.Metadata),
	}
	if claudeRequest.MaxTokens != nil {
		openAIRequest.MaxTokens = kitutil.GetPointer(*claudeRequest.MaxTokens)
	}
	if claudeRequest.TopP != nil {
		openAIRequest.TopP = kitutil.GetPointer(*claudeRequest.TopP)
	}
	if claudeRequest.TopK != nil {
		openAIRequest.TopK = kitutil.GetPointer(*claudeRequest.TopK)
	}
	if claudeRequest.Stream != nil {
		openAIRequest.Stream = kitutil.GetPointer(*claudeRequest.Stream)
	}
	reasoningIntent, effectiveEffort, err := claudeRequestReasoningIntent(ctx, &claudeRequest, info)
	if err != nil {
		return nil, reasoning.AsClientError(err)
	}

	isOpenRouter := convmeta.OptionsOf(info).OpenRouterDialect
	if isOpenRouter {
		if effort := claudeRequest.GetEfforts(); effort != "" {
			effortBytes, _ := kitutil.Marshal(effort)
			openAIRequest.Verbosity = effortBytes
		}
		if !reasoningIntent.IsEmpty() {
			var reasoningConfig openRouterRequestReasoning
			disabled := reasoningIntent.Mode == reasoning.ModeDisabled || reasoningIntent.Effort == reasoning.EffortNone
			enabled := !disabled
			reasoningConfig.Enabled = &enabled
			if enabled && reasoningIntent.BudgetTokens != nil && reasoningIntent.Mode != reasoning.ModeAdaptive {
				reasoningConfig = openRouterRequestReasoning{
					Enabled:   &enabled,
					MaxTokens: *reasoningIntent.BudgetTokens,
				}
			} else if enabled {
				reasoningConfig.Effort = string(reasoning.EffectiveEffort(reasoningIntent))
			}
			if reasoningIntent.IncludeThoughts != nil {
				reasoningConfig.Exclude = !*reasoningIntent.IncludeThoughts
			}
			reasoningJSON, err := kitutil.Marshal(reasoningConfig)
			if err != nil {
				return nil, fmt.Errorf("failed to marshal reasoning: %w", err)
			}
			openAIRequest.Reasoning = reasoningJSON
		}
	} else {
		if err := reasoning.ApplyToOpenAIChat(&openAIRequest, reasoningIntent); err != nil {
			return nil, reasoning.AsClientError(err)
		}
		if info != nil {
			// Keep the outgoing -thinking suffix so a cascaded downstream
			// new-api can recover reasoning intent from the model name. This
			// is an emission-side policy, not converter-side suffix parsing.
			thinkingSuffix := "-thinking"
			if strings.HasSuffix(info.GetOriginModelName(), thinkingSuffix) &&
				!strings.HasSuffix(openAIRequest.Model, thinkingSuffix) {
				openAIRequest.Model = openAIRequest.Model + thinkingSuffix
			}
		}
	}
	if info != nil && effectiveEffort != "" {
		info.SetReasoningEffort(string(effectiveEffort))
	}

	if len(claudeRequest.StopSequences) == 1 {
		openAIRequest.Stop = claudeRequest.StopSequences[0]
	} else if len(claudeRequest.StopSequences) > 1 {
		openAIRequest.Stop = claudeRequest.StopSequences
	}
	if info != nil && len(claudeRequest.StopSequences) > 0 {
		// The OpenAI answer names neither the matched sequence nor that one was
		// matched at all, so the response conversion reads them back from here.
		info.EnsureClaudeConvertInfo().RequestStopSequences = claudeRequest.StopSequences
	}

	// Most Chat upstreams reject cache_control on content parts as an unknown
	// field, so it crosses only for OpenRouter's Claude surface or a channel
	// whose operator turned cache_control_passthrough on.
	cacheControlPassthrough := (isOpenRouter && strings.HasPrefix(convmeta.UpstreamModelName(info), "anthropic/claude")) ||
		convmeta.CacheControlPassthroughOf(info)
	openAIRequest.ResponseFormat = claudeOutputFormatToChatResponseFormat(ctx, claudeRequest.OutputFormat)

	tools, _ := kitutil.Any2Type[[]dto.Tool](claudeRequest.Tools)
	openAITools := make([]dto.ToolCallRequest, 0)
	for _, claudeTool := range tools {
		openAITool := dto.ToolCallRequest{
			Type: "function",
			Function: dto.FunctionRequest{
				Name:        claudeTool.Name,
				Description: claudeTool.Description,
				Parameters:  claudeTool.InputSchema,
			},
		}
		openAITools = append(openAITools, openAITool)
	}
	openAIRequest.Tools = openAITools

	openAIMessages := make([]dto.Message, 0)
	if claudeRequest.System != nil {
		if claudeRequest.IsStringSystem() && claudeRequest.GetStringSystem() != "" {
			openAIMessage := dto.Message{
				Role: "system",
			}
			openAIMessage.SetStringContent(claudeRequest.GetStringSystem())
			openAIMessages = append(openAIMessages, openAIMessage)
		} else {
			systems := claudeRequest.ParseSystem()
			if len(systems) > 0 {
				openAIMessage := dto.Message{
					Role: "system",
				}
				if cacheControlPassthrough {
					systemMediaMessages := make([]dto.MediaContent, 0, len(systems))
					for _, system := range systems {
						message := dto.MediaContent{
							Type:         "text",
							Text:         system.GetText(),
							CacheControl: claudeCacheControlOrNil(cacheControlPassthrough, system.CacheControl),
						}
						systemMediaMessages = append(systemMediaMessages, message)
					}
					openAIMessage.SetMediaContent(systemMediaMessages)
				} else {
					// System blocks are separate instructions, not fragments of one
					// sentence: joining them without a separator would fuse the last
					// word of one block into the first word of the next.
					texts := make([]string, 0, len(systems))
					for _, system := range systems {
						if system.Text != nil {
							texts = append(texts, *system.Text)
						}
					}
					openAIMessage.SetStringContent(strings.Join(texts, "\n\n"))
				}
				openAIMessages = append(openAIMessages, openAIMessage)
			}
		}
	}

	type unnamedToolResult struct {
		index int
		id    string
	}
	toolNames := make(map[string]string)
	var unnamedToolResults []unnamedToolResult
	for messageIndex, claudeMessage := range claudeRequest.Messages {
		openAIMessage := dto.Message{
			Role: claudeMessage.Role,
		}
		if claudeMessage.IsStringContent() {
			openAIMessage.SetStringContent(claudeMessage.GetStringContent())
		} else {
			content, err := claudeMessage.ParseContent()
			if err != nil {
				return nil, err
			}
			var toolCalls []dto.ToolCallRequest
			mediaMessages := make([]dto.MediaContent, 0, len(content))

			for blockIndex, mediaMsg := range content {
				if _, exists := toolNames[mediaMsg.Id]; !exists {
					toolNames[mediaMsg.Id] = mediaMsg.Name
				}
				switch mediaMsg.Type {
				case "text", "input_text":
					message := dto.MediaContent{
						Type:         "text",
						Text:         mediaMsg.GetText(),
						CacheControl: claudeCacheControlOrNil(cacheControlPassthrough, mediaMsg.CacheControl),
					}
					mediaMessages = append(mediaMessages, message)
				case "image":
					url := claudeImageSourceURL(mediaMsg.Source)
					if url == "" {
						sourceType := ""
						if mediaMsg.Source != nil {
							sourceType = mediaMsg.Source.Type
						}
						convdiag.Add(ctx, types.ConversionDiagnostic{
							Code:     "unsupported_media_source",
							Path:     fmt.Sprintf("messages[%d].content[%d].source", messageIndex, blockIndex),
							Message:  fmt.Sprintf("OpenAI Chat Completions cannot reference a Claude image with source type %q; the image was omitted", sourceType),
							Severity: types.ConversionDiagnosticError,
						})
						continue
					}
					mediaMessages = append(mediaMessages, dto.MediaContent{
						Type:     "image_url",
						ImageUrl: &dto.MessageImageUrl{Url: url},
					})
				case "document":
					if mediaMsg.Source != nil && mediaMsg.Source.Type == "text" {
						// A plain-text document keeps its content as a Chat text part.
						mediaMessages = append(mediaMessages, dto.MediaContent{Type: "text", Text: kitutil.Interface2String(mediaMsg.Source.Data)})
						continue
					}
					if mediaMsg.Source == nil || mediaMsg.Source.Type != "base64" || mediaMsg.Source.MediaType != "application/pdf" {
						sourceType, mediaType := "", ""
						if mediaMsg.Source != nil {
							sourceType, mediaType = mediaMsg.Source.Type, mediaMsg.Source.MediaType
						}
						convdiag.Add(ctx, types.ConversionDiagnostic{
							Code:     "unsupported_media_source",
							Path:     fmt.Sprintf("messages[%d].content[%d].source", messageIndex, blockIndex),
							Message:  fmt.Sprintf("OpenAI Chat Completions carries only base64 PDF and plain-text documents, not a %q source of type %q; the document was omitted", sourceType, mediaType),
							Severity: types.ConversionDiagnosticError,
						})
						continue
					}
					mediaMessages = append(mediaMessages, dto.MediaContent{
						Type: dto.ContentTypeFile,
						File: &dto.MessageFile{
							FileName: "document.pdf",
							FileData: "data:application/pdf;base64," + kitutil.Interface2String(mediaMsg.Source.Data),
						},
					})
				case "tool_use":
					toolCall := dto.ToolCallRequest{
						ID:   mediaMsg.Id,
						Type: "function",
						Function: dto.FunctionRequest{
							Name:      mediaMsg.Name,
							Arguments: requestToJSONString(mediaMsg.Input),
						},
					}
					toolCalls = append(toolCalls, toolCall)
				case "tool_result":
					toolName := mediaMsg.Name
					if toolName == "" {
						unnamedToolResults = append(unnamedToolResults, unnamedToolResult{index: len(openAIMessages), id: mediaMsg.ToolUseId})
					}
					oaiToolMessage := dto.Message{
						Role:       "tool",
						Name:       &toolName,
						ToolCallId: mediaMsg.ToolUseId,
					}
					if mediaMsg.IsStringContent() {
						oaiToolMessage.SetStringContent(mediaMsg.GetStringContent())
					} else {
						content, media := claudeToolResultToChat(ctx, mediaMsg.ParseMediaContent(), fmt.Sprintf("messages[%d].content[%d].content", messageIndex, blockIndex))
						oaiToolMessage.SetStringContent(content)
						// A Chat tool message only carries text. Images from the tool result
						// join the user message this Claude message becomes, which lands right
						// after the tool batch and keeps the tool messages contiguous.
						mediaMessages = append(mediaMessages, media...)
					}
					openAIMessages = append(openAIMessages, oaiToolMessage)
				case "redacted_thinking":
					// Encrypted thinking state is protocol-native continuation
					// data with no Chat input form. Report it with the same code
					// and severity the Responses conversion uses, so both
					// targets describe the same loss to the caller and the
					// diagnostic reaches the consume log identically.
					convdiag.Add(ctx, types.ConversionDiagnostic{
						Code:     "continuation_state_lost",
						Path:     fmt.Sprintf("messages[%d].content[%d]", messageIndex, blockIndex),
						Message:  "Claude encrypted thinking state has no OpenAI Chat Completions input representation; the block was omitted",
						Severity: types.ConversionDiagnosticError,
					})
				default:
					// Chat has no part that can carry this block: a provider-hosted
					// tool block belongs to a Responses-only surface. Dropping it
					// silently would lose tool semantics without telling the caller.
					// Plain "thinking" also lands here on purpose. Carrying it in
					// message.reasoning_content is possible, but a thinking block
					// is signed state, and replaying it as ordinary reasoning text
					// loses the signature, so the loss is reported instead.
					convdiag.Add(ctx, types.ConversionDiagnostic{
						Code:     "unsupported_content_block",
						Path:     fmt.Sprintf("messages[%d].content[%d]", messageIndex, blockIndex),
						Message:  fmt.Sprintf("OpenAI Chat Completions input carries no Claude content block of type %q; the block was omitted", strings.TrimSpace(mediaMsg.Type)),
						Severity: types.ConversionDiagnosticWarning,
					})
				}
			}

			if len(toolCalls) > 0 {
				openAIMessage.SetToolCalls(toolCalls)
			}
			if len(mediaMessages) > 0 {
				openAIMessage.SetMediaContent(mediaMessages)
			}
		}
		if len(openAIMessage.ParseContent()) > 0 || len(openAIMessage.ToolCalls) > 0 {
			openAIMessages = append(openAIMessages, openAIMessage)
		}
	}
	for _, result := range unnamedToolResults {
		*openAIMessages[result.index].Name = toolNames[result.id]
	}

	openAIRequest.Messages = openAIMessages
	return &openAIRequest, nil
}

// claudeToolResultToChat maps a structured tool_result content array onto Chat Completions,
// where a tool message may only carry text. Text blocks stay on the tool message and image
// blocks come back in Chat shape for the caller to place on the following user message;
// stringifying them instead would hand base64 image data to the upstream text tokenizer.
// An image whose source has no Chat equivalent is dropped from those parts rather than
// aborting the whole array, so the readable text of the result survives. What happens to
// that image depends on the rest of the array, and the diagnostic says which: when some
// text or image survives, the bad image is omitted and reported as such; when nothing
// survives, the original blocks are stringified, so the image stays inside the JSON text
// and the diagnostic says the whole result was sent that way. Arrays holding any other
// block type keep the historical stringified form, which also carries the image inside
// the JSON text, and are reported the same way.
func claudeToolResultToChat(ctx context.Context, blocks []dto.ClaudeMediaMessage, path string) (string, []dto.MediaContent) {
	texts := make([]string, 0, len(blocks))
	media := make([]dto.MediaContent, 0, len(blocks))
	var omitted []string
	// A block type outside this mapping stringifies the whole result. The scan
	// still visits the remaining blocks so every image without a Chat part is
	// collected, wherever it sits relative to that block.
	var unsupported bool
	for _, block := range blocks {
		switch {
		case block.Type == "text" || block.Type == "input_text":
			if text := block.GetText(); text != "" {
				texts = append(texts, text)
			}
		case block.Type == "image":
			url := claudeImageSourceURL(block.Source)
			if url == "" {
				omitted = append(omitted, fmt.Sprintf("image with source type %q", claudeSourceType(block.Source)))
				continue
			}
			media = append(media, dto.MediaContent{Type: "image_url", ImageUrl: &dto.MessageImageUrl{Url: url}})
		default:
			unsupported = true
		}
	}
	if unsupported {
		// Text may or may not be present here, so the reason names only what
		// happened: the blocks travel as JSON text and carry the images inside it.
		reportChatToolResultImages(ctx, path, omitted, "no part represents it; the whole result was sent as JSON text, which keeps the original blocks")
		return requestToJSONString(blocks), nil
	}
	switch {
	case len(texts) == 0 && len(media) == 0:
		// Nothing usable survived, so the original blocks travel as JSON text. The
		// images without a Chat part are still inside that text, not omitted.
		reportChatToolResultImages(ctx, path, omitted, "no text survived; the whole result was sent as JSON text, which keeps the original blocks")
		return requestToJSONString(blocks), nil
	case len(texts) == 0:
		// Upstreams reject empty tool content; the images ride on the following user message.
		reportChatToolResultImages(ctx, path, omitted, "the image was omitted")
		return "[image]", media
	default:
		reportChatToolResultImages(ctx, path, omitted, "the image was omitted")
		return strings.Join(texts, "\n"), media
	}
}

// reportChatToolResultImages records which tool_result images had no Chat image
// part, and what became of them. The reason differs by outcome: an array with a
// surviving text or image part drops them, while an array with nothing left
// stringifies every block, so the images are still inside the JSON text.
func reportChatToolResultImages(ctx context.Context, path string, omitted []string, reason string) {
	if len(omitted) == 0 {
		return
	}
	convdiag.Add(ctx, types.ConversionDiagnostic{
		Code:     "unsupported_media_source",
		Path:     path + ".source",
		Message:  fmt.Sprintf("OpenAI Chat Completions cannot reference %s as an image part; %s", strings.Join(omitted, ", "), reason),
		Severity: types.ConversionDiagnosticError,
	})
}

// claudeImageSourceURL is the Chat image_url for a Claude image source: a data
// URL for base64 data or the URL of a url source. Other sources, such as Files
// API references, have no Chat equivalent and yield "".
func claudeImageSourceURL(source *dto.ClaudeMessageSource) string {
	if source == nil || source.Type == "file" {
		return ""
	}
	if source.Url != "" {
		return source.Url
	}
	data := kitutil.Interface2String(source.Data)
	if data == "" {
		return ""
	}
	return fmt.Sprintf("data:%s;base64,%s", source.MediaType, data)
}

// claudeOutputFormatToChatResponseFormat maps the deprecated Claude
// output_format field onto Chat Completions response_format. Claude carries
// {"type":"json_schema","schema":{...}} and optionally "name"/"strict";
// Chat expects the json_schema object to hold those nested under
// json_schema. A shape that cannot be read is reported and dropped rather
// than forwarded as a field the upstream would reject.
func claudeOutputFormatToChatResponseFormat(ctx context.Context, raw json.RawMessage) *dto.ResponseFormat {
	if len(raw) == 0 || kitutil.GetJsonType(raw) != "object" {
		return nil
	}
	var outputFormat map[string]json.RawMessage
	if err := kitutil.Unmarshal(raw, &outputFormat); err != nil {
		convdiag.Add(ctx, types.ConversionDiagnostic{
			Code:     "output_format_unreadable",
			Path:     "output_format",
			Message:  fmt.Sprintf("Claude output_format cannot be decoded and was dropped: %v", err),
			Severity: types.ConversionDiagnosticWarning,
		})
		return nil
	}
	formatType := strings.TrimSpace(kitutil.JsonRawMessageToString(outputFormat["type"]))
	if formatType == "" {
		return nil
	}
	if formatType != "json_schema" {
		// Only json_schema has a Chat equivalent; other formats, such as
		// Claude's grammar-based ones, are dropped with a diagnostic.
		convdiag.Add(ctx, types.ConversionDiagnostic{
			Code:     "output_format_unrepresentable",
			Path:     "output_format",
			Message:  fmt.Sprintf("OpenAI Chat Completions has no response_format equivalent for Claude output_format type %q; it was dropped", formatType),
			Severity: types.ConversionDiagnosticWarning,
		})
		return nil
	}

	jsonSchema := make(map[string]json.RawMessage, len(outputFormat))
	for key, value := range outputFormat {
		if key == "type" {
			continue
		}
		jsonSchema[key] = value
	}
	// Claude's output_config.format carries no name, but Chat's
	// response_format.json_schema requires one; an unnamed schema is rejected
	// by the upstream with "missing required parameter".
	if _, ok := jsonSchema["name"]; !ok {
		if name, err := kitutil.Marshal("output"); err == nil {
			jsonSchema["name"] = name
		}
	}
	schema, err := kitutil.Marshal(jsonSchema)
	if err != nil {
		return nil
	}
	return &dto.ResponseFormat{Type: "json_schema", JsonSchema: schema}
}

// claudeOutputFormatToResponsesText maps Claude output_format onto the Responses
// text.format object. Responses names the schema field "schema" inside format
// and takes an optional "name" and "strict", which matches Claude's own shape
// apart from dropping the deprecated envelope.
func claudeOutputFormatToResponsesText(ctx context.Context, raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || kitutil.GetJsonType(raw) != "object" {
		return nil
	}
	var outputFormat map[string]json.RawMessage
	if err := kitutil.Unmarshal(raw, &outputFormat); err != nil {
		convdiag.Add(ctx, types.ConversionDiagnostic{
			Code:     "output_format_unreadable",
			Path:     "output_format",
			Message:  fmt.Sprintf("Claude output_format cannot be decoded and was dropped: %v", err),
			Severity: types.ConversionDiagnosticWarning,
		})
		return nil
	}
	formatType := strings.TrimSpace(kitutil.JsonRawMessageToString(outputFormat["type"]))
	if formatType == "" {
		return nil
	}
	if formatType != "json_schema" {
		convdiag.Add(ctx, types.ConversionDiagnostic{
			Code:     "output_format_unrepresentable",
			Path:     "output_format",
			Message:  fmt.Sprintf("OpenAI Responses text.format has no equivalent for Claude output_format type %q; it was dropped", formatType),
			Severity: types.ConversionDiagnosticWarning,
		})
		return nil
	}
	format := make(map[string]json.RawMessage, len(outputFormat))
	for key, value := range outputFormat {
		format[key] = value
	}
	if _, ok := format["name"]; !ok {
		if name, err := kitutil.Marshal("output"); err == nil {
			format["name"] = name
		}
	}
	text, err := kitutil.Marshal(map[string]any{"format": format})
	if err != nil {
		return nil
	}
	return text
}

func requestToJSONString(v any) string {
	b, err := kitutil.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
