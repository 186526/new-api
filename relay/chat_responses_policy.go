package relay

import (
	"strings"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/service"
)

// ShouldUpgradeChatToResponses decides whether a Chat Completions request is
// converted to the Responses protocol before it is sent upstream.
//
// An advancedcustom channel that declares an entry converter on the matched
// route already converts the request itself: its route says what the upstream
// speaks, from the OpenAI Chat body or from the client protocol it names. The
// global policy would insert the Responses protocol ahead of that converter and
// hand the upstream a format the route never declared, so such a route is not
// upgraded. Every other channel follows the global policy.
func ShouldUpgradeChatToResponses(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	if info.GetChannelType() == constant.ChannelTypeAdvancedCustom && advancedCustomRouteDeclaresEntryConverter(info) {
		return false
	}
	return service.ShouldChatCompletionsUseResponsesGlobal(info.GetChannelID(), info.GetChannelType(), info.OriginModelName)
}

// advancedCustomRouteDeclaresEntryConverter reports whether the route matched by
// this request names one of the converters that turn another protocol into the
// format the upstream answers with.
func advancedCustomRouteDeclaresEntryConverter(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	route, matched := info.ChannelOtherSettings.AdvancedCustom.MatchPathForModel(chatUpgradeRequestPath(info), info.OriginModelName)
	if !matched {
		return false
	}
	switch strings.TrimSpace(route.Converter) {
	case relayconvert.ConverterOpenAIChatToClaudeMessages,
		relayconvert.ConverterOpenAIChatToGeminiContent,
		relayconvert.ConverterOpenAIChatToOpenAIResponses,
		relayconvert.ConverterClaudeMessagesToOpenAIChat,
		relayconvert.ConverterGeminiContentToOpenAIChat:
		return true
	default:
		return false
	}
}

// chatUpgradeRequestPath is the inbound path without its query, the form
// dto.AdvancedCustomConfig matches incoming paths against.
func chatUpgradeRequestPath(info *relaycommon.RelayInfo) string {
	path := info.RequestURLPath
	if index := strings.IndexByte(path, '?'); index >= 0 {
		path = path[:index]
	}
	return path
}
