package openai

import (
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// samplingNarrowingChannels lists the channel types whose upstream refuses the
// sampling parameters an OpenAI reasoning model does not accept. The rules in
// dto.GetOpenAIChatCapabilities describe OpenAI itself; every other channel
// type that reuses this adaptor is a separate upstream that decides for itself
// whether it takes temperature, top_p and logprobs. Stripping them there
// silently changed the client's request.
//
// OpenRouter is on the list because it forwards o-series and gpt-5 requests to
// OpenAI and relays the same rejection. Xinference is deliberately absent: it
// hosts local models that accept the sampling parameters whatever the model
// name says.
var samplingNarrowingChannels = map[int]bool{
	constant.ChannelTypeOpenAI:     true,
	constant.ChannelTypeAzure:      true,
	constant.ChannelTypeOpenRouter: true,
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
