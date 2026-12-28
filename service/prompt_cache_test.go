package service

import (
	"testing"

	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestPromptCacheSavings(t *testing.T) {
	info := &relaycommon.RelayInfo{UserId: 7, TokenId: 3, RequestId: "test"}
	charge := textCharge{summary: textQuotaSummary{
		PromptTokens: 40, CacheTokens: 50, CacheCreationTokens: 10, CacheCreationTokens5m: 5, CacheCreationTokens1h: 5,
		ModelRatio: 2, GroupRatio: .5, CacheRatio: .1, CacheCreationRatio5m: 1.25, CacheCreationRatio1h: 2, IsClaudeUsageSemantic: true, Quota: 61,
	}}
	event := promptCacheEvent(info, charge)
	require.EqualValues(t, 100, event.InputTokens)
	require.Equal(t, 5., *event.ReadQuota)
	require.Equal(t, 16.25, *event.WriteQuota)
	require.Equal(t, 38.75, *event.SavedQuota)
	charge.tieredApplied = true
	require.Nil(t, promptCacheEvent(info, charge).SavedQuota)
	charge.tieredApplied = false
	charge.summary.IsClaudeUsageSemantic = false
	require.Nil(t, promptCacheEvent(info, charge).SavedQuota)
}
