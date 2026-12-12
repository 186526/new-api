package moonshot

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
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
	info := &relaycommon.RelayInfo{
		RelayMode:              relayconstant.RelayModeResponses,
		RelayFormat:            types.RelayFormatClaude,
		RequestURLPath:         "/v1/responses",
		RequestConversionChain: []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses},
		ChannelMeta:            &relaycommon.ChannelMeta{ChannelBaseUrl: baseURL, UpstreamModelName: "kimi-k3"},
	}
	return info
}

// A Responses body built from a Claude request must reach the Responses
// endpoint, not the Messages endpoint the client's own format names.
func TestGetRequestURLSendsAnUpgradedClaudeRequestToTheResponsesEndpoint(t *testing.T) {
	url, err := (&Adaptor{}).GetRequestURL(upgradedClaudeInfo("https://api.moonshot.invalid"))

	require.NoError(t, err)
	assert.Equal(t, "https://api.moonshot.invalid/v1/responses", url)
}

// The coding plan names its own Responses base; the upgrade must keep using it.
func TestGetRequestURLKeepsThePlanResponsesBaseAfterTheUpgrade(t *testing.T) {
	url, err := (&Adaptor{}).GetRequestURL(upgradedClaudeInfo("kimi-coding-plan"))

	require.NoError(t, err)
	assert.Equal(t, "https://api.kimi.com/coding/v1/responses", url)
}

// Without the upgrade the client's own protocol still decides the path.
func TestGetRequestURLKeepsTheMessagesEndpointWithoutTheUpgrade(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayFormat:            types.RelayFormatClaude,
		RequestConversionChain: []types.RelayFormat{types.RelayFormatClaude},
		ChannelMeta:            &relaycommon.ChannelMeta{ChannelBaseUrl: "https://api.moonshot.invalid", UpstreamModelName: "kimi-k3"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://api.moonshot.invalid/anthropic/v1/messages", url)
}

// A plan keeps its Anthropic base for a Claude request that was not upgraded.
func TestGetRequestURLKeepsThePlanClaudeBaseWithoutTheUpgrade(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "kimi-coding-plan", UpstreamModelName: "kimi-k3"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://api.kimi.com/coding/v1/messages", url)
}

// A chat request that was not upgraded keeps the chat endpoint.
func TestGetRequestURLKeepsTheChatEndpoint(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://api.moonshot.invalid", UpstreamModelName: "kimi-k3"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://api.moonshot.invalid/v1/chat/completions", url)
}
