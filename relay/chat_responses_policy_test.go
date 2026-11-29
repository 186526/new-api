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

// A global policy that upgrades every channel must leave an advancedcustom
// channel whose matched route declares an entry converter alone: the route's
// converter already decides the upstream protocol, and inserting Responses ahead
// of it would send a format the route never declared.
func TestShouldUpgradeChatToResponsesSkipsAdvancedCustomEntryConverters(t *testing.T) {
	upgradeEveryChannel := model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       true,
		AllChannels:   true,
		ModelPatterns: []string{"upstream-model"},
	}
	setChatResponsesPolicy(t, upgradeEveryChannel)

	advancedCustom := func(converter string) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{
			OriginModelName: "upstream-model",
			RequestURLPath:  "/v1/chat/completions",
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelId:   7,
				ChannelType: constant.ChannelTypeAdvancedCustom,
				ChannelOtherSettings: dto.ChannelOtherSettings{
					AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
						IncomingPath: "/v1/chat/completions",
						Converter:    converter,
					}}},
				},
			},
		}
	}

	for _, converter := range []string{
		relayconvert.ConverterOpenAIChatToClaudeMessages,
		relayconvert.ConverterOpenAIChatToGeminiContent,
		relayconvert.ConverterOpenAIChatToOpenAIResponses,
		relayconvert.ConverterClaudeMessagesToOpenAIChat,
		relayconvert.ConverterGeminiContentToOpenAIChat,
	} {
		t.Run(converter, func(t *testing.T) {
			assert.False(t, ShouldUpgradeChatToResponses(advancedCustom(converter)))
		})
	}

	t.Run("route without a converter still upgrades", func(t *testing.T) {
		assert.True(t, ShouldUpgradeChatToResponses(advancedCustom("none")))
	})

	t.Run("another channel type is unaffected", func(t *testing.T) {
		info := advancedCustom(relayconvert.ConverterOpenAIChatToClaudeMessages)
		info.ChannelType = constant.ChannelTypeOpenAI
		assert.True(t, ShouldUpgradeChatToResponses(info))
	})

	t.Run("a policy that does not cover the channel never upgrades", func(t *testing.T) {
		setChatResponsesPolicy(t, model_setting.ChatCompletionsToResponsesPolicy{
			Enabled:       true,
			ChannelIDs:    []int{7},
			ModelPatterns: []string{"upstream-model"},
		})
		info := advancedCustom("none")
		info.ChannelId = 8
		assert.False(t, ShouldUpgradeChatToResponses(info))
	})

	t.Run("a nil relay info never upgrades", func(t *testing.T) {
		assert.False(t, ShouldUpgradeChatToResponses(nil))
	})

	t.Run("the advanced custom channel does not upgrade when the policy is off", func(t *testing.T) {
		setChatResponsesPolicy(t, model_setting.ChatCompletionsToResponsesPolicy{})
		assert.False(t, ShouldUpgradeChatToResponses(advancedCustom("none")))
	})
}

// aggregatesUpstreamStream names the one channel whose upstream is always an
// event stream the adaptor aggregates itself.
func TestAggregatesUpstreamStream(t *testing.T) {
	assert.True(t, aggregatesUpstreamStream(constant.ChannelTypeAntigravity))
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeGemini, constant.ChannelTypeAnthropic, 0} {
		assert.False(t, aggregatesUpstreamStream(channelType))
	}
}
