package relay

import (
	"strings"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
)

// ShouldUpgradeChatToResponses decides whether a Chat Completions request is
// converted to the Responses protocol before it is sent upstream.
//
// An advancedcustom channel converts the request itself as soon as its matched
// route declares a converter: the route's converter names the format the upstream
// speaks, from the client protocol or from the OpenAI Chat body, and the adaptor
// dispatches on it. The global policy would insert the Responses protocol ahead
// of that converter — a second conversion on a request that already has one, and
// for a route whose converter targets another protocol, a body the adaptor's
// Responses entry refuses. Such a route is therefore never upgraded. Every other
// channel follows the global policy.
func ShouldUpgradeChatToResponses(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	if info.GetChannelType() == constant.ChannelTypeAdvancedCustom && advancedCustomRouteConvertsBetweenProtocols(info) {
		return false
	}
	return service.ShouldChatCompletionsUseResponsesGlobal(info.GetChannelID(), info.GetChannelType(), info.OriginModelName)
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
