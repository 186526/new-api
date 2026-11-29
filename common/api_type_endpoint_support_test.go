package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
)

func TestEndpointSupportByChannelType(t *testing.T) {
	allProtocols := EndpointSupport{Chat: true, Responses: true, Claude: true, Gemini: true}
	cases := []struct {
		name        string
		channelType int
		want        EndpointSupport
	}{
		{"openai", constant.ChannelTypeOpenAI, allProtocols},
		{"azure", constant.ChannelTypeAzure, allProtocols},
		{"openrouter", constant.ChannelTypeOpenRouter, allProtocols},
		{"xinference", constant.ChannelTypeXinference, allProtocols},
		{"codex", constant.ChannelTypeCodex, EndpointSupport{Responses: true}},
		{"newapi", constant.ChannelTypeNewAPI, allProtocols},
		{"sub2api", constant.ChannelTypeSub2API, allProtocols},
		{"moonshot", constant.ChannelTypeMoonshot, allProtocols},
		{"anthropic", constant.ChannelTypeAnthropic, EndpointSupport{Chat: true, Claude: true}},
		{"gemini", constant.ChannelTypeGemini, EndpointSupport{Chat: true, Claude: true, Gemini: true}},
		{"vertexai", constant.ChannelTypeVertexAi, EndpointSupport{Chat: true, Claude: true, Gemini: true}},
		{"antigravity", constant.ChannelTypeAntigravity, EndpointSupport{Chat: true, Claude: true, Gemini: true}},
		{"aws", constant.ChannelTypeAws, EndpointSupport{Claude: true}},
		{"cloudflare", constant.ChannelCloudflare, EndpointSupport{Chat: true, Responses: true}},
		{"mistral", constant.ChannelTypeMistral, EndpointSupport{Chat: true}},
		{"advancedcustom", constant.ChannelTypeAdvancedCustom, EndpointSupport{Chat: true}},
		{"vllm", constant.ChannelTypeVLLM, EndpointSupport{Chat: true}},
		{"sglang", constant.ChannelTypeSGLang, EndpointSupport{Chat: true}},
		{"baidu", constant.ChannelTypeBaidu, EndpointSupport{Chat: true}},
		{"tencent", constant.ChannelTypeTencent, EndpointSupport{Chat: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, EndpointSupportFor(tc.channelType))
		})
	}
}

func TestCodexChannelServesResponsesOnly(t *testing.T) {
	support := EndpointSupportFor(constant.ChannelTypeCodex)
	assert.False(t, support.Chat)
	assert.True(t, support.Responses)
}

func TestMistralChannelServesNoResponsesEndpoint(t *testing.T) {
	assert.False(t, EndpointSupportFor(constant.ChannelTypeMistral).Responses)
}

func TestEveryChannelTypeDeclaresSomeProtocol(t *testing.T) {
	for channelType := 0; channelType < constant.ChannelTypeDummy; channelType++ {
		if channelType == constant.ChannelTypeAdvancedCustom || channelType == constant.ChannelTypeTencent {
			continue
		}
		support := EndpointSupportFor(channelType)
		declaresProtocol := support.Chat || support.Responses || support.Claude || support.Gemini
		assert.True(t, declaresProtocol, "channel type %d declares no protocol", channelType)
	}
}
