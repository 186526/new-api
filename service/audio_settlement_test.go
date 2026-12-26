package service

import (
	"testing"
	"time"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestAudioPerRequestSettlement(t *testing.T) {
	checkAudioRequestSettlement(t, "/v1/audio/speech", "tts-1")
}

func TestRealtimePerRequestSettlement(t *testing.T) {
	checkAudioRequestSettlement(t, "/v1/realtime", "gpt-4o-realtime-preview")
}

func checkAudioRequestSettlement(t *testing.T, path, model string) {
	t.Helper()
	t.Run("priced", func(t *testing.T) {
		verifyAudioUsage(t, path, model, types.SessionUsage{Requests: 1, Quota: 7_500, CostUSD: 0.015, OutputTokens: 20, TotalTokens: 20})
	})
	t.Run("zero usage", func(t *testing.T) {
		verifyAudioUsage(t, path, model, types.SessionUsage{Requests: 1})
	})
}

func verifyAudioUsage(t *testing.T, path, model string, expected types.SessionUsage) {
	t.Helper()
	truncate(t)
	setupSessionUsage(t)
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })

	const initial, charge = 20_000, 7_500
	ctx := usageRequest(path, "flat-price", "")
	userID, tokenID := ctx.GetInt("id"), ctx.GetInt("token_id")
	seedUser(t, userID, initial)
	seedToken(t, tokenID, userID, model, initial)
	seedChannel(t, userID)
	info := &relaycommon.RelayInfo{
		UserId: userID, TokenId: tokenID, TokenKey: model, RequestId: ctx.GetString(common.RequestIdKey),
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: userID}, OriginModelName: model, StartTime: time.Now(),
		PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.02, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 0.75}},
	}
	info.UserSetting.BillingPreference = "wallet_only"
	info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
	require.Nil(t, PreConsumeBilling(ctx, charge, info))
	tokens := int(expected.OutputTokens)
	if path == "/v1/realtime" {
		usage := &dto.RealtimeUsage{TotalTokens: tokens, OutputTokens: tokens}
		usage.OutputTokenDetails.AudioTokens = tokens
		for range 2 {
			require.NoError(t, PreWssConsumeQuota(ctx, info, usage))
			require.Equal(t, charge, info.Billing.GetPreConsumedQuota())
		}
		PostWssConsumeQuota(ctx, info, model, usage, nil)
	} else {
		usage := &dto.Usage{TotalTokens: tokens, CompletionTokens: tokens}
		usage.CompletionTokenDetails.AudioTokens = tokens
		PostAudioConsumeQuota(ctx, info, usage, nil)
	}
	require.Equal(t, initial-int(expected.Quota), getUserQuota(t, userID))
	require.EqualValues(t, expected.Quota, getTokenUsedQuota(t, tokenID))
	require.EqualValues(t, expected.Quota, getChannelUsedQuota(t, userID))
	log := getLastLog(t)
	require.NotNil(t, log)
	require.EqualValues(t, expected.Quota, log.Quota)
	next := usageRequest("/v1/responses", "flat-price", "")
	require.Equal(t, &expected, ReadSessionUsage(next))
}
