package batchsettle

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func useMiniRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previous := common.RDB
	common.RDB = client
	t.Cleanup(func() {
		_ = client.Close()
		common.RDB = previous
	})
	return server
}

func testRecord() Record {
	return Record{
		BatchID:         "batch-7-batch_1",
		ChannelID:       7,
		UserID:          11,
		TokenID:         12,
		Group:           "default",
		Model:           "gpt-4o",
		Endpoint:        "chat/completions",
		PrechargedQuota: 1000,
		CreatedAt:       time.Now().UTC(),
		RequestCount:    2,
	}
}

func settleWithPrices(t *testing.T, record Record, output string, prices map[string]int) SettlementResult {
	t.Helper()
	previous := PriceUsage
	PriceUsage = func(_ context.Context, _ Record, model string, _ *dto.Usage) (int, error) {
		return prices[model], nil
	}
	t.Cleanup(func() { PriceUsage = previous })
	result, err := Settle(context.Background(), record, strings.NewReader(output))
	require.NoError(t, err)
	return result
}

func useRatioPrices(t *testing.T, model string, modelRatio, completionRatio float64) {
	t.Helper()
	previousRatios := ratio_setting.GetModelRatioCopy()
	previousCompletions := ratio_setting.GetCompletionRatioCopy()
	t.Cleanup(func() {
		_ = ratio_setting.UpdateModelRatioByJSONString(marshalRatios(t, previousRatios))
		_ = ratio_setting.UpdateCompletionRatioByJSONString(marshalRatios(t, previousCompletions))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(marshalRatios(t, map[string]float64{model: modelRatio})))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(marshalRatios(t, map[string]float64{model: completionRatio})))
}

func marshalRatios(t *testing.T, values map[string]float64) string {
	t.Helper()
	encoded, err := common.Marshal(values)
	require.NoError(t, err)
	return string(encoded)
}
