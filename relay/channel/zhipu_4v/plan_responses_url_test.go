package zhipu_4v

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

// The glm coding plans serve Responses from their own root: chat answers at
// /api/coding/paas/v4 but Responses at /api/v1
// (https://docs.bigmodel.cn/cn/coding-plan/tool/codex). Every glm plan in the
// table has to be listed here, so a plan added later fails this test instead
// of silently building a URL from an empty base.
func TestPlanChannelResponsesURL(t *testing.T) {
	wantURLs := map[string]string{
		"glm-coding-plan":               "https://open.bigmodel.cn/api/v1/responses",
		"glm-coding-plan-international": "https://api.z.ai/api/v1/responses",
	}
	plans := 0
	for planName := range channelconstant.ChannelSpecialBases {
		if !strings.HasPrefix(planName, "glm-") {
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

// A plan entry without a Responses base falls back to the documented root.
func TestPlanWithoutResponsesBaseFallsBack(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeResponses,
		RelayFormat: types.RelayFormatOpenAIResponses,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "glm-coding-plan-new"},
	}
	channelconstant.ChannelSpecialBases["glm-coding-plan-new"] = channelconstant.ChannelSpecialBase{}
	t.Cleanup(func() { delete(channelconstant.ChannelSpecialBases, "glm-coding-plan-new") })

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "glm-coding-plan-new/api/v1/responses", url)
}

// A plain zhipu channel keeps the Responses root the platform documents.
func TestPlainChannelResponsesURL(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeResponses,
		RelayFormat: types.RelayFormatOpenAIResponses,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://open.bigmodel.cn"},
	}

	url, err := (&Adaptor{}).GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://open.bigmodel.cn/api/v1/responses", url)
}
