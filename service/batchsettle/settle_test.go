package batchsettle

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/batch_settlement_setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/require"
)

const mixedOutput = "" +
	`{"custom_id":"one","response":{"status_code":200,"body":{"model":"gpt-4o","usage":{"prompt_tokens":100,"completion_tokens":20}}}}` + "\n" +
	`{"custom_id":"failed","response":{"status_code":400,"body":{"model":"gpt-4o","usage":{"prompt_tokens":900,"completion_tokens":900}}}}` + "\n" +
	`{"custom_id":"two","response":{"status_code":201,"body":{"model":"gpt-4o-mini","usage":{"prompt_tokens":200,"completion_tokens":30}}}}` + "\n"

func TestSettleChargesOnlySuccessfulUsageLines(t *testing.T) {
	record := testRecord()
	record.PrechargedQuota = 1000
	result := settleWithPrices(t, record, mixedOutput, map[string]int{
		"gpt-4o":      100,
		"gpt-4o-mini": 200,
	})

	require.True(t, result.Passed)
	require.Equal(t, 2, result.PassCount)
	require.Equal(t, 300, result.Charged)
	require.Equal(t, 700, result.RefundQuota)
	require.Equal(t, 300, result.PromptTokens)
	require.Equal(t, 50, result.CompletionTokens)
	require.False(t, result.Unbilled)
}

func TestSettleUsesPerRequestPrechargeWhenOutputHasNoUsage(t *testing.T) {
	record := testRecord()
	record.PrechargedQuota = 1000
	output := `{"response":{"status_code":200,"body":{"model":"gpt-4o"}}}` + "\n"
	result := settleWithPrices(t, record, output, map[string]int{"gpt-4o": 100})

	require.True(t, result.Passed)
	require.False(t, result.Unbilled)
	require.Equal(t, 1, result.PassCount)
	require.Equal(t, common.QuotaFromFloat(batch_settlement_setting.Get().PrechargePerRequest), result.Charged)
	require.Equal(t, 1000-result.Charged, result.RefundQuota)
}

func TestSettleReportsAdditionalQuotaAbovePrecharge(t *testing.T) {
	record := testRecord()
	record.PrechargedQuota = 50
	result := settleWithPrices(t, record, mixedOutput, map[string]int{
		"gpt-4o":      100,
		"gpt-4o-mini": 200,
	})
	require.Equal(t, 300, result.Charged)
	require.Zero(t, result.RefundQuota)
	require.Equal(t, 250, result.AdditionalQuota)
}

func TestSettleKeepsPrechargeWhenOutputCannotBeRead(t *testing.T) {
	record := testRecord()
	record.PrechargedQuota = 1000
	previous := PriceUsage
	PriceUsage = func(_ context.Context, _ Record, _ string, _ *dto.Usage) (int, error) {
		return 0, nil
	}
	t.Cleanup(func() { PriceUsage = previous })

	result, err := Settle(context.Background(), record, strings.NewReader(strings.Repeat("x", 9<<20)))
	require.NoError(t, err)
	require.Equal(t, 1000, result.Charged)
	require.Equal(t, record.RequestCount, result.PassCount)
	require.Zero(t, result.RefundQuota)
}

func TestSettleUsesRecordModelWhenOutputOmitsIt(t *testing.T) {
	record := testRecord()
	record.PrechargedQuota = 100
	output := `{"response":{"status_code":200,"body":{"usage":{"prompt_tokens":1,"completion_tokens":1}}}}` + "\n"
	result := settleWithPrices(t, record, output, map[string]int{"gpt-4o": 100})
	require.Equal(t, 1, result.PassCount)
	require.Equal(t, 100, result.Charged)
}

func TestPriceBatchUsageEvaluatesTieredExpression(t *testing.T) {
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	saved := *settings
	t.Cleanup(func() { *settings = saved })
	*settings = billing_setting.BillingSetting{
		BillingMode: map[string]string{"batch-tier": billing_setting.BillingModeTieredExpr},
		BillingExpr: map[string]string{"batch-tier": `p * 2 + c * 4`},
	}
	require.Equal(t, billing_setting.BillingModeTieredExpr, billing_setting.GetBillingMode("batch-tier"))
	expression, ok := billing_setting.GetBillingExpr("batch-tier")
	require.True(t, ok)

	quota, err := PriceBatchUsage(context.Background(), Record{Group: "default"}, "batch-tier", &dto.Usage{
		PromptTokens: 1000, CompletionTokens: 500,
	})
	require.NoError(t, err)
	require.NotEmpty(t, expression)
	require.Equal(t, 2000, quota)
}

func TestPriceBatchUsageEvaluatesLegacyRatio(t *testing.T) {
	useRatioPrices(t, "batch-ratio", 2, 3)
	quota, err := PriceBatchUsage(context.Background(), Record{Group: "default"}, "batch-ratio", &dto.Usage{
		PromptTokens: 100, CompletionTokens: 10,
	})
	require.NoError(t, err)
	require.Equal(t, 260, quota)
}
