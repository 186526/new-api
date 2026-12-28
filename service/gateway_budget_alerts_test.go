package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service/gatewaybudget"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestRollingAlertsRearmAndClaim(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	require.NoError(t, db.AutoMigrate(&model.BudgetThreshold{}, &model.BudgetNotice{}, &gatewaybudget.BudgetOperation{}))
	raw, err := db.DB()
	require.NoError(t, err)
	raw.SetMaxOpenConns(1)
	ctx := t.Context()
	for _, percent := range []int64{49, 50, 50, 100, 100, 79, 80} {
		require.NoError(t, model.RecordBudgetLevel(ctx, "scope", percent))
	}
	var workers sync.WaitGroup
	events := make(chan model.BudgetNotice, 8)
	results := make(chan error, 2)
	for range 2 {
		workers.Go(func() {
			results <- model.DeliverBudgetNotices(ctx, func(_ context.Context, event model.BudgetNotice) error {
				events <- event
				return nil
			})
		})
	}
	workers.Wait()
	close(events)
	for range 2 {
		require.NoError(t, <-results)
	}
	levels := []int{}
	ids := map[string]bool{}
	for item := range events {
		levels = append(levels, item.Threshold)
		require.False(t, ids[item.EventID])
		ids[item.EventID] = true
	}
	require.ElementsMatch(t, []int{50, 80, 100, 80}, levels)
	report, err := ReadBudgetReport(ctx)
	require.NoError(t, err)
	require.Len(t, report.Notifications, 4)
	for _, item := range report.Notifications {
		require.Equal(t, "sent", item.Status)
	}
}

func TestRollingUsageExpiry(t *testing.T) {
	server := miniredis.RunT(t)
	now := time.Now()
	server.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer client.Close()
	window := gatewaybudget.Window{Subject: "user", Seconds: 3600, Quota: 100}
	hold := gatewaybudget.New(client, gatewaybudget.Scope{Round: "round", Request: "owner", Limits: gatewaybudget.Limits{}.WithWindow(window)})
	verify := func(spent, pending int64) {
		actual, held, err := window.Usage(t.Context(), client)
		require.NoError(t, err)
		require.Equal(t, spent, actual)
		require.Equal(t, pending, held)
	}
	verify(0, 0)
	_, err := hold.Reserve(t.Context(), 80)
	require.NoError(t, err)
	verify(0, 80)
	require.NoError(t, hold.Finish(60))
	verify(60, 0)
	server.SetTime(now.Add(time.Hour))
	verify(0, 0)
}
