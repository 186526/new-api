package volcengine

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// upgradedClaudeInfo is the relay state of a /v1/messages request the relay
// converted to the Responses protocol: relay/claude_handler.go hands it to
// textRequestViaResponses, which appends "openai_responses" to the conversion
// chain and sets RelayModeResponses and the request path, while RelayFormat
// stays "claude" because the client still speaks the Messages protocol.
func upgradedClaudeInfo(baseURL string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayMode:              constant.RelayModeResponses,
		RelayFormat:            types.RelayFormatClaude,
		RequestURLPath:         "/v1/responses",
		RequestConversionChain: []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses},
		ChannelMeta:            &relaycommon.ChannelMeta{ChannelBaseUrl: baseURL, UpstreamModelName: "doubao-seed-1-6"},
	}
}

// A Responses body built from a Claude request must reach the Responses
// endpoint. The Claude branch would otherwise address it to the chat endpoint,
// which serves a different protocol.
func TestGetRequestURLSendsAnUpgradedClaudeRequestToTheResponsesEndpoint(t *testing.T) {
	url, err := (&Adaptor{}).GetRequestURL(upgradedClaudeInfo("https://ark.cn-beijing.volces.com"))

	require.NoError(t, err)
	assert.Equal(t, "https://ark.cn-beijing.volces.com/api/v3/responses", url)
}

// The coding plan names its own Responses base; the upgrade must keep using it.
func TestGetRequestURLKeepsThePlanResponsesBaseAfterTheUpgrade(t *testing.T) {
	url, err := (&Adaptor{}).GetRequestURL(upgradedClaudeInfo("doubao-coding-plan"))

	require.NoError(t, err)
	assert.Equal(t, "https://ark.cn-beijing.volces.com/api/coding/v3/responses", url)
}

// Without the upgrade a Claude request is converted into a chat body, which the
// chat endpoint serves.
func TestGetRequestURLKeepsTheChatEndpointWithoutTheUpgrade(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayFormat:            types.RelayFormatClaude,
		RequestConversionChain: []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI},
		ChannelMeta:            &relaycommon.ChannelMeta{ChannelBaseUrl: "https://ark.cn-beijing.volces.com", UpstreamModelName: "doubao-seed-1-6"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://ark.cn-beijing.volces.com/api/v3/chat/completions", url)
}

// A plan keeps its Anthropic base for a Claude request that was not upgraded.
func TestGetRequestURLKeepsThePlanClaudeBaseWithoutTheUpgrade(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "doubao-coding-plan", UpstreamModelName: "doubao-seed-1-6"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://ark.cn-beijing.volces.com/api/coding/v1/messages", url)
}

// A chat request that was not upgraded keeps the chat endpoint.
func TestGetRequestURLKeepsTheChatEndpointForAChatRequest(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode:   constant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://ark.cn-beijing.volces.com", UpstreamModelName: "doubao-seed-1-6"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://ark.cn-beijing.volces.com/api/v3/chat/completions", url)
}
