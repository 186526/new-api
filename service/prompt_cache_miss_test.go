package service

import (
	"encoding/json"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestPromptCacheExplicitMiss(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	require.NoError(t, db.AutoMigrate(&model.PromptCacheEvent{}))
	for index, raw := range []string{
		`{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":0}}`,
		`{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":50}}`,
		`{"prompt_tokens":100}`,
	} {
		var usage dto.Usage
		require.NoError(t, json.Unmarshal([]byte(raw), &usage))
		info := &relaycommon.RelayInfo{UserId: 7, TokenId: 3, RequestId: []string{"known-miss", "known-hit", "unknown"}[index]}
		charge := textCharge{originUsage: &usage, summary: textQuotaSummary{PromptTokens: 100, CacheTokens: usage.PromptTokensDetails.CachedTokens, ModelRatio: 2, GroupRatio: .5, CacheRatio: .1, Quota: 100}}
		recordPromptCache(nil, info, charge)
	}
	rows, err := model.PromptCacheHours(t.Context(), model.PromptCacheFilter{Start: 1, End: time.Now().Unix() + 3600, UserID: 7})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.EqualValues(t, 2, rows[0].Requests)
	require.Equal(t, .25, *rows[0].HitRate)
}
