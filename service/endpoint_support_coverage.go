package service

import (
	"strings"

	"github.com/QuantumNous/new-api/setting/model_setting"
)

// ChatResponsesCoverageChannel is the per-channel input of the coverage count:
// the policy selects a channel by its ID or type, and a model pattern matches
// the models the channel serves.
type ChatResponsesCoverageChannel struct {
	ID     int
	Type   int
	Models []string
}

// ChatResponsesCoverage counts the channels a Chat to Responses policy selects.
// The three partitions add up to TotalChannels.
type ChatResponsesCoverage struct {
	TotalChannels int `json:"total_channels"`
	// UpgradeChannels counts the channels that convert a Chat Completions
	// request: the policy selects them, one of their models matches a pattern,
	// and their channel type serves the Responses protocol.
	UpgradeChannels int `json:"upgrade_channels"`
	// PolicyOnlyChannels counts the channels the policy selects whose type does
	// not serve Responses, so a request to them stays on the Chat path.
	PolicyOnlyChannels int `json:"policy_only_channels"`
	SkippedChannels    int `json:"skipped_channels"`
}

// ChatResponsesCoverageOf counts the channels the policy selects. servesResponses
// answers from the channel type alone, which is what the caller can decide
// before a request exists; advancedcustom channels therefore land in
// PolicyOnlyChannels, because whether they convert depends on the route each
// request matches.
func ChatResponsesCoverageOf(
	policy model_setting.ChatCompletionsToResponsesPolicy,
	channels []ChatResponsesCoverageChannel,
	servesResponses func(channelType int) bool,
) ChatResponsesCoverage {
	coverage := ChatResponsesCoverage{TotalChannels: len(channels)}
	for _, channel := range channels {
		if !policySelectsChannelModel(policy, channel) {
			coverage.SkippedChannels++
			continue
		}
		if !servesResponses(channel.Type) {
			coverage.PolicyOnlyChannels++
			continue
		}
		coverage.UpgradeChannels++
	}
	return coverage
}

// policySelectsChannelModel reports whether the policy selects this channel and
// matches one of the models it serves. Both halves are required, because the
// relay asks the same question with the model of the request it holds.
func policySelectsChannelModel(policy model_setting.ChatCompletionsToResponsesPolicy, channel ChatResponsesCoverageChannel) bool {
	if !policy.IsChannelEnabled(channel.ID, channel.Type) {
		return false
	}
	for _, model := range channel.Models {
		if matchAnyModelPattern(policy.ModelPatterns, strings.TrimSpace(model)) {
			return true
		}
	}
	return false
}
