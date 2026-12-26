package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
)

func TestChatTemperatureOverrideMatchesRoundTrip(t *testing.T) {
	const body = `{"model":"gpt-4o","temperature":0.8,"messages":[{"role":"user","content":"hello"}]}`
	makeInfo := func() *relaycommon.RelayInfo {
		_, info := chatResponsesContext(t, body, dto.ChannelSettings{}, dto.ChannelOtherSettings{}, "https://api.openai.com")
		info.ParamOverride = map[string]any{"temperature": 0.0}
		info.HeadersOverride = map[string]any{"X-Keep-Me": "keep"}
		info.ParamOverrideAudit = []string{"previous"}
		return info
	}
	info := makeInfo()
	request := info.Request.(*dto.GeneralOpenAIRequest)
	_, eligible := chatTemperatureOverride(request, info)
	require.True(t, eligible)
	actual, applied, apiErr := prepareChatOverride(request, info)
	require.Nil(t, apiErr)
	require.True(t, applied)
	require.Equal(t, 0.8, *request.Temperature)
	require.Equal(t, 0.0, *actual.Temperature)

	reference := makeInfo()
	raw, err := common.Marshal(reference.Request)
	require.NoError(t, err)
	raw, err = relaycommon.RemoveDisabledFields(raw, reference.ChannelOtherSettings, reference.ChannelSetting.PassThroughBodyEnabled, relaycommon.TargetRequestFieldsFor(reference))
	require.NoError(t, err)
	raw, err = relaycommon.ApplyParamOverrideWithRelayInfo(raw, reference)
	require.NoError(t, err)
	var expected dto.GeneralOpenAIRequest
	require.NoError(t, common.Unmarshal(raw, &expected))
	require.Equal(t, &expected, actual)
	require.Equal(t, reference.ParamOverrideAudit, info.ParamOverrideAudit)
	require.Equal(t, reference.RuntimeHeadersOverride, info.RuntimeHeadersOverride)
	require.Equal(t, reference.UseRuntimeHeadersOverride, info.UseRuntimeHeadersOverride)
}

func TestChatTemperatureOverrideUsesFullFilterWhenRequired(t *testing.T) {
	const body = `{"model":"gpt-4o","service_tier":"priority","messages":[]}`
	_, info := chatResponsesContext(t, body, dto.ChannelSettings{}, dto.ChannelOtherSettings{}, "https://api.openai.com")
	info.ParamOverride = map[string]any{"temperature": 0.25}
	request := info.Request.(*dto.GeneralOpenAIRequest)
	_, eligible := chatTemperatureOverride(request, info)
	require.False(t, eligible)
	filtered, applied, apiErr := prepareChatOverride(request, info)
	require.Nil(t, apiErr)
	require.True(t, applied)
	require.Empty(t, filtered.ServiceTier)
	require.Equal(t, 0.25, *filtered.Temperature)
	require.NotEmpty(t, request.ServiceTier)
	info.ParamOverride["top_p"] = 0.5
	_, eligible = chatTemperatureOverride(filtered, info)
	require.False(t, eligible)
}
