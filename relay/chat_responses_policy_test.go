package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
)

func setChatResponsesPolicy(t *testing.T, policy model_setting.ChatCompletionsToResponsesPolicy) {
	t.Helper()
	settings := model_setting.GetGlobalSettings()
	previous := settings.ChatCompletionsToResponsesPolicy
	settings.ChatCompletionsToResponsesPolicy = policy
	t.Cleanup(func() { settings.ChatCompletionsToResponsesPolicy = previous })
}

// advancedCustomInfo builds the relay info of a request that reached path and
// matched a route with the given converter declared on the same path.
func advancedCustomInfo(path, converter string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		OriginModelName: "upstream-model",
		RequestURLPath:  path,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:   7,
			ChannelType: constant.ChannelTypeAdvancedCustom,
			ChannelOtherSettings: dto.ChannelOtherSettings{
				AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
					IncomingPath: path,
					Converter:    converter,
				}}},
			},
		},
	}
}

// chatPolicyInfo builds the relay info of a Chat Completions request that
// reached a channel of the given type.
func chatPolicyInfo(channelType int) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		OriginModelName: "upstream-model",
		RequestURLPath:  "/v1/chat/completions",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:   7,
			ChannelType: channelType,
		},
	}
}

func choices(count int) *int {
	return &count
}

// setEveryChannelPolicy selects every channel and every model, the widest
// policy an operator can configure.
func setEveryChannelPolicy(t *testing.T) {
	t.Helper()
	setChatResponsesPolicy(t, model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       true,
		AllChannels:   true,
		ModelPatterns: []string{".*"},
	})
}

// A global policy that upgrades every channel must leave an advancedcustom
// channel whose matched route declares a converter alone: the route's converter
// already decides the upstream protocol, and inserting Responses ahead of it
// either converts a body twice or hands the adaptor's Responses entry a request
// its converter does not accept.
func TestShouldUpgradeChatToResponsesSkipsAdvancedCustomEntryConverters(t *testing.T) {
	setChatResponsesPolicy(t, model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       true,
		AllChannels:   true,
		ModelPatterns: []string{"upstream-model"},
	})

	for _, entry := range []struct {
		path      string
		converter string
	}{
		{"/v1/chat/completions", relayconvert.ConverterOpenAIChatToClaudeMessages},
		{"/v1/chat/completions", relayconvert.ConverterOpenAIChatToOpenAIResponses},
		{"/v1/chat/completions", relayconvert.ConverterOpenAIChatToGeminiContent},
		{"/v1/messages", relayconvert.ConverterClaudeMessagesToOpenAIChat},
		{"/v1/messages", relayconvert.ConverterClaudeMessagesToOpenAIResponses},
		{"/v1beta/models/upstream-model:generateContent", relayconvert.ConverterGeminiContentToOpenAIChat},
		{"/v1beta/models/upstream-model:generateContent", relayconvert.ConverterGeminiContentToOpenAIResponses},
	} {
		t.Run(entry.path+" "+entry.converter, func(t *testing.T) {
			assert.False(t, ShouldUpgradeChatToResponses(advancedCustomInfo(entry.path, entry.converter), nil))
		})
	}

	t.Run("route without a converter still upgrades", func(t *testing.T) {
		assert.True(t, ShouldUpgradeChatToResponses(advancedCustomInfo("/v1/chat/completions", "none"), nil))
	})

	t.Run("an empty converter counts as native and still upgrades", func(t *testing.T) {
		assert.True(t, ShouldUpgradeChatToResponses(advancedCustomInfo("/v1/chat/completions", ""), nil))
	})

	t.Run("a route that does not match the inbound path does not exempt", func(t *testing.T) {
		info := advancedCustomInfo("/v1/chat/completions", relayconvert.ConverterOpenAIChatToClaudeMessages)
		info.RequestURLPath = "/v1/embeddings"
		assert.True(t, ShouldUpgradeChatToResponses(info, nil))
	})

	t.Run("the query string does not defeat the route match", func(t *testing.T) {
		info := advancedCustomInfo("/v1/chat/completions", relayconvert.ConverterOpenAIChatToClaudeMessages)
		info.RequestURLPath = "/v1/chat/completions?beta=true"
		assert.False(t, ShouldUpgradeChatToResponses(info, nil))
	})

	t.Run("another channel type is unaffected", func(t *testing.T) {
		info := advancedCustomInfo("/v1/chat/completions", relayconvert.ConverterOpenAIChatToClaudeMessages)
		info.ChannelType = constant.ChannelTypeOpenAI
		assert.True(t, ShouldUpgradeChatToResponses(info, nil))
	})

	t.Run("a policy that does not cover the channel never upgrades", func(t *testing.T) {
		setChatResponsesPolicy(t, model_setting.ChatCompletionsToResponsesPolicy{
			Enabled:       true,
			ChannelIDs:    []int{7},
			ModelPatterns: []string{"upstream-model"},
		})
		info := advancedCustomInfo("/v1/chat/completions", "none")
		info.ChannelId = 8
		assert.False(t, ShouldUpgradeChatToResponses(info, nil))
	})

	t.Run("a nil relay info never upgrades", func(t *testing.T) {
		assert.False(t, ShouldUpgradeChatToResponses(nil, nil))
	})

	t.Run("the advanced custom channel does not upgrade when the policy is off", func(t *testing.T) {
		setChatResponsesPolicy(t, model_setting.ChatCompletionsToResponsesPolicy{})
		assert.False(t, ShouldUpgradeChatToResponses(advancedCustomInfo("/v1/chat/completions", "none"), nil))
	})
}

// The upgrade serves only the channels whose upstream answers in the Responses
// shape. Every other channel keeps its Chat request even under the widest
// policy, because Mistral forwards the client body itself and the remaining
// adaptors read their answer in the Chat shape only.
func TestShouldUpgradeChatToResponsesServesOnlyWhitelistedChannels(t *testing.T) {
	setEveryChannelPolicy(t)

	for _, channelType := range []int{
		constant.ChannelTypeOpenAI,
		constant.ChannelTypeAzure,
		constant.ChannelTypeCodex,
		constant.ChannelTypeNewAPI,
		constant.ChannelTypeSub2API,
		constant.ChannelTypeMoonshot,
		constant.ChannelTypeDeepSeek,
		constant.ChannelTypeXai,
		constant.ChannelTypeVolcEngine,
		constant.ChannelCloudflare,
	} {
		t.Run(constant.ChannelTypeNames[channelType], func(t *testing.T) {
			assert.True(t, ShouldUpgradeChatToResponses(chatPolicyInfo(channelType), nil))
		})
	}

	for _, channelType := range []int{
		constant.ChannelTypeMistral,
		constant.ChannelType360,
		constant.ChannelTypeAILS,
		constant.ChannelTypeAIProxy,
	} {
		t.Run(constant.ChannelTypeNames[channelType], func(t *testing.T) {
			assert.False(t, ShouldUpgradeChatToResponses(chatPolicyInfo(channelType), nil))
		})
	}
}

// Responses returns one choice per request, so a Chat request that asks for more
// than one stays on the Chat path instead of failing in the converter.
func TestShouldUpgradeChatToResponsesKeepsMultipleChoicesOnChat(t *testing.T) {
	setEveryChannelPolicy(t)
	info := chatPolicyInfo(constant.ChannelTypeOpenAI)

	assert.False(t, ShouldUpgradeChatToResponses(info, &dto.GeneralOpenAIRequest{N: choices(2)}))
	assert.True(t, ShouldUpgradeChatToResponses(info, &dto.GeneralOpenAIRequest{N: choices(1)}))
	assert.True(t, ShouldUpgradeChatToResponses(info, &dto.GeneralOpenAIRequest{}))
	assert.True(t, ShouldUpgradeChatToResponses(info, nil))
}

// aggregatesUpstreamStream names the one channel whose upstream is always an
// event stream the adaptor aggregates itself.
func TestAggregatesUpstreamStream(t *testing.T) {
	assert.True(t, aggregatesUpstreamStream(constant.ChannelTypeAntigravity))
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeGemini, constant.ChannelTypeAnthropic, 0} {
		assert.False(t, aggregatesUpstreamStream(channelType))
	}
}
