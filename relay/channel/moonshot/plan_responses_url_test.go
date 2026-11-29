package moonshot

import (
	"strings"
	"testing"

	channelconstant "github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Kimi Code serves Responses natively; the Codex setup names
// https://api.kimi.com/coding/v1 with wire_api "responses"
// (https://www.kimi.com/code/docs/third-party-tools/codex). Every kimi plan in
// the table has to be listed here, so a plan added later fails this test
// instead of silently building a URL from an empty base.
func TestPlanChannelResponsesURL(t *testing.T) {
	wantURLs := map[string]string{
		"kimi-coding-plan": "https://api.kimi.com/coding/v1/responses",
	}
	plans := 0
	for planName := range channelconstant.ChannelSpecialBases {
		if !strings.HasPrefix(planName, "kimi-") {
			continue
		}
		plans++
		wantURL, covered := wantURLs[planName]
		require.Truef(t, covered, "plan %q is in constant.ChannelSpecialBases but has no Responses URL here", planName)
		t.Run(planName, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				RelayMode:   relayconstant.RelayModeResponses,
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

// A plan entry without a Responses base must not yield a host-less URL: the
// request falls back to the old channel-base path instead.
func TestPlanWithoutResponsesBaseFallsBack(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeResponses,
		RelayFormat: types.RelayFormatOpenAIResponses,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "kimi-coding-plan-new"},
	}
	channelconstant.ChannelSpecialBases["kimi-coding-plan-new"] = channelconstant.ChannelSpecialBase{}
	t.Cleanup(func() { delete(channelconstant.ChannelSpecialBases, "kimi-coding-plan-new") })

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "kimi-coding-plan-new/v1/responses", url)
}
