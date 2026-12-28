package batchsettle

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/setting/batch_settlement_setting"
	"github.com/186526/new-api/setting/billing_setting"
	"github.com/186526/new-api/setting/config"
	"github.com/stretchr/testify/require"
)

const mixedOutput = "" +
	`{"custom_id":"one","response":{"status_code":200,"body":{"model":"gpt-4o","usage":{"prompt_tokens":100,"completion_tokens":20}}}}` + "\n" +
	`{"custom_id":"failed","response":{"status_code":400,"body":{"model":"gpt-4o","usage":{"prompt_tokens":900,"completion_tokens":900}}}}` + "\n" +
	`{"custom_id":"two","response":{"status_code":201,"body":{"model":"gpt-4o-mini","usage":{"prompt_tokens":200,"completion_tokens":30}}}}` + "\n"

func TestMeasureUsageIgnoresPricingAndPropagatesReadErrors(t *testing.T) {
	result, err := MeasureUsage(t.Context(), strings.NewReader(mixedOutput))
	require.NoError(t, err)
	require.Equal(t, 2, result.PassCount)
	require.Equal(t, 300, result.InputTokens())
	require.Equal(t, 50, result.CompletionTokens)
	require.Zero(t, result.Charged)

	partial := io.MultiReader(strings.NewReader(mixedOutput), iotest.ErrReader(io.ErrUnexpectedEOF))
	result, err = MeasureUsage(t.Context(), partial)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Zero(t, result)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = MeasureUsage(ctx, strings.NewReader(mixedOutput))
	require.ErrorIs(t, err, context.Canceled)
}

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

func TestSettleNormalizesResponsesBeforePricing(t *testing.T) {
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	saved := *settings
	t.Cleanup(func() { *settings = saved })
	*settings = billing_setting.BillingSetting{
		BillingMode: map[string]string{"batch-responses": billing_setting.BillingModeTieredExpr},
		BillingExpr: map[string]string{"batch-responses": `p * 2 + c * 4 + cr + cc * 8`},
	}
	record := testRecord()
	record.Endpoint = "responses"
	record.Model = "batch-responses"
	output := `{"response":{"status_code":200,"body":{"usage":{"input_tokens":1000,"output_tokens":500,"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":50}}}}}
{"response":{"status_code":200,"body":{"usage":{"input_tokens":100,"output_tokens":40,"input_tokens_details":{"cached_tokens":10,"cache_write_tokens":5}}}}}
{"response":{"status_code":400,"body":{"usage":{"input_tokens":500,"input_tokens_details":{"cached_tokens":80}}}}}`
	result, err := Settle(t.Context(), record, strings.NewReader(output))
	require.NoError(t, err)
	// 935 uncached input, 540 output, 110 reads and 55 writes at 500k quota per USD.
	require.Equal(t, 2290, result.Charged)
	require.Equal(t, 1100, result.PromptTokens)
	require.Equal(t, 1100, result.InputTokens())
	require.Equal(t, 540, result.CompletionTokens)
	require.Equal(t, 110, result.CacheReadTokens)
	require.Equal(t, 55, result.CacheWriteTokens)
}

func TestSettlePrefersBillingUsageAndPreservesCacheSemantics(t *testing.T) {
	output := `{"response":{"status_code":200,"body":{"usage":{"input_tokens":999,"billing_usage":{"source":"claude_messages","claude_usage":{"input_tokens":8,"output_tokens":2,"cache_read_input_tokens":4,"cache_creation_input_tokens":3}}}}}}
{"response":{"status_code":200,"body":{"usage":{"prompt_tokens":25,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":9,"cached_creation_tokens":5,"cache_write_tokens":5}}}}}`
	result := settleWithPrices(t, testRecord(), output, map[string]int{"gpt-4o": 100})
	require.Equal(t, 33, result.PromptTokens)
	require.Equal(t, 40, result.InputTokens())
	require.Equal(t, 3, result.CompletionTokens)
	require.Equal(t, 13, result.CacheReadTokens)
	require.Equal(t, 8, result.CacheWriteTokens)
}

func TestBatchTokenParametersKeepBatchSemantics(t *testing.T) {
	imageCache := 8
	usage := &dto.Usage{
		PromptTokens: 100, CompletionTokens: -5,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 20, ImageTokens: 30, AudioTokens: -8,
			CachedTokensDetails: &dto.CachedTokenDetails{ImageTokens: &imageCache},
		},
		CompletionTokenDetails: dto.OutputTokenDetails{ImageTokens: -7, AudioTokens: -9},
	}
	result := batchTokenParameters(usage, map[string]bool{"img_cr": true, "img": true, "cr": true, "ai": true})
	require.EqualValues(t, 50, result.P)
	require.EqualValues(t, 20, result.CR)
	require.Zero(t, result.C)
	require.Zero(t, result.ImgCR)
	require.Zero(t, result.ImgO)
	require.Zero(t, result.AI)
	require.Zero(t, result.AO)
	usage.UsageSemantic = dto.BillingUsageSemanticAnthropic
	usage.ClaudeCacheCreation1hTokens = 5
	usage.PromptTokensDetails.CachedCreationTokens = 15
	claude := batchTokenParameters(usage, nil)
	require.EqualValues(t, 135, claude.Len)
	require.EqualValues(t, 138, claude.P)
	require.EqualValues(t, 10, claude.CC)
	require.EqualValues(t, 5, claude.CC1h)
}

func TestSettleUsesPerRequestPrechargeWhenOutputHasNoUsage(t *testing.T) {
	settings := config.GlobalConfig.Get(batch_settlement_setting.ConfigName).(*batch_settlement_setting.Setting)
	previous := *settings
	t.Cleanup(func() { *settings = previous; batch_settlement_setting.UpdateAndSync() })
	settings.PrechargePerRequest = 17
	batch_settlement_setting.UpdateAndSync()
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
func TestFrozenFallbackAndFreeBatch(t *testing.T) {
	record := testRecord()
	fallback := 1000
	record.Fallback = &fallback
	record.FreeModels = map[string]bool{"free": true}
	record.RequestCount = 3
	result, err := Settle(t.Context(), record, strings.NewReader(`{"response":{"status_code":200,"body":{"model":"free"}}}
{"response":{"status_code":200,"body":{"model":"unquoted-batch","usage":{"prompt_tokens":1}}}}
{"response":{"status_code":200,"body":{"model":"gpt-4o"}}}`))
	require.NoError(t, err)
	require.Equal(t, 2000, result.Charged)
}

func TestSettleDurableOperationRejectsUnreliableOutput(t *testing.T) {
	record := testRecord()
	record.OperationID = "durable"
	record.RequestCount = 4
	quota := 17
	record.Fallback = &quota
	const success = `{"custom_id":"one","response":{"status_code":200,"body":{"model":"m"}}}`
	for _, bad := range []string{success, "truncated", `{"custom_id":"second"}`, `{"response":{"status_code":200}}`} {
		result, err := Settle(t.Context(), record, strings.NewReader(success+"\n"+bad))
		require.Error(t, err, bad)
		require.Zero(t, result)
	}
}
