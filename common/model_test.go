package common_test

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
)

func TestWanEndpointsDistinguishImagesFromVideos(t *testing.T) {
	for _, name := range []string{
		"wan2.7-image-pro", "wan2.7-image", "wan2.6-image", "wan2.6-t2i",
		"wan2.5-t2i-preview", "wan2.2-t2i-flash", "wan2.2-t2i-plus",
		"wanx2.1-t2i-turbo", "wanx2.1-t2i-plus", "wanx2.0-t2i-turbo",
	} {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, common.GetEndpointTypesByChannelType(constant.ChannelTypeAli, name), constant.EndpointTypeImageGeneration)
		})
	}
	for _, name := range []string{
		"wanx2.1-t2v-plus", "wanx2.1-t2v-turbo", "wanx2.1-i2v-plus", "wanx2.1-i2v-turbo",
	} {
		t.Run(name, func(t *testing.T) {
			assert.NotContains(t, common.GetEndpointTypesByChannelType(constant.ChannelTypeAli, name), constant.EndpointTypeImageGeneration)
		})
	}
}

// /v1/models reports the search and fetch capability names with every endpoint
// that speaks them, on any channel type; chat models keep their list, which is
// the DeepSeek adaptor's three text protocols in display order.
func TestSearchAndFetchCapabilityNamesReportTheirEndpoints(t *testing.T) {
	for _, channelType := range []int{constant.ChannelTypeDeepSeek, constant.ChannelTypeAntigravity, constant.ChannelTypeNewAPI} {
		assert.Equal(t, []constant.EndpointType{
			constant.EndpointTypeDeepSeekToolsSearch,
			constant.EndpointTypeMoonshotServiceSearch,
		}, common.GetEndpointTypesByChannelType(channelType, constant.ToolsSearchModel))
		assert.Equal(t, []constant.EndpointType{
			constant.EndpointTypeDeepSeekToolsFetch,
			constant.EndpointTypeMoonshotServiceFetch,
		}, common.GetEndpointTypesByChannelType(channelType, constant.ToolsFetchModel))
	}
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeAnthropic,
		constant.EndpointTypeGemini,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeDeepSeek, "deepseek-flash"))
}

// The Mistral adaptor converts Claude to chat and refuses Responses, but the
// protocol bridge serves both the Claude and the Responses direction by
// converting them into the chat body the adaptor builds, so a Mistral channel
// advertises all four text protocols, whatever the model.
func TestMistralChannelAdvertisesEveryTextEndpoint(t *testing.T) {
	for _, modelName := range []string{"", "deepseek-v4.1-flash", "mistral-large-latest"} {
		assert.Equal(t, []constant.EndpointType{
			constant.EndpointTypeOpenAI,
			constant.EndpointTypeOpenAIResponse,
			constant.EndpointTypeAnthropic,
			constant.EndpointTypeGemini,
		}, common.GetEndpointTypesByChannelType(constant.ChannelTypeMistral, modelName))
	}
}

// An OpenAI channel converts every inbound format, so it advertises all four
// text protocols, chat first.
func TestOpenAIChannelAdvertisesFourTextEndpoints(t *testing.T) {
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeAnthropic,
		constant.EndpointTypeGemini,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, "gpt-4o"))
}

// A channel whose own API speaks Claude or Gemini keeps that protocol first, so
// the default example the model square renders points at the native entry.
func TestNativeChannelKeepsItsOwnProtocolFirst(t *testing.T) {
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeAnthropic,
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeGemini,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeAnthropic, "claude-3-5-sonnet"))
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeGemini,
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeAnthropic,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeGemini, "gemini-2.5-flash"))
}

// The adaptors that answer the image entry with "not implemented" must not carry
// the image badge, while the OpenAI adaptor does serve it.
func TestImageEndpointFollowsTheAdaptor(t *testing.T) {
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeImageGeneration,
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeAnthropic,
		constant.EndpointTypeGemini,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, "dall-e-3"))
	for _, channelType := range []int{constant.ChannelTypeMistral, constant.ChannelTypeJina} {
		assert.NotContains(t, common.GetEndpointTypesByChannelType(channelType, "dall-e-3"),
			constant.EndpointTypeImageGeneration)
	}
}
