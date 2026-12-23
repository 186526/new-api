package geminichat

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/jsonutil"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/sanitize"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func GeminiGenerateContentRequestToOpenAIChat(ctx context.Context, geminiRequest *dto.GeminiChatRequest, info convmeta.Meta) (*dto.GeneralOpenAIRequest, error) {
	modelName := ""
	isStream := false
	if info != nil {
		isStream = info.GetIsStream()
	}
	modelName = convmeta.UpstreamModelName(info)
	openaiRequest := &dto.GeneralOpenAIRequest{
		Model:  modelName,
		Stream: kitutil.GetPointer(isStream),
	}
	sourceModelName := modelName
	if info != nil && info.GetOriginModelName() != "" {
		sourceModelName = info.GetOriginModelName()
	}
	opts := convmeta.OptionsOf(info)
	preserveSuffix := opts.ShouldPreserveThinkingSuffix(sourceModelName)
	// Capability lookups need the unsuffixed Gemini model the client addressed.
	// The host already folded any alias into ReasoningState; mirror its parser
	// so gemini-pro-latest-thinking still resolves to gemini-pro-latest.
	baseSourceModel := sourceModelName
	if !preserveSuffix {
		baseSourceModel = reasoning.ParseModelModifiers(sourceModelName).Base
		if base, _, found, err := reasoning.ParseGeminiModelSuffix(baseSourceModel, opts.Gemini.ThinkingAdapterEnabled); err == nil && found {
			baseSourceModel = base
		}
	}
	if baseSourceModel != "" && geminiRequest.GenerationConfig.ThinkingConfig != nil {
		_, diagnostics, err := reasoning.NormalizeGeminiThinkingConfig(baseSourceModel, &geminiRequest.GenerationConfig)
		if err != nil {
			return nil, reasoning.AsClientError(err)
		}
		convdiag.Add(ctx, diagnostics...)
	}
	reasoningIntent, diagnostics, err := reasoning.FromGemini(geminiRequest)
	if err != nil {
		return nil, reasoning.AsClientError(err)
	}
	convdiag.Add(ctx, diagnostics...)
	if !preserveSuffix {
		if suffix := reasoning.IntentFromState(convmeta.ReasoningStateOf(info)); !suffix.IsEmpty() {
			reasoningIntent, diagnostics, err = reasoning.MergeExplicitAndSuffix(reasoningIntent, suffix, sourceModelName)
			if err != nil {
				return nil, reasoning.AsClientError(err)
			}
			convdiag.Add(ctx, diagnostics...)
		}
	}
	reasoningIntent = reasoning.ResolveGeminiDefault(baseSourceModel, reasoningIntent)
	effectiveEffort := reasoning.EffectiveEffort(reasoningIntent)
	if err := reasoning.ApplyToOpenAIChat(openaiRequest, reasoningIntent); err != nil {
		return nil, reasoning.AsClientError(err)
	}
	if effectiveEffort != "" && info != nil {
		info.SetReasoningEffort(string(effectiveEffort))
	}

	callHistory := newGeminiFunctionCallHistory(geminiRequest.Contents)
	var messages []dto.Message
	for contentIndex, content := range geminiRequest.Contents {
		message := dto.Message{
			Role: convertGeminiRoleToOpenAI(content.Role),
		}

		var mediaContents []dto.MediaContent
		var toolCalls []dto.ToolCallRequest
		var reasoningTexts []string
		for partIndex, part := range content.Parts {
			if part.Text != "" {
				if part.Thought {
					reasoningTexts = append(reasoningTexts, part.Text)
					continue
				}
				mediaContent := dto.MediaContent{
					Type: "text",
					Text: part.Text,
				}
				mediaContents = append(mediaContents, mediaContent)
			} else if part.InlineData != nil || part.FileData != nil {
				mediaContent, reason := geminiMediaToChatContent(part.InlineData, part.FileData)
				if reason != "" {
					kind := "inlineData"
					if part.InlineData == nil {
						kind = "fileData"
					}
					convdiag.Add(ctx, types.ConversionDiagnostic{
						Code:     "unsupported_media_type",
						Path:     fmt.Sprintf("contents[%d].parts[%d].%s", contentIndex, partIndex, kind),
						Message:  reason + "; the part was omitted",
						Severity: types.ConversionDiagnosticError,
					})
					continue
				}
				mediaContents = append(mediaContents, mediaContent)
			} else if part.FunctionCall != nil {
				toolCall := dto.ToolCallRequest{
					ID:   callHistory.add(part.FunctionCall),
					Type: "function",
					Function: dto.FunctionRequest{
						Name:      part.FunctionCall.FunctionName,
						Arguments: jsonutil.ToJSONString(part.FunctionCall.Arguments),
					},
				}
				toolCalls = append(toolCalls, toolCall)
			} else if part.FunctionResponse != nil {
				callID, matched := callHistory.match(part.FunctionResponse)
				if !matched {
					// Chat requires every tool message's tool_call_id to name a
					// call in a preceding assistant message. A result with no
					// such call would 400, so it goes out as user text and the
					// loss is reported.
					convdiag.Add(ctx, types.ConversionDiagnostic{
						Code:     "function_response_without_call",
						Path:     fmt.Sprintf("contents[%d].parts[%d].functionResponse", contentIndex, partIndex),
						Message:  fmt.Sprintf("function response %q has no matching function call; it was sent as user text", part.FunctionResponse.Name),
						Severity: types.ConversionDiagnosticWarning,
					})
					orphan := dto.Message{Role: "user"}
					orphan.SetStringContent(jsonutil.ToJSONString(part.FunctionResponse.Response))
					messages = append(messages, orphan)
					continue
				}
				toolMessage := dto.Message{
					Role:       "tool",
					ToolCallId: callID,
				}
				toolMessage.SetStringContent(jsonutil.ToJSONString(part.FunctionResponse.Response))
				messages = append(messages, toolMessage)
			}
		}

		if len(toolCalls) > 0 {
			message.SetToolCalls(toolCalls)
		}
		if len(mediaContents) == 1 && mediaContents[0].Type == "text" {
			message.Content = mediaContents[0].Text
		} else if len(mediaContents) > 0 {
			message.SetMediaContent(mediaContents)
		}
		if len(reasoningTexts) > 0 {
			reasoningContent := strings.Join(reasoningTexts, "\n")
			message.ReasoningContent = &reasoningContent
		}

		if len(message.ParseContent()) > 0 || len(message.ToolCalls) > 0 || message.ReasoningContent != nil {
			messages = append(messages, message)
		}
	}

	// A function call Gemini never received a response for reaches Chat as an
	// assistant tool_calls entry with no tool message behind it, which a strict
	// upstream answers with 400. The shared repair writes the missing result;
	// an unmatched response was already turned into user text above.
	pairedMessages, err := sanitize.ChatMessages(ctx, messages)
	if err != nil {
		return nil, err
	}
	openaiRequest.Messages = pairedMessages

	if geminiRequest.GenerationConfig.Temperature != nil {
		openaiRequest.Temperature = geminiRequest.GenerationConfig.Temperature
	}
	if geminiRequest.GenerationConfig.TopP != nil {
		openaiRequest.TopP = kitutil.GetPointer(*geminiRequest.GenerationConfig.TopP)
	}
	if geminiRequest.GenerationConfig.TopK != nil {
		openaiRequest.TopK = kitutil.GetPointer(int(*geminiRequest.GenerationConfig.TopK))
	}
	if geminiRequest.GenerationConfig.MaxOutputTokens != nil {
		openaiRequest.MaxTokens = kitutil.GetPointer(*geminiRequest.GenerationConfig.MaxOutputTokens)
	}
	if len(geminiRequest.GenerationConfig.StopSequences) > 0 {
		stopSequences := geminiRequest.GenerationConfig.StopSequences
		if len(stopSequences) > openAIChatStopLimit {
			stopSequences = stopSequences[:openAIChatStopLimit]
		}
		openaiRequest.Stop = stopSequences
		if dropped := len(geminiRequest.GenerationConfig.StopSequences) - len(stopSequences); dropped > 0 {
			convdiag.Add(ctx, types.ConversionDiagnostic{
				Code:     "stop_sequences_truncated",
				Path:     "generationConfig.stopSequences",
				Message:  fmt.Sprintf("Chat Completions carries at most %d stop sequences; %d were dropped", openAIChatStopLimit, dropped),
				Severity: types.ConversionDiagnosticWarning,
			})
		}
	}
	if geminiRequest.GenerationConfig.CandidateCount != nil {
		openaiRequest.N = kitutil.GetPointer(*geminiRequest.GenerationConfig.CandidateCount)
	}
	jsonObjectOnly, err := applyStructuredOutput(ctx, geminiRequest, openaiRequest)
	if err != nil {
		return nil, err
	}

	if len(geminiRequest.GetTools()) > 0 {
		var tools []dto.ToolCallRequest
		for _, tool := range geminiRequest.GetTools() {
			if tool.FunctionDeclarations == nil {
				continue
			}
			functionDeclarations, err := kitutil.Any2Type[[]dto.FunctionRequest](tool.FunctionDeclarations)
			if err != nil {
				kitutil.LogSystemError(fmt.Sprintf("failed to parse gemini function declarations: %v (type=%T)", err, tool.FunctionDeclarations))
				continue
			}
			for _, function := range functionDeclarations {
				openAITool := dto.ToolCallRequest{
					Type: "function",
					Function: dto.FunctionRequest{
						Name:        function.Name,
						Description: function.Description,
						Parameters:  function.Parameters,
					},
				}
				tools = append(tools, openAITool)
			}
		}
		if len(tools) > 0 {
			openaiRequest.Tools = tools
		}
	}

	systemText := ""
	hasSystemMessage := geminiRequest.SystemInstructions != nil
	if hasSystemMessage {
		systemText = extractTextFromGeminiParts(geminiRequest.SystemInstructions.Parts)
	}
	if jsonObjectOnly {
		// Chat's json_object only constrains the document, not its shape and not
		// its subject, so an upstream left to choose answers with whatever JSON
		// is plausible: the echoed conversation, {"text": ...}, or {}. Gemini's
		// application/json means the model answers the user in JSON, so the
		// instruction states that and leaves the answer shape to the model. It
		// constrains the answer only; a request that also declares tools can
		// still call them, as Gemini 3 allows.
		if systemText != "" {
			systemText = "\n" + systemText
		}
		systemText = jsonOutputInstruction + systemText
		hasSystemMessage = true
	}
	if hasSystemMessage {
		systemMessage := dto.Message{
			Role:    "system",
			Content: systemText,
		}
		openaiRequest.Messages = append([]dto.Message{systemMessage}, openaiRequest.Messages...)
	}

	return openaiRequest, nil
}

// jsonOutputInstruction is the instruction prepended to the system message of a
// schema-less application/json request. Gemini's mime type asks that the model
// answer in JSON; without a schema nothing else says so, and an upstream left to
// choose answers with whatever document is plausible.
const jsonOutputInstruction = `Answer the user's latest message with a single valid JSON document. The document holds your answer to that message; never restate the conversation.`

// openAIChatStopLimit is the most stop sequences Chat Completions defines.
const openAIChatStopLimit = 4

// applyStructuredOutput carries Gemini's structured-output configuration onto
// the Chat request and reports whether the request ended up as Chat's
// schema-less json_object mode. An application/json mime type with a schema
// becomes json_schema, which already tells the model which document to write;
// without one it becomes json_object, which does not, and the caller adds the
// instruction that makes the model answer in JSON. responseJsonSchema wins over
// responseSchema when both are present: it carries the client's exact JSON
// Schema, and the model fills the properties in that order, so the bytes are
// not re-encoded. Every type is passed to the upstream in the lowercase
// spelling JSON Schema defines, because Gemini's typed Schema uses an uppercase
// enum the upstream rejects. The fields Chat Completions has no equivalent for
// are reported rather than dropped silently.
func applyStructuredOutput(ctx context.Context, geminiRequest *dto.GeminiChatRequest, openaiRequest *dto.GeneralOpenAIRequest) (bool, error) {
	config := geminiRequest.GenerationConfig
	// Checked before the mime-type gate: responseModalities narrows what the
	// model may return whether or not the client also asked for JSON, so a
	// non-text request must be reported either way.
	if len(config.ResponseModalities) > 0 {
		modalities := make([]string, 0, len(config.ResponseModalities))
		onlyText := true
		for _, modality := range config.ResponseModalities {
			trimmed := strings.ToUpper(strings.TrimSpace(modality))
			if trimmed == "" {
				continue
			}
			modalities = append(modalities, trimmed)
			if trimmed != "TEXT" {
				onlyText = false
			}
		}
		if !onlyText {
			convdiag.Add(ctx, types.ConversionDiagnostic{
				Code:     "unsupported_response_modalities",
				Path:     "generationConfig.responseModalities",
				Message:  fmt.Sprintf("Chat Completions cannot request response modalities %s; the request stays text-only", strings.Join(modalities, ", ")),
				Severity: types.ConversionDiagnosticWarning,
			})
		}
	}
	if !strings.EqualFold(strings.TrimSpace(config.ResponseMimeType), "application/json") {
		return false, nil
	}
	rawSchema := config.ResponseJsonSchema
	schemaPath := "generationConfig.responseJsonSchema"
	if len(rawSchema) == 0 {
		rawSchema = config.RawResponseSchema
		schemaPath = "generationConfig.responseSchema"
	}
	if len(rawSchema) == 0 {
		encoded, err := kitutil.Marshal(config.ResponseSchema)
		if err != nil {
			convdiag.Add(ctx, types.ConversionDiagnostic{
				Code:     "unsupported_response_schema",
				Path:     schemaPath,
				Message:  fmt.Sprintf("the response schema could not be re-encoded: %s", err.Error()),
				Severity: types.ConversionDiagnosticWarning,
			})
			openaiRequest.ResponseFormat = &dto.ResponseFormat{Type: "json_object"}
			return true, nil
		}
		rawSchema = encoded
	}
	if len(rawSchema) == 0 || string(rawSchema) == "null" {
		openaiRequest.ResponseFormat = &dto.ResponseFormat{Type: "json_object"}
		return true, nil
	}
	normalizedSchema, err := dto.NormalizeGeminiResponseSchemaTypes(rawSchema)
	if err != nil {
		// The schema is the client's own bytes on this lane: it is either the
		// responseJsonSchema member or the responseSchema member this function
		// re-encodes, and no host code writes either before the converter runs.
		// A schema the walker cannot read is therefore the client's request, so
		// it is marked here rather than at the call site. This is the function's
		// only error exit: the marshal failure above this marker and the one
		// below it are host-side re-encodes that record a warning, fall back to
		// json_object and return true, nil, so they yield no error to mark.
		return false, reasoning.AsClientError(fmt.Errorf("%s: %w", schemaPath, err))
	}
	jsonSchema, err := kitutil.Marshal(dto.FormatJsonSchema{Name: "response", Schema: normalizedSchema})
	if err != nil {
		convdiag.Add(ctx, types.ConversionDiagnostic{
			Code:     "unsupported_response_schema",
			Path:     schemaPath,
			Message:  fmt.Sprintf("the response schema could not be wrapped for json_schema: %s", err.Error()),
			Severity: types.ConversionDiagnosticWarning,
		})
		openaiRequest.ResponseFormat = &dto.ResponseFormat{Type: "json_object"}
		return true, nil
	}
	openaiRequest.ResponseFormat = &dto.ResponseFormat{Type: "json_schema", JsonSchema: jsonSchema}
	return false, nil
}

// chatImageMediaTypes are the image formats Chat Completions accepts.
var chatImageMediaTypes = map[string]struct{}{
	"image/png":  {},
	"image/jpeg": {},
	"image/webp": {},
	"image/gif":  {},
}

// geminiMediaToChatContent maps Gemini inlineData or fileData onto the Chat
// content part for its MIME type: PNG, JPEG, WebP, or GIF images inline or by
// URL, PDF as an inline file, text files as text, and WAV or MP3 as inline
// audio. Whether the model accepts the part is left to the upstream. A
// non-empty reason means the media has no Chat content part.
func geminiMediaToChatContent(inlineData *dto.GeminiInlineData, fileData *dto.GeminiFileData) (dto.MediaContent, string) {
	if inlineData == nil {
		mimeType := strings.ToLower(strings.TrimSpace(fileData.MimeType))
		if mimeType == "image/jpg" {
			mimeType = "image/jpeg"
		}
		if _, supported := chatImageMediaTypes[mimeType]; mimeType != "" && !supported {
			return dto.MediaContent{}, fmt.Sprintf("Chat Completions content cannot reference a Gemini file of MIME type %q", fileData.MimeType)
		}
		return dto.MediaContent{
			Type:     dto.ContentTypeImageURL,
			ImageUrl: &dto.MessageImageUrl{Url: fileData.FileUri, Detail: "auto", MimeType: mimeType},
		}, ""
	}
	mimeType := strings.ToLower(strings.TrimSpace(inlineData.MimeType))
	if mimeType == "image/jpg" {
		mimeType = "image/jpeg"
	}
	if _, supported := chatImageMediaTypes[mimeType]; supported {
		return dto.MediaContent{
			Type:     dto.ContentTypeImageURL,
			ImageUrl: &dto.MessageImageUrl{Url: fmt.Sprintf("data:%s;base64,%s", mimeType, inlineData.Data), Detail: "auto", MimeType: mimeType},
		}, ""
	}
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return dto.MediaContent{}, fmt.Sprintf("Chat Completions content accepts only PNG, JPEG, WebP, and GIF images, not %q", inlineData.MimeType)
	case mimeType == "application/pdf":
		return dto.MediaContent{
			Type: dto.ContentTypeFile,
			File: &dto.MessageFile{FileName: "document.pdf", FileData: "data:application/pdf;base64," + inlineData.Data},
		}, ""
	case relaymedia.IsTextMimeType(mimeType):
		text, ok := relaymedia.DecodeText(inlineData.Data)
		if !ok {
			return dto.MediaContent{}, fmt.Sprintf("Gemini inlineData of MIME type %q could not be decoded as UTF-8 text", inlineData.MimeType)
		}
		return dto.MediaContent{Type: dto.ContentTypeText, Text: text}, ""
	case mimeType == "audio/wav" || mimeType == "audio/x-wav" || mimeType == "audio/wave":
		return dto.MediaContent{
			Type:       dto.ContentTypeInputAudio,
			InputAudio: &dto.MessageInputAudio{Data: inlineData.Data, Format: "wav"},
		}, ""
	case mimeType == "audio/mp3" || mimeType == "audio/mpeg":
		return dto.MediaContent{
			Type:       dto.ContentTypeInputAudio,
			InputAudio: &dto.MessageInputAudio{Data: inlineData.Data, Format: "mp3"},
		}, ""
	}
	return dto.MediaContent{}, fmt.Sprintf("Gemini inlineData of MIME type %q has no Chat Completions content part", inlineData.MimeType)
}

type geminiPendingFunctionCall struct {
	id   string
	name string
}

// geminiFunctionCallHistory keeps legacy Gemini histories without call IDs
// correlated across content boundaries. Named matching permits results for
// different parallel functions to arrive out of order; same-name calls use
// their original call order because old payloads contain no stronger identity.
type geminiFunctionCallHistory struct {
	// reservedIDs holds the IDs of function calls already written out, so a
	// generated fallback ID never repeats one the client labelled.
	reservedIDs map[string]struct{}
	pending     []geminiPendingFunctionCall
	nextID      int
}

func newGeminiFunctionCallHistory(contents []dto.GeminiChatContent) *geminiFunctionCallHistory {
	history := &geminiFunctionCallHistory{
		reservedIDs: make(map[string]struct{}),
		nextID:      1,
	}
	for _, content := range contents {
		for _, part := range content.Parts {
			// A function response's own ID stays out: reserving it would let
			// an orphan response match itself and produce a tool message that
			// names no call.
			if part.FunctionCall != nil && part.FunctionCall.ID != "" {
				history.reservedIDs[part.FunctionCall.ID] = struct{}{}
			}
		}
	}
	return history
}

func (h *geminiFunctionCallHistory) add(call *dto.FunctionCall) string {
	id := call.ID
	if id == "" {
		id = h.newFallbackID()
	}
	h.pending = append(h.pending, geminiPendingFunctionCall{id: id, name: call.FunctionName})
	return id
}

// match returns the call ID a function response answers, and whether any call
// answers it. Only a call this history actually emitted and has not consumed
// yet can answer: a response naming an ID no emitted call carries, naming no
// remaining call, or naming a call that appears later in contents is
// unmatched, and the caller has to avoid a tool message whose tool_call_id
// points at nothing.
func (h *geminiFunctionCallHistory) match(response *dto.GeminiFunctionResponse) (id string, matched bool) {
	if id := kitutil.JsonRawMessageToString(response.ID); id != "" {
		if h.removePendingByID(id) {
			return id, true
		}
		return "", false
	}

	for i, call := range h.pending {
		if response.Name != "" && call.name != response.Name {
			continue
		}
		h.pending = append(h.pending[:i], h.pending[i+1:]...)
		return call.id, true
	}
	return "", false
}

func (h *geminiFunctionCallHistory) removePendingByID(id string) bool {
	for i, call := range h.pending {
		if call.id != id {
			continue
		}
		h.pending = append(h.pending[:i], h.pending[i+1:]...)
		return true
	}
	return false
}

func (h *geminiFunctionCallHistory) newFallbackID() string {
	for {
		id := fmt.Sprintf("call_%d", h.nextID)
		h.nextID++
		if _, exists := h.reservedIDs[id]; exists {
			continue
		}
		h.reservedIDs[id] = struct{}{}
		return id
	}
}

func convertGeminiRoleToOpenAI(geminiRole string) string {
	switch geminiRole {
	case "user":
		return "user"
	case "model":
		return "assistant"
	case "function":
		return "function"
	default:
		return "user"
	}
}

func extractTextFromGeminiParts(parts []dto.GeminiPart) string {
	texts := make([]string, 0)
	for _, part := range parts {
		if part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}
