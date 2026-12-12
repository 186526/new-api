package deepseek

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
		ChannelMeta:            &relaycommon.ChannelMeta{ChannelBaseUrl: baseURL, UpstreamModelName: "deepseek-chat"},
	}
}

// A Responses body built from a Claude request must reach /responses on the
// bare base URL, where DeepSeek serves the Responses API, rather than the
// Messages endpoint the client's own format names.
func TestGetRequestURLSendsAnUpgradedClaudeRequestToTheResponsesEndpoint(t *testing.T) {
	url, err := (&Adaptor{}).GetRequestURL(upgradedClaudeInfo("https://api.deepseek.invalid"))

	require.NoError(t, err)
	assert.Equal(t, "https://api.deepseek.invalid/responses", url)
}

// Without the upgrade the client's own protocol still decides the path.
func TestGetRequestURLKeepsTheMessagesEndpointWithoutTheUpgrade(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayFormat:            types.RelayFormatClaude,
		RequestConversionChain: []types.RelayFormat{types.RelayFormatClaude},
		ChannelMeta:            &relaycommon.ChannelMeta{ChannelBaseUrl: "https://api.deepseek.invalid", UpstreamModelName: "deepseek-chat"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://api.deepseek.invalid/anthropic/v1/messages", url)
}

// A chat request that was not upgraded keeps the chat endpoint.
func TestGetRequestURLKeepsTheChatEndpoint(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode:   constant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://api.deepseek.invalid", UpstreamModelName: "deepseek-chat"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://api.deepseek.invalid/v1/chat/completions", url)
}
