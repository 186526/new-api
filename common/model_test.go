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

// A Veo model is submitted through the task relay and polled through the OpenAI
// Video contract, and no text converter builds its body, so on a channel that
// can resolve a task platform it carries that one endpoint instead of the
// channel's text protocols. TaskPlugin is in the list because the channel's own
// settings name the plugin. NewAPI is in the list for the case the comment on
// servesVideoGeneration calls nominal: the channel binds the plugin the
// submission names or pins, so the badge holds only while that binding exists.
func TestVeoModelsCarryOnlyTheVideoEndpoint(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeGemini, constant.ChannelTypeVertexAi,
		constant.ChannelTypeOpenAI, constant.ChannelTypeNewAPI,
		constant.ChannelTypeTaskPlugin,
	} {
		for _, name := range []string{
			"veo-2.0-generate-001", "veo-3.0-generate-001", "veo-3.0-fast-generate-001",
			"veo-3.1-generate-preview", "veo-3.1-fast-generate-preview",
		} {
			assert.Equalf(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo},
				common.GetEndpointTypesByChannelType(channelType, name),
				"channel type %d with model %q must advertise the video endpoint alone", channelType, name)
		}
	}
}

// A channel type that cannot resolve a task platform answers a video submission
// with "invalid api platform" before an adaptor exists (relay/relay_adaptor.go
// 133-189), so its Veo badge would name an entry the gateway refuses. Those
// channel types keep the list they had: the AdvancedCustom, VLLM and SGLang
// presets are text routes only, so the models keep their text rows.
func TestVeoModelsKeepTheChannelListWithoutATaskPlatform(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeAdvancedCustom, constant.ChannelTypeVLLM,
		constant.ChannelTypeSGLang, constant.ChannelTypeAnthropic,
		constant.ChannelTypeJina,
	} {
		endpoints := common.GetEndpointTypesByChannelType(channelType, "veo-3.1-fast-generate-preview")
		assert.NotContainsf(t, endpoints, constant.EndpointTypeOpenAIVideo,
			"channel type %d cannot execute a video task", channelType)
		assert.Equalf(t, common.GetEndpointTypesByChannelType(channelType, ""), endpoints,
			"channel type %d must keep the list it gives every other model", channelType)
	}
}

// The video branch keys on the model name, so it must not reach a text model on
// the same channel: Gemini keeps its own protocol first and the other three
// after it, exactly as before the branch existed.
func TestVideoBranchLeavesTextModelsAlone(t *testing.T) {
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeGemini,
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeAnthropic,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeGemini, "gemini-3-pro-preview"))
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeGemini,
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeAnthropic,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeGemini, "gemini-2.5-flash"))
}

// Imagen keeps the image branch: the video rule is a separate name list, so an
// image model gains no video entry and the image endpoint still leads.
func TestImagenModelsKeepTheImageEndpoint(t *testing.T) {
	for _, name := range []string{
		"imagen-4.0-generate-001", "imagen-4.0-ultra-generate-001", "imagen-4.0-fast-generate-001",
	} {
		endpoints := common.GetEndpointTypesByChannelType(constant.ChannelTypeGemini, name)
		assert.Equalf(t, constant.EndpointTypeImageGeneration, endpoints[0],
			"model %q must keep the image endpoint first", name)
		assert.NotContainsf(t, endpoints, constant.EndpointTypeOpenAIVideo,
			"model %q must not gain the video endpoint", name)
	}
	assert.True(t, common.IsImageGenerationModel("imagen-4.0-generate-001"))
	assert.False(t, common.IsVideoGenerationModel("imagen-4.0-generate-001"))
	assert.True(t, common.IsVideoGenerationModel("veo-3.1-fast-generate-preview"))
	assert.False(t, common.IsImageGenerationModel("veo-3.1-fast-generate-preview"))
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
