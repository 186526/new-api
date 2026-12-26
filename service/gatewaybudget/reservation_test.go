package gatewaybudget

import (
	"context"
	"strconv"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func budgetClient(t *testing.T, server *miniredis.Miniredis) *redis.Client {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestBudgetJointLimitsAndRetries(t *testing.T) {
	server := miniredis.RunT(t)
	client := budgetClient(t, server)
	scope := Scope{Session: "session", Round: "round", Request: "request", Limits: Limits{Round: 60, Session: 80}}
	root := New(client, scope)
	for _, amount := range []int{20, 20, 10, 45} {
		_, err := root.Reserve(t.Context(), amount)
		require.NoError(t, err)
	}
	_, err := New(budgetClient(t, server), scope).Reserve(t.Context(), 1)
	require.ErrorIs(t, err, ErrConflict)
	scope.Request = "child"
	child := New(client, scope)
	_, err = child.Reserve(t.Context(), 16)
	require.ErrorIs(t, err, ErrLimit)
	_, err = child.Reserve(t.Context(), 15)
	require.NoError(t, err)
	require.NoError(t, child.Finish(10))
	require.NoError(t, child.Finish(10))
	require.ErrorIs(t, child.Finish(0), ErrConflict)
	require.ErrorIs(t, root.Finish(46), ErrConflict)
	require.NoError(t, root.Finish(35))
	_, err = root.Reserve(t.Context(), 1)
	require.ErrorIs(t, err, ErrConflict)
	scope.Round = "next"
	next := New(client, scope)
	_, err = next.Reserve(t.Context(), 36)
	require.ErrorIs(t, err, ErrLimit)
	_, err = next.Reserve(t.Context(), 35)
	require.NoError(t, err)
	require.NoError(t, next.Finish(0))
	require.NoError(t, next.Finish(0))
}

func TestBudgetLostHoldCannotBeExtendedOrVerified(t *testing.T) {
	server := miniredis.RunT(t)
	client := budgetClient(t, server)
	scope := Scope{Round: "round", Request: "request", Limits: Limits{Round: 60}}
	hold := New(client, scope)
	_, err := hold.Reserve(t.Context(), 0)
	require.NoError(t, err)
	server.FlushAll()
	_, err = hold.Extend(t.Context(), 20)
	require.ErrorIs(t, err, ErrConflict)
	require.ErrorIs(t, hold.Verify(20), ErrConflict)
	require.Empty(t, server.Keys())
}

func TestBudgetConcurrentWorkers(t *testing.T) {
	server := miniredis.RunT(t)
	clients := []*redis.Client{budgetClient(t, server), budgetClient(t, server)}
	results := make(chan error, 32)
	for i := range cap(results) {
		id := strconv.Itoa(i)
		r := New(clients[i%2], Scope{Session: "s", Round: id, Request: id, Limits: Limits{Session: 50}})
		go func() {
			_, err := r.Reserve(t.Context(), 10)
			results <- err
		}()
	}
	success := 0
	for range cap(results) {
		if err := <-results; err == nil {
			success++
		} else {
			require.ErrorIs(t, err, ErrLimit)
		}
	}
	require.Equal(t, 5, success)
}

func TestBudgetUnavailable(t *testing.T) {
	client := budgetClient(t, miniredis.RunT(t))
	scope := Scope{Session: "s", Round: "r", Request: "id", Limits: Limits{Round: 10}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := New(client, scope).Reserve(ctx, 5)
	require.ErrorIs(t, err, ErrUnavailable)
	_, err = New(nil, scope).Reserve(t.Context(), 5)
	require.ErrorIs(t, err, ErrUnavailable)
	scope.Session = ""
	_, err = New(client, scope).Reserve(t.Context(), 5)
	require.NoError(t, err)
	scope.Limits.Session = 20
	_, err = New(client, scope).Reserve(t.Context(), 5)
	require.ErrorIs(t, err, ErrUnavailable)
}
