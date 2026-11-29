package relay

import (
	"strings"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
)

// chatResponsesUpgradeChannelTypes names the channels whose upstream serves the
// Responses protocol, so a Chat Completions request can be converted into one.
// A channel outside this set keeps its Chat format even when the global policy
// selects it: Mistral forwards the client body itself, and the other channels
// read their answer in the Chat shape only.
//
// Codex belongs here although its adaptor refuses Chat Completions: this set is
// about the Responses endpoint the converted request is sent to.
var chatResponsesUpgradeChannelTypes = map[int]bool{
	constant.ChannelTypeOpenAI:     true,
	constant.ChannelTypeAzure:      true,
	constant.ChannelTypeCodex:      true,
	constant.ChannelTypeNewAPI:     true,
	constant.ChannelTypeSub2API:    true,
	constant.ChannelTypeMoonshot:   true,
	constant.ChannelTypeDeepSeek:   true,
	constant.ChannelTypeXai:        true,
	constant.ChannelTypeVolcEngine: true,
	constant.ChannelCloudflare:     true,
}

// IsChatResponsesUpgradeChannelType reports whether a channel of this type can
// take the upgrade at all. It answers from the channel type alone, which is the
// part of the decision an admin console can show before a request exists;
// ShouldUpgradeChatToResponses adds the global policy, the choice count and, for
// advancedcustom, the route the request matched.
func IsChatResponsesUpgradeChannelType(channelType int) bool {
	return chatResponsesUpgradeChannelTypes[channelType]
}

// ShouldUpgradeChatToResponses decides whether a Chat Completions request is
// converted to the Responses protocol before it is sent upstream.
//
// The channel type must be one the conversion serves, and the global policy must
// select the channel and the model. A request that asks for more than one choice
// stays on the Chat path: the Responses converter refuses it, because Responses
// has no way to return several choices from one request.
//
// An advancedcustom channel converts the request itself as soon as its matched
// route declares a converter: the route's converter names the format the upstream
// speaks, from the client protocol or from the OpenAI Chat body, and the adaptor
// dispatches on it. The global policy would insert the Responses protocol ahead
// of that converter — a second conversion on a request that already has one, and
// for a route whose converter targets another protocol, a body the adaptor's
// Responses entry refuses. Such a route is therefore never upgraded. A route
// without a converter follows the global policy.
//
// request may be nil when the caller holds no OpenAI Chat body, as the Claude
// relay does; the choice count is then not read.
func ShouldUpgradeChatToResponses(info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) bool {
	if info == nil {
		return false
	}
	if !chatResponsesUpgradeServesChannel(info) {
		return false
	}
	if request != nil && request.N != nil && *request.N > 1 {
		return false
	}
	return service.ShouldChatCompletionsUseResponsesGlobal(info.GetChannelID(), info.GetChannelType(), info.OriginModelName)
}

// chatResponsesUpgradeServesChannel reports whether this channel takes the
// upgrade at all, apart from what the global policy selects.
func chatResponsesUpgradeServesChannel(info *relaycommon.RelayInfo) bool {
	if info.GetChannelType() == constant.ChannelTypeAdvancedCustom {
		return !advancedCustomRouteConvertsBetweenProtocols(info)
	}
	return chatResponsesUpgradeChannelTypes[info.GetChannelType()]
}

// advancedCustomRouteConvertsBetweenProtocols reports whether the route this
// request matched forwards a converted body rather than the client's own.
func advancedCustomRouteConvertsBetweenProtocols(info *relaycommon.RelayInfo) bool {
	route, matched := info.ChannelOtherSettings.AdvancedCustom.MatchPathForModel(chatUpgradeRequestPath(info), info.OriginModelName)
	return matched && !route.IsNative()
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
