package service

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
)

// servesChatResponsesTypes mirrors the shape the relay whitelist has: a fixed
// set of channel types, so a test channel outside it lands in policy_only.
func servesChatResponsesTypes(channelType int) bool {
	return channelType == 1 || channelType == 14
}

func coverageChannels() []ChatResponsesCoverageChannel {
	return []ChatResponsesCoverageChannel{
		{ID: 1, Type: 1, Models: []string{"gpt-4o", "gpt-4o-mini"}},
		{ID: 2, Type: 1, Models: []string{"claude-3-5-sonnet"}},
		{ID: 3, Type: 14, Models: []string{"deepseek-chat"}},
		{ID: 4, Type: 24, Models: []string{"mistral-large"}},
		{ID: 5, Type: 1, Models: []string{"gpt-4o"}},
	}
}

func TestChatResponsesCoverageAllChannelsCountsEveryMatchedModel(t *testing.T) {
	policy := model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       true,
		AllChannels:   true,
		ModelPatterns: []string{`^gpt-4`},
	}

	coverage := ChatResponsesCoverageOf(policy, coverageChannels(), servesChatResponsesTypes)

	assert.Equal(t, ChatResponsesCoverage{
		TotalChannels:   5,
		UpgradeChannels: 2,
		// Channels 2, 3 and 4 are selected by all_channels but their only model
		// does not match the pattern.
		PolicyOnlyChannels: 0,
		SkippedChannels:    3,
	}, coverage)
}

func TestChatResponsesCoveragePolicyOnlyTypeStaysOutOfTheUpgradeCount(t *testing.T) {
	policy := model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       true,
		AllChannels:   true,
		ModelPatterns: []string{`.*`},
	}

	coverage := ChatResponsesCoverageOf(policy, coverageChannels(), servesChatResponsesTypes)

	assert.Equal(t, 5, coverage.TotalChannels)
	assert.Equal(t, 4, coverage.UpgradeChannels, "types 1 and 14 serve Responses")
	assert.Equal(t, 1, coverage.PolicyOnlyChannels, "type 24 is selected but does not upgrade")
	assert.Equal(t, 0, coverage.SkippedChannels)
}

func TestChatResponsesCoverageWhitelistCountsOnlyListedChannels(t *testing.T) {
	policy := model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       true,
		AllChannels:   false,
		ChannelIDs:    []int{3, 4},
		ModelPatterns: []string{`.*`},
	}

	coverage := ChatResponsesCoverageOf(policy, coverageChannels(), servesChatResponsesTypes)

	assert.Equal(t, ChatResponsesCoverage{
		TotalChannels:      5,
		UpgradeChannels:    1,
		PolicyOnlyChannels: 1,
		SkippedChannels:    3,
	}, coverage)
}

func TestChatResponsesCoverageChannelTypesWhitelist(t *testing.T) {
	policy := model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       true,
		ChannelTypes:  []int{24},
		ModelPatterns: []string{`^mistral`},
	}

	coverage := ChatResponsesCoverageOf(policy, coverageChannels(), servesChatResponsesTypes)

	assert.Equal(t, 1, coverage.PolicyOnlyChannels)
	assert.Equal(t, 4, coverage.SkippedChannels)
	assert.Equal(t, 0, coverage.UpgradeChannels)
}

func TestChatResponsesCoverageDisabledPolicySkipsEveryChannel(t *testing.T) {
	policy := model_setting.ChatCompletionsToResponsesPolicy{
		Enabled:       false,
		AllChannels:   true,
		ModelPatterns: []string{`.*`},
	}

	coverage := ChatResponsesCoverageOf(policy, coverageChannels(), servesChatResponsesTypes)

	assert.Equal(t, 5, coverage.SkippedChannels)
	assert.Equal(t, 0, coverage.UpgradeChannels)
	assert.Equal(t, 0, coverage.PolicyOnlyChannels)
}
