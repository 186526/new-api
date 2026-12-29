package service

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDubiasUpstreamEvidence(t *testing.T) {
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI}
	usage := &dto.Usage{PromptTokens: 100}
	usage.PromptTokensDetails.CachedTokens = 50
	for _, format := range []types.RelayFormat{types.RelayFormatGemini, types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		info.RelayFormat = format
		require.Equal(t, 100, *dubiasUpstreamInput(info, usage))
	}
	usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{InputTokens: 10, CacheReadInputTokens: 20, CacheCreationInputTokens: 30, ClaudeCacheCreation5mTokens: 10, ClaudeCacheCreation1hTokens: 20})
	require.Equal(t, 60, *dubiasUpstreamInput(info, usage))
	usage.BillingUsage.Estimated = true
	require.Nil(t, dubiasUpstreamInput(info, usage))
	require.Nil(t, dubiasUpstreamInput(info, nil))
	usage.BillingUsage = nil
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyLocalCountTokens, true)
	_, obs := WithDubiasObservation(context.Background(), nil)
	obs.observeUsage(ctx, info, usage)
	_, input := obs.Snapshot()
	require.Nil(t, input)
}

func TestDubiasRefundAndCancellation(t *testing.T) {
	_, obs := WithDubiasObservation(context.Background(), nil)
	obs.record("pending", -1)
	obs.fee(12)
	obs.fee(12)
	pending, _ := obs.Snapshot()
	require.Nil(t, pending.Quota)
	obs.refund(model.RefundCompleted, 0)
	obs.refund(model.RefundCompleted, 0)
	receipt, _ := obs.Snapshot()
	require.Equal(t, 0, *receipt.Quota)
	require.Equal(t, "refunded", receipt.State)
	require.Equal(t, 12, receipt.Extra)
	_, obs = WithDubiasObservation(context.Background(), nil)
	session := BillingSession{dubias: obs, relayInfo: &relaycommon.RelayInfo{ClientCanceledUpstream: true}, preConsumedQuota: 90}
	require.NoError(t, session.Settle(90))
	require.NoError(t, session.Settle(90))
	receipt, _ = obs.Snapshot()
	require.Equal(t, 90, *receipt.Quota)
	require.Equal(t, "canceled", receipt.State)
}

func TestDubiasSubscriptionAppliedAmount(t *testing.T) {
	_, obs := WithDubiasObservation(context.Background(), nil)
	info := &relaycommon.RelayInfo{BillingSource: BillingSourceSubscription, SubscriptionPostDelta: 15}
	session := BillingSession{dubias: obs, relayInfo: info, preConsumedQuota: 55}
	require.NoError(t, session.Settle(55))
	receipt, _ := obs.Snapshot()
	require.Equal(t, 70, *receipt.Quota)
}

func TestDubiasDistinctChildCharges(t *testing.T) {
	_, obs := WithDubiasObservation(context.Background(), nil)
	obs.record("settled", 75)
	obs.operation("first").record("settled", 9)
	obs.operation("first").record("settled", 9)
	obs.operation("second").record("pending", -1)
	receipt, _ := obs.Snapshot()
	require.Equal(t, "unknown", receipt.State)
	obs.operation("second").refund(model.RefundCompleted, 0)
	receipt, _ = obs.Snapshot()
	require.Equal(t, "settled", receipt.State)
	require.Equal(t, 75, *receipt.Quota)
	require.Equal(t, 9, receipt.Extra)
}
