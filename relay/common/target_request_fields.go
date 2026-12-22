package common

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// TargetRequestFieldsFor names the members the selected channel cannot read.
// Only OpenAI's own Responses surface, configured through the Codex channel
// type, is known to hold response state; every other upstream, including the
// Chat lane, rebuilds the request without a previous_response_id or a
// conversation. Claude and Gemini carry prompt caching in their own members,
// so the OpenAI prompt_cache_* hints are removed before they are sent.
func TargetRequestFieldsFor(info *RelayInfo) dto.TargetRequestFields {
	if info == nil {
		return dto.TargetRequestFields{}
	}
	format := info.GetFinalRequestRelayFormat()
	return dto.TargetRequestFields{
		ResponsesStateful: format == types.RelayFormatOpenAIResponses &&
			(info.ChannelType == constant.ChannelTypeOpenAI || info.ChannelType == constant.ChannelTypeCodex),
		DropsPromptCache: format == types.RelayFormatClaude || format == types.RelayFormatGemini,
	}
}
