package gatewaybudget

import (
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestRollingMissingCounterBlocksAnotherOwner(t *testing.T) {
	for _, missing := range []string{"spent", "pending"} {
		t.Run(missing, func(t *testing.T) {
			server := miniredis.RunT(t)
			client := budgetClient(t, server)
			rule := Window{Subject: "group", Seconds: 3600, Quota: 100}
			limits := Limits{}.WithWindow(rule)
			first := New(client, Scope{Round: "first", Request: "first", Limits: limits})
			_, err := first.Reserve(t.Context(), 90)
			require.NoError(t, err)
			server.HDel(rule.key(), missing)
			other := New(client, Scope{Round: "second", Request: "second", Limits: limits})
			_, err = other.Reserve(t.Context(), 90)
			require.ErrorIs(t, err, ErrUnavailable)
		})
	}
}

func TestRollingLostHoldFailsClosed(t *testing.T) {
	server := miniredis.RunT(t)
	client := budgetClient(t, server)
	rule := Window{Subject: "token", Seconds: 3600, Quota: 50}
	hold := New(client, Scope{Round: "lost", Request: "lost", Limits: Limits{}.WithWindow(rule)})
	_, err := hold.Reserve(t.Context(), 20)
	require.NoError(t, err)
	server.Del(rule.key())
	for _, action := range []string{"verify", "extend", "finish"} {
		_, err = hold.apply(t.Context(), action, 10)
		require.ErrorIs(t, err, ErrUnavailable)
	}
}

func TestRollingConcurrentScopesAndSettlement(t *testing.T) {
	server := miniredis.RunT(t)
	start := time.Now().UTC().Truncate(time.Second)
	server.SetTime(start)
	clients := []*redis.Client{budgetClient(t, server), budgetClient(t, server)}
	limits := Limits{}.WithWindow(Window{Subject: "user1", Seconds: 3600, Quota: 50}).WithWindow(Window{Subject: "group1", Seconds: 86400, Quota: 60})
	results := make(chan *Reservation, 16)
	for index := range cap(results) {
		id := strconv.Itoa(index)
		hold := New(clients[index%2], Scope{Session: "s" + id, Round: id, Request: id, Limits: limits})
		go func() {
			if _, err := hold.Reserve(t.Context(), 10); err != nil {
				results <- nil
				return
			}
			results <- hold
		}()
	}
	var wins []*Reservation
	for range cap(results) {
		if hold := <-results; hold != nil {
			wins = append(wins, hold)
		}
	}
	require.Len(t, wins, 5)
	for _, hold := range wins {
		require.NoError(t, hold.Finish(8))
		require.NoError(t, hold.Finish(8))
	}
	next := New(clients[1], Scope{Round: "next", Request: "next", Limits: limits})
	_, err := next.Reserve(t.Context(), 11)
	require.ErrorIs(t, err, ErrLimit)
	server.SetTime(start.Add(time.Hour))
	_, err = next.Reserve(t.Context(), 21)
	require.ErrorIs(t, err, ErrLimit)
	_, err = next.Reserve(t.Context(), 20)
	require.NoError(t, err)
	require.NoError(t, next.Finish(0))
	server.SetTime(start.Add(24 * time.Hour))
	last := New(clients[0], Scope{Round: "final", Request: "final", Limits: limits})
	_, err = last.Reserve(t.Context(), 50)
	require.NoError(t, err)
	require.NoError(t, last.Finish(50))
}
