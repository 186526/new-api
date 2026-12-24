package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
)

func targetFieldsInfo(channelType int, apiType int, format types.RelayFormat) *RelayInfo {
	return &RelayInfo{
		RelayFormat: format,
		RelayMode:   0,
		ChannelMeta: &ChannelMeta{ChannelType: channelType, ApiType: apiType},
	}
}

func TestTargetRequestFieldsKeepsStateForStatefulResponses(t *testing.T) {
	info := targetFieldsInfo(constant.ChannelTypeCodex, constant.APITypeCodex, types.RelayFormatOpenAIResponses)
	assert.True(t, TargetRequestFieldsFor(info).ResponsesStateful)
	info = targetFieldsInfo(constant.ChannelTypeOpenAI, constant.APITypeOpenAI, types.RelayFormatOpenAIResponses)
	assert.True(t, TargetRequestFieldsFor(info).ResponsesStateful)
}

func TestTargetRequestFieldsDropsStateForAStatelessTarget(t *testing.T) {
	info := targetFieldsInfo(constant.ChannelTypeOpenAI, constant.APITypeOpenAI, types.RelayFormatOpenAI)
	assert.False(t, TargetRequestFieldsFor(info).ResponsesStateful, "a Chat target never reads previous_response_id")
	info = targetFieldsInfo(constant.ChannelTypeAnthropic, constant.APITypeAnthropic, types.RelayFormatClaude)
	assert.False(t, TargetRequestFieldsFor(info).ResponsesStateful)
	assert.Equal(t, dto.TargetRequestFields{}, TargetRequestFieldsFor(nil))
}

func TestTargetRequestFieldsDropsPromptCacheOutsideTheOpenAIFamily(t *testing.T) {
	claude := targetFieldsInfo(constant.ChannelTypeAnthropic, constant.APITypeAnthropic, types.RelayFormatClaude)
	assert.False(t, TargetRequestFieldsFor(claude).ReadsPromptCacheKey)
	gemini := targetFieldsInfo(constant.ChannelTypeGemini, constant.APITypeGemini, types.RelayFormatGemini)
	assert.False(t, TargetRequestFieldsFor(gemini).ReadsPromptCacheKey)
	openai := targetFieldsInfo(constant.ChannelTypeOpenAI, constant.APITypeOpenAI, types.RelayFormatOpenAIResponses)
	assert.True(t, TargetRequestFieldsFor(openai).ReadsPromptCacheKey)
	assert.True(t, TargetRequestFieldsFor(openai).ReadsPromptCacheOptions)
}

// Mistral reads prompt_cache_key, a member its Chat Completions API declares,
// and rejects prompt_cache_options and prompt_cache_retention as unknown.
func TestTargetRequestFieldsKeepsOnlyTheCacheKeyForMistral(t *testing.T) {
	info := targetFieldsInfo(constant.ChannelTypeMistral, constant.APITypeMistral, types.RelayFormatOpenAI)
	assert.True(t, TargetRequestFieldsFor(info).ReadsPromptCacheKey)
	assert.False(t, TargetRequestFieldsFor(info).ReadsPromptCacheOptions)
}

func TestRemoveDisabledFieldsDropsStateAndCacheHintsByTarget(t *testing.T) {
	body := []byte(`{"model":"m","previous_response_id":"resp_1","conversation":"c","prompt_cache_key":"k","messages":[]}`)
	stripped, err := RemoveDisabledFields(body, dto.ChannelOtherSettings{}, false, dto.TargetRequestFields{})
	assert.NoError(t, err)
	assert.JSONEq(t, `{"model":"m","messages":[]}`, string(stripped))
	kept, err := RemoveDisabledFields(body, dto.ChannelOtherSettings{}, false, dto.TargetRequestFields{ResponsesStateful: true, ReadsPromptCacheKey: true, ReadsPromptCacheOptions: true})
	assert.NoError(t, err)
	assert.JSONEq(t, string(body), string(kept))
}
