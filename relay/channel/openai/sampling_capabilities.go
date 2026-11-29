package openai

import (
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// samplingNarrowingChannels holds the channel types whose gpt-5 and o-series
// model names reach an OpenAI model, so the capability rules in
// dto.GetOpenAIChatCapabilities describe the upstream: the pruning only fires
// on those two name families, and on these channels such a name is either an
// OpenAI model behind an OpenAI-compatible upstream (OpenAI and Azure serve it,
// OpenAIMax/OhMyGPT/AILS/AIProxy/API2GPT/AIGC2D proxy api.openai.com per
// constant.ChannelBaseURLs, OpenRouter forwards it) or a model that refuses the
// parameters anyway.
//
// The list is common/api_type.go's EndpointSupportFor arm for this adaptor
// minus Xinference and Custom, and the two lists move together: every type
// there reaches this function. Keeping a type off the list leaves the client's
// request intact, which is the right default for a channel whose model names do
// not mean OpenAI.
//
// Xinference is off deliberately: it has no default base URL and serves whatever
// model the operator loaded, so a local model called gpt-5 there takes
// temperature. Custom is off for the same reason — it points at an address the
// operator chose. The unnamed channel numbers fall through to this adaptor by
// common.ChannelType2APIType's default arm and are the Custom case.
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
