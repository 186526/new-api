package relay

import (
	"encoding/json"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relay/channel/antigravity"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/relayconvert/convmeta"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// deriveFingerprint reads the conversation's opening text the way the
// Antigravity adaptor will read it, by construction: it converts the
// pre-eviction request with the converter the adaptor runs and walks the result
// with the adaptor's own function. Reading the inbound shape by inspection kept
// disagreeing with the converter — an image-only turn, a Claude string content,
// a markdown data URL, a roleless Responses item — so the carried value is
// taken from the converted request rather than re-derived from the wire shape.
//
// The conversion runs on a copy of the request through a standalone convmeta.Meta,
// so it cannot mutate the request this attempt sends or record conversion
// diagnostics against the real session. It only runs on a pass that retired
// images and only for an Antigravity channel, so an ordinary request pays
// nothing. A converter failure falls back to the by-shape readers below.
//
// The channel this pass targets is read from the gin context: the distributor
// publishes it before the attempt loop, while RelayInfo.ChannelMeta is attached
// later by the handler's InitChannelMeta. Reading ChannelMeta here would find nil
// on every production path and never convert.
//
// A remote image URL is fetched here through the gin context's file cache, so
// the conversion that actually sends the request reuses that download instead of
// fetching it twice.
func deriveFingerprint(c *gin.Context, info *relaycommon.RelayInfo, format types.RelayFormat) *string {
	fingerprint := conversationFingerprint(format, info.Request)
	// Only an Antigravity attempt reads the carried value, so only there is the
	// extra conversion worth its cost. A later attempt on an Antigravity
	// channel after a first attempt on another type still gets the by-shape
	// value, which is what that attempt would otherwise read from the evicted
	// body.
	if channelTypeForAttempt(c, info) == constant.ChannelTypeAntigravity {
		if derived, ok := convertedFingerprint(c, info, format); ok {
			fingerprint = derived
		}
	}
	return &fingerprint
}

// channelTypeForAttempt is the type of the channel this attempt was routed to.
// The distributor fills the context key before the attempt loop, and the
// handler copies it into ChannelMeta afterwards, so the context answers for
// both the prepass and the adaptor.
func channelTypeForAttempt(c *gin.Context, info *relaycommon.RelayInfo) int {
	if info.HasChannelMeta() {
		return info.GetChannelType()
	}
	return common.GetContextKeyInt(c, constant.ContextKeyChannelType)
}

// convertedFingerprint converts a copy of the request to Gemini and reads it
// with the adaptor's walk. It reports false when the request cannot be
// converted, leaving the caller on the by-shape reader.
func convertedFingerprint(c *gin.Context, info *relaycommon.RelayInfo, format types.RelayFormat) (string, bool) {
	if format == types.RelayFormatGemini {
		request, ok := info.Request.(*dto.GeminiChatRequest)
		if !ok {
			return "", false
		}
		return antigravity.ConversationFingerprint(request), true
	}
	source := requestCopy(info.Request)
	if source == nil {
		return "", false
	}
	result, err := relayconvert.ConvertRequest(c, standaloneMeta(c, info), types.RelayFormatGemini, source)
	if err != nil {
		return "", false
	}
	converted, ok := result.Value.(*dto.GeminiChatRequest)
	if !ok {
		return "", false
	}
	return antigravity.ConversationFingerprint(converted), true
}

// requestCopy returns an independent copy of the parsed request for the
// derivation to convert, because a converter rewrites the request it is given.
func requestCopy(request dto.Request) any {
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		copied, err := common.DeepCopy(typed)
		if err != nil {
			return nil
		}
		return copied
	case *dto.OpenAIResponsesRequest:
		copied, err := common.DeepCopy(typed)
		if err != nil {
			return nil
		}
		return copied
	case *dto.ClaudeRequest:
		copied, err := common.DeepCopy(typed)
		if err != nil {
			return nil
		}
		return copied
	}
	return nil
}

// standaloneMeta is the converter's view of this session for the derivation:
// the channel facts it reads, without the mutable session state a real
// conversion writes back (Responses tool state, conversion chain, reasoning
// effort). Channel identity comes from the gin context on the prepass path,
// where ChannelMeta is not attached yet, so the derivation sees the same
// channel the adaptor will convert for.
func standaloneMeta(c *gin.Context, info *relaycommon.RelayInfo) *convmeta.Values {
	channelType := channelTypeForAttempt(c, info)
	var otherSettings dto.ChannelOtherSettings
	hasOtherSettings := false
	if info.HasChannelMeta() {
		otherSettings, hasOtherSettings = info.ChannelOtherSettings, true
	} else {
		otherSettings, hasOtherSettings = common.GetContextKeyType[dto.ChannelOtherSettings](c, constant.ContextKeyChannelOtherSetting)
	}
	upstreamModel := info.GetUpstreamModelName()
	if upstreamModel == "" {
		upstreamModel = common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	}
	return &convmeta.Values{
		OriginModelName:      info.GetOriginModelName(),
		UpstreamModelName:    upstreamModel,
		ChannelMetaAttached:  channelType != 0,
		ChannelID:            channelIDForAttempt(c, info),
		ChannelType:          channelType,
		IsStream:             info.GetIsStream(),
		ReasoningEffort:      info.GetReasoningEffort(),
		ReasoningConversion:  info.ReasoningState(),
		EstimatePromptTokens: info.GetEstimatePromptTokens(),
		// Built here rather than through info.ConvOptions(): that caches its
		// snapshot on the session, and at prepass time it would cache one
		// rendered for the zero channel type, which the real conversion would
		// then reuse.
		Options: relaycommon.ConvOptionsFor(channelType, otherSettings, hasOtherSettings),
	}
}

// channelIDForAttempt is the selected channel's id, from ChannelMeta when the
// handler has attached it and from the context key before that.
func channelIDForAttempt(c *gin.Context, info *relaycommon.RelayInfo) int {
	if info.HasChannelMeta() {
		return info.GetChannelID()
	}
	return common.GetContextKeyInt(c, constant.ContextKeyChannelId)
}

// conversationFingerprint is the best-effort fallback for deriveFingerprint
// when the request cannot be converted. It walks the inbound shape directly
// (relay/channel/antigravity/request.go conversationFingerprint): every
// user-role turn in order, skipped when it carries no text, and the first
// non-empty text of any user turn. It is not extended to cover shapes the
// converter handles differently; the derivation above is the source of truth.
func conversationFingerprint(format types.RelayFormat, request dto.Request) string {
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if format != types.RelayFormatOpenAI {
			return ""
		}
		return firstChatUserText(typed)
	case *dto.OpenAIResponsesRequest:
		if format != types.RelayFormatOpenAIResponses {
			return ""
		}
		return firstResponsesUserText(typed)
	case *dto.ClaudeRequest:
		if format != types.RelayFormatClaude {
			return ""
		}
		return firstClaudeUserText(typed)
	case *dto.GeminiChatRequest:
		if format != types.RelayFormatGemini {
			return ""
		}
		return firstGeminiUserText(typed)
	}
	return ""
}

func firstChatUserText(request *dto.GeneralOpenAIRequest) string {
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		for _, part := range message.ParseContent() {
			if part.Type == dto.ContentTypeText && part.Text != "" {
				return part.Text
			}
		}
	}
	return ""
}

// firstResponsesUserText walks the input items rather than ParseInput, which
// flattens every item and drops the role that tells a user turn from the tool
// output that follows it. An item without a role is read as user when it is a
// message, because that is the role the converter gives it: the field is
// required by the Responses API, but the gateway accepts and converts a message
// that omits it, and the carried value has to match what the adaptor reads.
func firstResponsesUserText(request *dto.OpenAIResponsesRequest) string {
	if request.Input == nil {
		return ""
	}
	if kitutil.GetJsonType(request.Input) == "string" {
		var text string
		_ = kitutil.Unmarshal(request.Input, &text)
		return text
	}
	var inputs []dto.Input
	if err := kitutil.Unmarshal(request.Input, &inputs); err != nil {
		return ""
	}
	for _, input := range inputs {
		if !responsesItemIsUser(input) {
			continue
		}
		for _, text := range responsesUserText(input.Content) {
			if text != "" {
				return text
			}
		}
	}
	return ""
}

// responsesItemIsUser reports whether one Responses input item is a turn the
// converter sends as a user content. A roleless message defaults to user there.
func responsesItemIsUser(input dto.Input) bool {
	if input.Role == "user" {
		return true
	}
	return input.Role == "" && input.Type == "message"
}

func responsesUserText(content json.RawMessage) []string {
	if len(content) == 0 {
		return nil
	}
	if kitutil.GetJsonType(content) == "string" {
		var text string
		_ = kitutil.Unmarshal(content, &text)
		return []string{text}
	}
	var parts []dto.MediaInput
	if err := kitutil.Unmarshal(content, &parts); err != nil {
		return nil
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if part.Type == "input_text" || part.Type == "output_text" {
			texts = append(texts, part.Text)
		}
	}
	return texts
}

// firstClaudeUserText reads a Claude user turn written as a plain string as well
// as one written as content blocks; the converter turns a string into a text
// part, so it is text the adaptor reads and the walk cannot skip it.
func firstClaudeUserText(request *dto.ClaudeRequest) string {
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		if message.IsStringContent() {
			if text := message.GetStringContent(); text != "" {
				return text
			}
			continue
		}
		blocks, err := message.ParseContent()
		if err != nil {
			continue
		}
		for _, block := range blocks {
			if block.Type == dto.ContentTypeText && block.Text != nil && *block.Text != "" {
				return *block.Text
			}
		}
	}
	return ""
}

func firstGeminiUserText(request *dto.GeminiChatRequest) string {
	for _, content := range request.Contents {
		if content.Role != "user" && content.Role != "" {
			continue
		}
		for _, part := range content.Parts {
			if part.Text != "" {
				return part.Text
			}
		}
	}
	return ""
}
