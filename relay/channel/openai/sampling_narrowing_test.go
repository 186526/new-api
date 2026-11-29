package openai

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const samplingBody = `{"temperature":0.2,"top_p":0.8,"logprobs":true,"top_logprobs":5}`

func convertSamplingRequest(t *testing.T, channelType int, model string) map[string]any {
	t.Helper()
	request := &dto.GeneralOpenAIRequest{Model: model}
	require.NoError(t, common.UnmarshalJsonStr(samplingBody, request))
	request.Messages = []dto.Message{{Role: "user", Content: "hi"}}

	info := &relaycommon.RelayInfo{
		OriginModelName: model,
		RelayFormat:     types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       channelType,
			UpstreamModelName: model,
		},
	}
	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, request)
	require.NoError(t, err)

	encoded, err := common.Marshal(converted)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.Unmarshal(encoded, &got))
	return got
}

func channelName(channelType int) string {
	if name := constant.GetChannelTypeName(channelType); name != "" {
		return name
	}
	return fmt.Sprint(channelType)
}

// A reasoning model name alone does not prove the selected upstream refuses
// sampling parameters, but on these channel types the name denotes an OpenAI
// model: OpenAI and Azure serve one, the resellers below are proxies of
// api.openai.com, OpenRouter forwards to OpenAI, and 360, FastGPT and
// LingYiWanWu forward to the provider their operator configured. Sending
// temperature to gpt-6-astra or o3-mini through them gets the same 400 from the
// same model, which the client reads as an upstream fault and retries against a
// degraded channel.
func TestSamplingNarrowingIsScopedToTheChannelsThatRejectIt(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeOpenAI,
		constant.ChannelTypeAzure,
		constant.ChannelTypeOpenAIMax,
		constant.ChannelTypeOhMyGPT,
		constant.ChannelTypeAILS,
		constant.ChannelTypeAIProxy,
		constant.ChannelTypeAPI2GPT,
		constant.ChannelTypeAIGC2D,
		constant.ChannelType360,
		constant.ChannelTypeFastGPT,
		constant.ChannelTypeLingYiWanWu,
		constant.ChannelTypeOpenRouter,
	} {
		t.Run(channelName(channelType), func(t *testing.T) {
			got := convertSamplingRequest(t, channelType, "gpt-6-astra")
			assert.NotContains(t, got, "temperature")
			assert.NotContains(t, got, "top_p")
			assert.NotContains(t, got, "logprobs")
			assert.NotContains(t, got, "top_logprobs")
		})
	}
}

// Xinference and Custom point at a backend the operator chose, so a reasoning
// model name there is not evidence the upstream refuses the parameters. The
// unnamed channel numbers resolve to this adaptor by the default arm of
// common.ChannelType2APIType and are the same case as Custom.
func TestOtherOpenAICompatibleChannelsKeepSamplingParameters(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeXinference,
		constant.ChannelTypeCustom,
	} {
		t.Run(channelName(channelType), func(t *testing.T) {
			got := convertSamplingRequest(t, channelType, "gpt-6-astra")
			assert.Contains(t, got, "temperature", "a non-OpenAI upstream decides for itself")
			assert.Contains(t, got, "top_p")
			assert.Contains(t, got, "logprobs")
			assert.Contains(t, got, "top_logprobs")
		})
	}
}

// The token-limit rewrite and the developer role are not sampling controls;
// they describe the request shape a model name implies, and they keep applying
// on every channel that reuses this adaptor.
func TestNonSamplingModelRulesStillApplyOnEveryChannel(t *testing.T) {
	for _, channelType := range []int{constant.ChannelTypeXinference, constant.ChannelType360} {
		t.Run(channelName(channelType), func(t *testing.T) {
			maxTokens := uint(64)
			request := &dto.GeneralOpenAIRequest{
				Model:     "gpt-5.4",
				MaxTokens: &maxTokens,
				Messages:  []dto.Message{{Role: "system", Content: "be brief"}, {Role: "user", Content: "hi"}},
			}
			info := &relaycommon.RelayInfo{
				OriginModelName: "gpt-5.4",
				RelayFormat:     types.RelayFormatOpenAI,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       channelType,
					UpstreamModelName: "gpt-5.4",
				},
			}
			converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, request)
			require.NoError(t, err)
			body, ok := converted.(*dto.GeneralOpenAIRequest)
			require.True(t, ok)

			assert.Equal(t, "developer", body.Messages[0].Role)
			require.NotNil(t, body.MaxCompletionTokens)
			assert.Equal(t, uint(64), *body.MaxCompletionTokens)
			assert.Nil(t, body.MaxTokens)
		})
	}
}
