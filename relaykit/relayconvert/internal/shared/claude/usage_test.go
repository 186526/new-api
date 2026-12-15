package claude

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Anthropic clients read usage.output_tokens_details.thinking_tokens directly
// to count reasoning consumption; without the field every thinking request
// reports zero there. Deleting the assignment in UsageFromOpenAI fails this.
func TestUsageFromOpenAIReportsThinkingTokens(t *testing.T) {
	tests := []struct {
		name       string
		reasoning  int
		output     int
		wantDetail bool
		wantTokens int
	}{
		{name: "reasoning fits inside output", reasoning: 40, output: 40, wantDetail: true, wantTokens: 40},
		{name: "reasoning below output", reasoning: 12, output: 40, wantDetail: true, wantTokens: 12},
		{name: "reasoning above output is clamped", reasoning: 120, output: 40, wantDetail: true, wantTokens: 40},
		{name: "reasoning without output tokens reports none", reasoning: 40, output: 0, wantDetail: false},
		{name: "zero reasoning omits the field", reasoning: 0, output: 40, wantDetail: false},
		{name: "negative reasoning is clamped to zero", reasoning: -5, output: 40, wantDetail: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usage := UsageFromOpenAI(&dto.Usage{
				CompletionTokens: tt.output,
				CompletionTokenDetails: dto.OutputTokenDetails{
					ReasoningTokens: tt.reasoning,
				},
			})
			require.NotNil(t, usage)
			assert.Equal(t, tt.output, usage.OutputTokens)
			if !tt.wantDetail {
				assert.Nil(t, usage.OutputTokensDetails)
				assert.Equal(t, 0, usage.GetThinkingTokens())
				return
			}
			require.NotNil(t, usage.OutputTokensDetails)
			assert.Equal(t, tt.wantTokens, usage.OutputTokensDetails.ThinkingTokens)
			// The reported detail and the getter must agree, so a client reading
			// either one never sees thinking_tokens above output_tokens.
			assert.Equal(t, tt.wantTokens, usage.GetThinkingTokens())
			assert.LessOrEqual(t, usage.OutputTokensDetails.ThinkingTokens, usage.OutputTokens)
		})
	}
}

// The wire shape matters: Claude Code parses the nested object, not the getter.
// Leaving the field unset keeps output_tokens_details out of the JSON entirely.
func TestUsageFromOpenAIThinkingTokensWireShape(t *testing.T) {
	encoded, err := json.Marshal(UsageFromOpenAI(&dto.Usage{
		CompletionTokens:       40,
		CompletionTokenDetails: dto.OutputTokenDetails{ReasoningTokens: 40},
	}))
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"output_tokens_details":{"thinking_tokens":40}`)

	encoded, err = json.Marshal(UsageFromOpenAI(&dto.Usage{CompletionTokens: 40}))
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "output_tokens_details")
}

// A first request that writes the prompt cache reports the writes in the
// OpenAI-style cache_write_tokens field. Reporting the total in
// cache_creation_input_tokens while the 5m/1h split stayed zero sent readers of
// usage.cache_creation an empty object.
func TestUsageFromOpenAISplitsCacheWritesReportedAsCacheWriteTokens(t *testing.T) {
	usage := UsageFromOpenAI(&dto.Usage{
		PromptTokens:     3619,
		CompletionTokens: 36,
		PromptTokensDetails: dto.InputTokenDetails{
			CacheWriteTokens: 1536,
		},
	})
	require.NotNil(t, usage)
	assert.Equal(t, 1536, usage.CacheCreationInputTokens)
	require.NotNil(t, usage.CacheCreation)
	assert.Equal(t, 1536, usage.CacheCreation.Ephemeral5mInputTokens)
	assert.Equal(t, 0, usage.CacheCreation.Ephemeral1hInputTokens)
	assert.Equal(t, 1536, usage.GetCacheCreationTotalTokens())
}

// An upstream that reports the split keeps it; the remainder of the total is
// attributed to the 5m bucket, the default Claude cache lifetime.
func TestUsageFromOpenAIPreservesReportedCacheCreationSplit(t *testing.T) {
	usage := UsageFromOpenAI(&dto.Usage{
		CompletionTokens:            5,
		ClaudeCacheCreation5mTokens: 1000,
		ClaudeCacheCreation1hTokens: 36,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedCreationTokens: 1536,
		},
	})
	require.NotNil(t, usage)
	assert.Equal(t, 1536, usage.CacheCreationInputTokens)
	require.NotNil(t, usage.CacheCreation)
	assert.Equal(t, 1500, usage.CacheCreation.Ephemeral5mInputTokens)
	assert.Equal(t, 36, usage.CacheCreation.Ephemeral1hInputTokens)
}

// A request that only reads the cache reports no writes, so the split object
// stays absent instead of appearing as a pair of zeros.
func TestUsageFromOpenAIReadsWithoutWritesHaveNoCacheCreationSplit(t *testing.T) {
	usage := UsageFromOpenAI(&dto.Usage{
		PromptTokens:     3619,
		CompletionTokens: 36,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 2921,
		},
	})
	require.NotNil(t, usage)
	assert.Equal(t, 0, usage.CacheCreationInputTokens)
	assert.Nil(t, usage.CacheCreation)
	assert.Equal(t, 2921, usage.CacheReadInputTokens)
}
