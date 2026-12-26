package usageparams

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
)

func TestOpenAIUsageConservesPhysicalContext(t *testing.T) {
	counts := Counts(&dto.Usage{
		PromptTokens: 100, CompletionTokens: 35,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 10, CacheWriteTokens: 30, ImageTokens: 20, AudioTokens: 5,
			CacheWriteTokensDetails: &dto.CacheWriteTokenDetails{TTL12hTokens: 10},
		},
		CompletionTokenDetails: dto.OutputTokenDetails{ImageTokens: 10, AudioTokens: 12},
	})
	priced := map[string]bool{"cr": true, "cc": true, "img": true, "ai": true, "img_o": true, "ao": true}
	result := OpenAI(counts, priced)
	require.EqualValues(t, 100, result.Len)
	require.EqualValues(t, 35, result.P)
	require.EqualValues(t, 13, result.C)
	require.EqualValues(t, 40, result.CC)
	require.Zero(t, result.CC12h)
	priced["cc12h"] = true
	explicit := OpenAI(counts, priced)
	require.Equal(t, result.Len, explicit.Len)
	require.Equal(t, result.P, explicit.P)
	require.EqualValues(t, 20, explicit.CC)
	require.EqualValues(t, 10, explicit.CC12h)
}

func TestClaudeCacheRemainderAndMultiplier(t *testing.T) {
	counts := Counts(&dto.Usage{
		PromptTokens: 10, UsageSemantic: dto.BillingUsageSemanticAnthropic,
		PromptTokensDetails:         dto.InputTokenDetails{CachedTokens: 5, CachedCreationTokens: 15},
		ClaudeCacheCreation5mTokens: 3, ClaudeCacheCreation1hTokens: 5,
	})
	require.EqualValues(t, 10, counts.CC)
	require.EqualValues(t, 5, counts.CC1h)
	result := Anthropic(counts, nil)
	require.EqualValues(t, 30, result.Len)
	require.EqualValues(t, 33, result.P)
	require.Zero(t, result.CC)
	require.Zero(t, result.CC1h)
}
