package common

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
)

func (info *RelayInfo) InitRequestConversionChain() {
	if info == nil {
		return
	}
	if len(info.RequestConversionChain) > 0 {
		return
	}
	if info.RelayFormat == "" {
		return
	}
	info.RequestConversionChain = []types.RelayFormat{info.RelayFormat}
}

func (info *RelayInfo) AppendRequestConversion(format types.RelayFormat) {
	if info == nil {
		return
	}
	if format == "" {
		return
	}
	if len(info.RequestConversionChain) == 0 {
		info.RequestConversionChain = []types.RelayFormat{format}
		return
	}
	last := info.RequestConversionChain[len(info.RequestConversionChain)-1]
	if last == format {
		return
	}
	info.RequestConversionChain = append(info.RequestConversionChain, format)
}

func (info *RelayInfo) GetFinalRequestRelayFormat() types.RelayFormat {
	if info == nil {
		return ""
	}
	if info.FinalRequestRelayFormat != "" {
		return info.FinalRequestRelayFormat
	}
	if n := len(info.RequestConversionChain); n > 0 {
		return info.RequestConversionChain[n-1]
	}
	return info.RelayFormat
}

func (info *RelayInfo) SetEstimatePromptTokens(promptTokens int) {
	if info == nil {
		return
	}
	info.estimatePromptTokens = promptTokens
}

func (info *RelayInfo) GetEstimatePromptTokens() int {
	if info == nil {
		return 0
	}
	return info.estimatePromptTokens
}

// ---------------------------------------------------------------------------
// convmeta.Meta implementation — the view format converters see. Keep these
// thin: they only expose protocol state, never billing/user fields.
// ---------------------------------------------------------------------------

var _ convmeta.Meta = (*RelayInfo)(nil)

func (info *RelayInfo) GetOriginModelName() string {
	if info == nil {
		return ""
	}
	return info.OriginModelName
}

// GetBillingModelName returns the effective pricing identity without changing
// either the client-visible model or the model sent to the selected channel.
func (info *RelayInfo) GetBillingModelName() string {
	if info == nil {
		return ""
	}
	if info.BillingModelName != "" {
		return info.BillingModelName
	}
	return info.OriginModelName
}

func (info *RelayInfo) GetUpstreamModelName() string {
	if info == nil || info.ChannelMeta == nil {
		return ""
	}
	return info.UpstreamModelName
}

func (info *RelayInfo) HasChannelMeta() bool { return info != nil && info.ChannelMeta != nil }

func (info *RelayInfo) GetChannelID() int {
	if info == nil || info.ChannelMeta == nil {
		return 0
	}
	return info.ChannelId
}

func (info *RelayInfo) GetChannelType() int {
	if info == nil || info.ChannelMeta == nil {
		return 0
	}
	return info.ChannelType
}

func (info *RelayInfo) GetIsStream() bool {
	return info != nil && info.IsStream
}

// BridgeDecodesStreamUsage reports whether the protocol bridge builds its own
// stream frames from this attempt's usage instead of forwarding the Chat
// chunks. The Gemini bridge answers each frame from the usage it accumulated
// (relaykit/relayconvert/internal/oai_chat/to_gemini_chat_resp.go), so a chunk
// the Chat lane would drop or strip for a client that did not ask for usage
// still has to reach it. The value is the inbound format the bridge converts
// back to, which relay/protocol_bridge.go records before the adaptor runs.
func (info *RelayInfo) BridgeDecodesStreamUsage() bool {
	return info != nil && info.ProtocolBridgeApplied == types.RelayFormatGemini
}

func (info *RelayInfo) GetReasoningEffort() string {
	if info == nil {
		return ""
	}
	return info.ReasoningEffort
}

func (info *RelayInfo) SetReasoningEffort(effort string) {
	if info == nil {
		return
	}
	info.ReasoningEffort = strings.TrimSpace(effort)
}

func (info *RelayInfo) ReasoningState() *dto.ReasoningConversionState {
	if info == nil {
		return nil
	}
	return info.ReasoningConversion
}

func (info *RelayInfo) EnsureClaudeConvertInfo() *convmeta.ClaudeConvertInfo {
	if info == nil {
		return &convmeta.ClaudeConvertInfo{
			LastMessagesType: convmeta.LastMessageTypeNone,
		}
	}
	if info.ClaudeConvertInfo == nil {
		info.ClaudeConvertInfo = &convmeta.ClaudeConvertInfo{
			LastMessagesType: convmeta.LastMessageTypeNone,
		}
	}
	return info.ClaudeConvertInfo
}

func (info *RelayInfo) ResponsesToolState() *convmeta.ResponsesToolState {
	if info == nil {
		return nil
	}
	return info.responsesToolState
}

func (info *RelayInfo) SetResponsesToolState(state *convmeta.ResponsesToolState) {
	if info != nil {
		info.responsesToolState = state
	}
}

func (info *RelayInfo) GetSendResponseCount() int {
	if info == nil {
		return 0
	}
	return info.SendResponseCount
}

func (info *RelayInfo) IncrSendResponseCount() {
	if info == nil {
		return
	}
	info.SendResponseCount++
}

// ConvOptions snapshots host settings for the converters. Rebuilt on each
// call site's first use; cached so one relay session sees one snapshot.
func (info *RelayInfo) ConvOptions() *convmeta.Options {
	if info != nil && info.convOptions != nil {
		return info.convOptions
	}
	channelType, otherSettings, hasOtherSettings := info.conversionChannelSettings()
	options := ConvOptionsFor(channelType, otherSettings, hasOtherSettings)
	if info != nil && info.ChannelMeta != nil && info.ChannelSetting.CacheControlPassthrough {
		options.CacheControlPassthrough = true
	}
	if info != nil {
		info.convOptions = options
	}
	return options
}

// conversionChannelSettings is the per-channel tool-loss policy source and the
// channel type. A nil RelayInfo keeps the zero type and no settings.
func (info *RelayInfo) conversionChannelSettings() (int, dto.ChannelOtherSettings, bool) {
	otherSettings, hasOtherSettings := info.channelOtherSettings()
	return info.GetChannelType(), otherSettings, hasOtherSettings
}

// channelOtherSettings is read from ChannelMeta when the handler has attached it.
func (info *RelayInfo) channelOtherSettings() (dto.ChannelOtherSettings, bool) {
	if info == nil || info.ChannelMeta == nil {
		return dto.ChannelOtherSettings{}, false
	}
	return info.ChannelOtherSettings, true
}

// ConvOptionsFor builds a converter options snapshot for one channel type
// without touching RelayInfo's cache. Callers that render a channel before the
// handler attaches ChannelMeta (request preprocessing derives the conversation
// fingerprint this way) use it so they see that channel's options instead of
// the zero type, and so they do not cache that zero-type snapshot for the real
// conversion.
func ConvOptionsFor(channelType int, otherSettings dto.ChannelOtherSettings, hasOtherSettings bool) *convmeta.Options {
	claudeSettings := model_setting.GetClaudeSettings()
	geminiSettings := model_setting.GetGeminiSettings()
	options := &convmeta.Options{
		CacheControlPassthrough: channelType == constant.ChannelTypeOpenRouter,
		Claude: convmeta.ClaudeOptions{
			ThinkingAdapterEnabled:                claudeSettings.ThinkingAdapterEnabled,
			ThinkingAdapterBudgetTokensPercentage: claudeSettings.ThinkingAdapterBudgetTokensPercentage,
			DefaultMaxTokens:                      claudeSettings.GetDefaultMaxTokens,
		},
		Gemini: convmeta.GeminiOptions{
			ThinkingAdapterEnabled:                geminiSettings.ThinkingAdapterEnabled,
			ThinkingAdapterBudgetTokensPercentage: geminiSettings.ThinkingAdapterBudgetTokensPercentage,
			FunctionCallThoughtSignatureEnabled:   geminiSettings.FunctionCallThoughtSignatureEnabled,
			SupportsImagine:                       model_setting.IsGeminiModelSupportImagine,
			SafetySetting:                         model_setting.GetGeminiSafetySetting,
			// Public Gemini v1 lacks JSON Schema fields; v1beta and Vertex AI accept them.
			// Antigravity's encoder supports them independently of public Gemini versions.
			SupportsJSONSchema: func(modelName string) bool {
				return channelType == constant.ChannelTypeVertexAi || channelType == constant.ChannelTypeAntigravity ||
					model_setting.GetGeminiVersionSetting(modelName) != "v1"
			},
			// Only Antigravity stores model reasoning as thought text. Public
			// Gemini and Vertex bill a replayed thought part as input without
			// using it for reasoning, so they keep the default off.
			ReplayReasoningAsThought: channelType == constant.ChannelTypeAntigravity,
		},
		OpenRouterDialect:      channelType == constant.ChannelTypeOpenRouter,
		PreserveThinkingSuffix: model_setting.ShouldPreserveThinkingSuffix,
		PreserveEffortTail:     model_setting.ShouldPreserveEffortTail,
	}
	if hasOtherSettings {
		options.ToolLossPolicy = types.ConversionLossPolicy(otherSettings.ToolLossPolicy)
	}
	return options
}

func (info *RelayInfo) IsFirstResponsePending() bool {
	return info != nil && info.isFirstResponse
}

func (info *RelayInfo) SetFirstResponseTime() {
	if info.isFirstResponse {
		info.FirstResponseTime = time.Now()
		info.isFirstResponse = false
	}
}

func (info *RelayInfo) HasSendResponse() bool {
	return info.FirstResponseTime.After(info.StartTime)
}
