package common

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// TargetRequestFieldsFor names the members the selected channel cannot read.
// Only a Responses upstream that holds response state keeps
// previous_response_id and conversation: a Codex channel, whose adaptor
// speaks the stateful surface, and an OpenAI channel, which forwards the
// Responses spelling it receives. A target outside the OpenAI family, and any Claude or
// Gemini body, drops the OpenAI prompt_cache_* hints. A nil info names no
// channel, so it returns the zero value, which removes both groups.
func TargetRequestFieldsFor(info *RelayInfo) dto.TargetRequestFields {
	if info == nil {
		return dto.TargetRequestFields{DropsPromptCache: true}
	}
	return dto.TargetRequestFields{
		ResponsesStateful: holdsResponsesState(info),
		DropsPromptCache:  !readsOpenAIPromptCache(info),
	}
}

// holdsResponsesState reports whether the target answers previous_response_id
// and conversation. A Codex channel does by contract, and an OpenAI channel
// forwards the Responses members it receives, including one an admin points at
// a proxy in front of the real API.
func holdsResponsesState(info *RelayInfo) bool {
	if info == nil {
		return false
	}
	if info.GetFinalRequestRelayFormat() != types.RelayFormatOpenAIResponses {
		return false
	}
	switch info.GetChannelType() {
	case constant.ChannelTypeCodex, constant.ChannelTypeOpenAI:
		return true
	default:
		return false
	}
}

// readsOpenAIPromptCache reports whether the target is one whose API type
// forwards the OpenAI prompt_cache_key, prompt_cache_options and
// prompt_cache_retention members. The list is every API type the OpenAI-family
// adaptors implement; an API type outside it (and a Claude or Gemini final
// format, which has no such member) drops them. There is no separate API type
// for the Responses surface: APITypeOpenAI covers both Chat and Responses, and
// APITypeCodex is the stateful one.
func readsOpenAIPromptCache(info *RelayInfo) bool {
	if info == nil {
		return false
	}
	switch info.GetFinalRequestRelayFormat() {
	case types.RelayFormatClaude, types.RelayFormatGemini:
		return false
	}
	switch info.ApiType {
	case constant.APITypeOpenAI,
		constant.APITypeCodex,
		constant.APITypeOpenRouter,
		constant.APITypeXinference,
		constant.APITypeSub2API,
		constant.APITypeNewAPI,
		constant.APITypeAdvancedCustom:
		return true
	default:
		return false
	}
}
