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
// Responses spelling it receives. A target outside the prompt-cache list below
// keeps no prompt_cache_* hint. A nil info names no channel, so it returns the
// zero value, which removes both groups.
func TargetRequestFieldsFor(info *RelayInfo) dto.TargetRequestFields {
	if info == nil {
		return dto.TargetRequestFields{}
	}
	return dto.TargetRequestFields{
		ResponsesStateful:       holdsResponsesState(info),
		ReadsPromptCacheKey:     readsPromptCacheKey(info),
		ReadsPromptCacheOptions: readsPromptCacheOptions(info),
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

// readsPromptCacheKey reports whether the target reads prompt_cache_key. The
// OpenAI-family adaptors forward it, and so does Mistral, whose Chat Completions
// API declares the member (mistralai/client-python `ChatCompletionRequest
// .prompt_cache_key`) and keys its prefix cache on it. A Claude or Gemini body
// has no such member.
func readsPromptCacheKey(info *RelayInfo) bool {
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
		constant.APITypeAdvancedCustom,
		constant.APITypeMistral:
		return true
	default:
		return false
	}
}

// readsPromptCacheOptions reports whether the target reads
// prompt_cache_options and prompt_cache_retention. Both members are OpenAI
// extensions; Mistral declares only prompt_cache_key and rejects an unknown
// member with 422, so a Mistral target keeps the key and drops these two.
func readsPromptCacheOptions(info *RelayInfo) bool {
	if info == nil || !readsPromptCacheKey(info) {
		return false
	}
	return info.ApiType != constant.APITypeMistral
}
