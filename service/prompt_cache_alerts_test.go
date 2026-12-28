package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/186526/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestPromptCacheAlertMinimumSamplesAndLease(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	require.NoError(t, db.AutoMigrate(&model.PromptCacheEvent{}, &model.PromptCacheNotice{}))
	ctx := t.Context()
	policy := promptCachePolicy{samples: 2, threshold: 20}
	for index, sample := range []struct{ hour, read int64 }{{3600, 0}, {7200, 0}, {7200, 40}, {10800, 0}, {10800, 30}} {
		event := model.PromptCacheEvent{HourStart: sample.hour, InputTokens: 100, ReadTokens: sample.read, EventKey: fmt.Sprintf("sample-%d", index)}
		if sample.read == 0 {
			event.MissReason = "tools_changed"
		}
		require.NoError(t, event.Record(ctx))
	}
	var deliveries []promptCacheAlert
	rejected := errors.New("temporary delivery error")
	send := func(_ context.Context, alert promptCacheAlert) error {
		deliveries = append(deliveries, alert)
		if len(deliveries) == 1 {
			return rejected
		}
		return nil
	}
	for _, hour := range []int64{3600, 7200} {
		require.NoError(t, policy.check(ctx, hour, send))
	}
	require.Empty(t, deliveries)
	require.ErrorIs(t, policy.check(ctx, 10800, send), rejected)
	require.NoError(t, policy.check(ctx, 10800, send))
	require.Len(t, deliveries, 1)
	require.NoError(t, db.Model(&model.PromptCacheNotice{}).Where("hour_start = ?", 10800).Update("retry_at", 0).Error)
	require.NoError(t, policy.check(ctx, 10800, send))
	require.NoError(t, policy.check(ctx, 10800, send))
	require.Len(t, deliveries, 2)
	require.Equal(t, deliveries[0], deliveries[1])
	require.Equal(t, map[string]int64{"tools_changed": 1}, deliveries[1].Reasons)
	require.Equal(t, 0.15, deliveries[1].HitRate)
}
