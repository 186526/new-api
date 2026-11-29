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

// A reasoning model name alone is not evidence that the selected upstream
// refuses sampling parameters. The capability rules describe OpenAI; a channel
// that hosts its own models must receive the client's request intact.
func TestSamplingNarrowingIsScopedToTheChannelsThatRejectIt(t *testing.T) {
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeAzure, constant.ChannelTypeOpenRouter} {
		t.Run(channelName(channelType), func(t *testing.T) {
			got := convertSamplingRequest(t, channelType, "gpt-6-astra")
			assert.NotContains(t, got, "temperature")
			assert.NotContains(t, got, "top_p")
			assert.NotContains(t, got, "logprobs")
			assert.NotContains(t, got, "top_logprobs")
		})
	}
}

func TestOtherOpenAICompatibleChannelsKeepSamplingParameters(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeXinference,
		constant.ChannelType360,
		constant.ChannelTypeLingYiWanWu,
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
