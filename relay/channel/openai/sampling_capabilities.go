package openai

import (
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// samplingNarrowingChannels holds the channel types whose gpt-5 and o-series
// model names reach an OpenAI model, so the capability rules in
// dto.GetOpenAIChatCapabilities describe the upstream. The pruning only fires on
// those two name families, so a type belongs here exactly when such a name on it
// denotes an OpenAI model: OpenAI and Azure serve one, OpenAIMax, OhMyGPT, AILS,
// AIProxy, API2GPT and AIGC2D default to proxies of api.openai.com
// (constant.ChannelBaseURLs), and OpenRouter forwards to OpenAI.
//
// The list mirrors common/api_type.go's EndpointSupportFor arm for this adaptor,
// which carries the same twelve types plus Xinference. The two lists move
// together because every type in that arm reaches this function. 360, FastGPT
// and LingYiWanWu are carried along with the resellers: a gpt-5 or o-series name
// through one of them is a request for an OpenAI model, and the sampling
// parameters are what that model refuses.
//
// Xinference is the one type in that arm left out: it has no default base URL and
// serves whatever model the operator loaded, so a local model called gpt-5 there
// takes temperature. Custom is off the list and outside the arm for the same
// reason — it points at an address the operator chose. The unnamed channel
// numbers fall through to this adaptor by common.ChannelType2APIType's default
// arm and are the Custom case.
var samplingNarrowingChannels = map[int]bool{
	constant.ChannelTypeOpenAI:      true,
	constant.ChannelTypeAzure:       true,
	constant.ChannelTypeOpenAIMax:   true,
	constant.ChannelTypeOhMyGPT:     true,
	constant.ChannelTypeAILS:        true,
	constant.ChannelTypeAIProxy:     true,
	constant.ChannelTypeAPI2GPT:     true,
	constant.ChannelTypeAIGC2D:      true,
	constant.ChannelType360:         true,
	constant.ChannelTypeFastGPT:     true,
	constant.ChannelTypeLingYiWanWu: true,
	constant.ChannelTypeOpenRouter:  true,
}

// samplingCapabilities narrows one axis of the model capabilities: the sampling
// parameters. max_completion_tokens and the developer role stay model-driven on
// every channel, because they describe the request shape rather than which
// sampling controls the upstream accepts.
func samplingCapabilities(info *relaycommon.RelayInfo) dto.OpenAIChatCapabilities {
	capabilities := dto.GetOpenAIChatCapabilities(info.UpstreamModelName, info.ReasoningEffort)
	if samplingNarrowingChannels[info.ChannelType] {
		return capabilities
	}
	capabilities.SupportsTemperature = true
	capabilities.SupportsTopP = true
	capabilities.SupportsLogProbs = true
	return capabilities
}
