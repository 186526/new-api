package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// relayInfoForTarget builds the slice of RelayInfo the decision reads: the
// final upstream format, the channel type and API type the distributor wrote,
// and the channel's base URL.
func relayInfoForTarget(format types.RelayFormat, channelType, apiType int, baseURL string) *RelayInfo {
	return &RelayInfo{
		FinalRequestRelayFormat: format,
		ChannelMeta: &ChannelMeta{
			ChannelType:    channelType,
			ApiType:        apiType,
			ChannelBaseUrl: baseURL,
		},
	}
}

func TestTargetRequestFieldsForResponsesStateful(t *testing.T) {
	cases := []struct {
		name     string
		channel  int
		apiType  int
		baseURL  string
		stateful bool
	}{
		{name: "codex", channel: constant.ChannelTypeCodex, apiType: constant.APITypeCodex, stateful: true},
		{name: "openai official", channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, baseURL: "https://api.openai.com", stateful: true},
		{name: "openai official with port and path", channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, baseURL: "https://api.openai.com:443/v1", stateful: true},
		{name: "openai official without scheme", channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, baseURL: "api.openai.com", stateful: true},
		{name: "openai built-in default", channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, stateful: true},
		{name: "openai compatible proxy", channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, baseURL: "https://proxy.example.com/v1", stateful: true},
		{name: "openai official subdomain", channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, baseURL: "https://eu.api.openai.com/v1", stateful: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			info := relayInfoForTarget(types.RelayFormatOpenAIResponses, testCase.channel, testCase.apiType, testCase.baseURL)
			if testCase.name == "openai built-in default" {
				info.ChannelMeta.ChannelBaseUrl = ""
			}
			assert.Equal(t, testCase.stateful, TargetRequestFieldsFor(info).ResponsesStateful)
		})
	}
}

// An OpenAI channel forwards the Responses state members whatever address it
// dials, including a proxy the admin configured.
func TestTargetRequestFieldsForOpenAIChannelKeepsState(t *testing.T) {
	info := relayInfoForTarget(types.RelayFormatOpenAIResponses, constant.ChannelTypeOpenAI, constant.APITypeOpenAI, "https://proxy.example.com/v1")
	assert.True(t, TargetRequestFieldsFor(info).ResponsesStateful)

	info.ChannelBaseUrl = "https://api.openai.com"
	assert.True(t, TargetRequestFieldsFor(info).ResponsesStateful)
}

func TestTargetRequestFieldsForDropsPromptCache(t *testing.T) {
	cases := []struct {
		name    string
		format  types.RelayFormat
		channel int
		apiType int
		drops   bool
	}{
		{name: "openai chat", format: types.RelayFormatOpenAI, channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI},
		{name: "openai responses", format: types.RelayFormatOpenAIResponses, channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI},
		{name: "codex", format: types.RelayFormatOpenAIResponses, channel: constant.ChannelTypeCodex, apiType: constant.APITypeCodex},
		{name: "openrouter", format: types.RelayFormatOpenAI, channel: constant.ChannelTypeOpenRouter, apiType: constant.APITypeOpenRouter},
		{name: "newapi", format: types.RelayFormatOpenAI, channel: constant.ChannelTypeNewAPI, apiType: constant.APITypeNewAPI},
		{name: "mistral channel", format: types.RelayFormatOpenAI, channel: constant.ChannelTypeMistral, apiType: constant.APITypeMistral},
		{name: "claude channel", format: types.RelayFormatOpenAI, channel: constant.ChannelTypeAnthropic, apiType: constant.APITypeAnthropic, drops: true},
		{name: "gemini channel", format: types.RelayFormatOpenAI, channel: constant.ChannelTypeGemini, apiType: constant.APITypeGemini, drops: true},
		{name: "deepseek channel", format: types.RelayFormatOpenAI, channel: constant.ChannelTypeDeepSeek, apiType: constant.APITypeDeepSeek, drops: true},
		{name: "claude final format", format: types.RelayFormatClaude, channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, drops: true},
		{name: "gemini final format", format: types.RelayFormatGemini, channel: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, drops: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			info := relayInfoForTarget(testCase.format, testCase.channel, testCase.apiType, "")
			assert.Equal(t, !testCase.drops, TargetRequestFieldsFor(info).ReadsPromptCacheKey)
		})
	}
}

// A nil info names no channel, so every group is removed.
func TestTargetRequestFieldsForNilInfo(t *testing.T) {
	assert.Equal(t, dto.TargetRequestFields{}, TargetRequestFieldsFor(nil))
}

func TestRemoveDisabledFieldsZeroTargetDropsStateAndCacheHints(t *testing.T) {
	input := []byte(`{"model":"gpt-4o","previous_response_id":"resp_1","conversation":{"id":"c"},"prompt_cache_key":"k","prompt_cache_retention":"24h"}`)
	out, err := RemoveDisabledFields(input, dto.ChannelOtherSettings{}, false, TargetRequestFieldsFor(nil))
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"gpt-4o"}`, string(out))
}
