package volcengine

import (
	"strings"
	"testing"

	channelconstant "github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Ark Coding Plan serves Responses under /api/coding/v3, which the Codex
// page names as the OpenAI-compatible base and warns against replacing with
// /api/v3 (https://ark.volcengine.com/region:cn-beijing/docs/coding-plan-personal-ai-codex).
// Every doubao plan in the table has to be listed here, so a plan added later
// fails this test instead of silently building a URL from an empty base.
func TestPlanChannelResponsesURL(t *testing.T) {
	wantURLs := map[string]string{
		"doubao-coding-plan": "https://ark.cn-beijing.volces.com/api/coding/v3/responses",
	}
	plans := 0
	for planName := range channelconstant.ChannelSpecialBases {
		if !strings.HasPrefix(planName, "doubao-") {
			continue
		}
		plans++
		wantURL, covered := wantURLs[planName]
		require.Truef(t, covered, "plan %q is in constant.ChannelSpecialBases but has no Responses URL here", planName)
		t.Run(planName, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				RelayMode:   constant.RelayModeResponses,
				RelayFormat: types.RelayFormatOpenAIResponses,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: planName},
			}

			url, err := (&Adaptor{}).GetRequestURL(info)

			require.NoError(t, err)
			assert.Equal(t, wantURL, url)
		})
	}
	require.Equal(t, len(wantURLs), plans, "the plan list here and constant.ChannelSpecialBases disagree")
}

// A plan entry without a Responses base falls back to the ark path.
func TestPlanWithoutResponsesBaseFallsBack(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode:   constant.RelayModeResponses,
		RelayFormat: types.RelayFormatOpenAIResponses,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "doubao-coding-plan-new"},
	}
	channelconstant.ChannelSpecialBases["doubao-coding-plan-new"] = channelconstant.ChannelSpecialBase{}
	t.Cleanup(func() { delete(channelconstant.ChannelSpecialBases, "doubao-coding-plan-new") })

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "doubao-coding-plan-new/api/v3/responses", url)
}
