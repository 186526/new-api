package relay

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSettleContextCompactionUsageFoldsTheSummaryRound(t *testing.T) {
	info := &relaycommon.RelayInfo{
		ContextCompactionUsage: &dto.Usage{PromptTokens: 900, CompletionTokens: 100, TotalTokens: 1000},
	}
	answer := &dto.Usage{PromptTokens: 50, CompletionTokens: 20, TotalTokens: 70}

	merged := settleContextCompactionUsage(info, answer)
	require.NotNil(t, merged)
	assert.Equal(t, 950, merged.PromptTokens)
	assert.Equal(t, 120, merged.CompletionTokens)
	assert.Equal(t, 1070, merged.TotalTokens)
	assert.Nil(t, info.ContextCompactionUsage)
}

func TestSettleContextCompactionUsageWithoutASummaryLeavesUsageAlone(t *testing.T) {
	answer := &dto.Usage{PromptTokens: 5}
	assert.Equal(t, answer, settleContextCompactionUsage(&relaycommon.RelayInfo{}, answer))

	info := &relaycommon.RelayInfo{ContextCompactionUsage: &dto.Usage{PromptTokens: 7}}
	created := settleContextCompactionUsage(info, nil)
	require.NotNil(t, created)
	assert.Equal(t, 7, created.PromptTokens)
}

func TestContextCompactionKeepsTheSummaryAsOneCharge(t *testing.T) {
	info := &relaycommon.RelayInfo{
		ContextCompaction:      &relaycommon.ContextCompaction{ReplacedTurns: 3, PromptTokens: 900, CompletionTokens: 100},
		ContextCompactionUsage: &dto.Usage{PromptTokens: 900, CompletionTokens: 100, TotalTokens: 1000},
	}

	final := settleContextCompactionUsage(info, &dto.Usage{PromptTokens: 50, CompletionTokens: 20, TotalTokens: 70})
	require.NotNil(t, final)
	assert.Equal(t, 950, final.PromptTokens)
	assert.Equal(t, 120, final.CompletionTokens)
	assert.Equal(t, 1070, final.TotalTokens)
	assert.NotNil(t, info.ContextCompaction, "the log still explains the extra tokens")
	assert.Equal(t, 3, info.ContextCompaction.ReplacedTurns)
	assert.Nil(t, info.ContextCompactionUsage, "a second settlement must not fold the round again")
	again := settleContextCompactionUsage(info, final)
	assert.Equal(t, final, again)
}
