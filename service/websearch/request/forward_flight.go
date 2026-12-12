package request

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// forwardFlightGroup merges concurrent attempts for one cache key. Each caller
// is canceled on its own: waiting for a shared attempt never keeps a caller
// alive past its own context, and the shared attempt is canceled only once the
// last waiter has left, because nobody is left to read its answer.
type forwardFlightGroup struct {
	mu      sync.Mutex
	flights map[string]*forwardFlight
}

type forwardFlight struct {
	key     string
	done    chan struct{}
	entry   forwardEntry
	err     error
	waiters int
	cancel  context.CancelFunc
}

// join answers one request from the attempt already running for key, or starts
// the attempt itself. The shared attempt does not inherit the leader's
// cancellation: its context keeps the values of the caller that started it, and
// its own header wait is applied by fetch.
func (group *forwardFlightGroup) join(ctx context.Context, key string, ttl time.Duration, fetch func(context.Context) (forwardEntry, error)) (forwardEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return forwardEntry{}, false, notSent(err)
	}

	group.mu.Lock()
	flight, running := group.flights[key]
	if running {
		flight.waiters++
		group.mu.Unlock()
	} else {
		base, cancel := context.WithCancel(context.WithoutCancel(ctx))
		flight = &forwardFlight{key: key, done: make(chan struct{}), waiters: 1, cancel: cancel}
		group.flights[key] = flight
		group.mu.Unlock()
		go flight.run(group, base, ttl, fetch)
	}
	return flight.await(ctx, group)
}

func (flight *forwardFlight) await(ctx context.Context, group *forwardFlightGroup) (forwardEntry, bool, error) {
	select {
	case <-flight.done:
		return flight.entry, false, flight.err
	case <-ctx.Done():
		// An attempt that finished first is still this caller's answer.
		select {
		case <-flight.done:
			return flight.entry, false, flight.err
		default:
		}
		return forwardEntry{}, false, flight.abandon(ctx, group)
	}
}

// abandon removes one waiter. The last one to leave cancels the shared attempt
// and drops it from the group so the next caller starts a fresh one; while any
// waiter remains, the attempt keeps running.
func (flight *forwardFlight) abandon(ctx context.Context, group *forwardFlightGroup) error {
	group.mu.Lock()
	flight.waiters--
	last := flight.waiters <= 0
	if last && group.flights[flight.key] == flight {
		delete(group.flights, flight.key)
	}
	group.mu.Unlock()
	if last {
		flight.cancel()
	}
	// The shared attempt may already have been sent on behalf of another waiter,
	// so stopping here is the safe direction: it never triggers a second billed
	// candidate for this caller.
	return sentError{ctx.Err()}
}

func (flight *forwardFlight) run(group *forwardFlightGroup, ctx context.Context, ttl time.Duration, fetch func(context.Context) (forwardEntry, error)) {
	if ttl > 0 {
		if entry, found := lookupForward(flight.key); found {
			flight.entry = entry
			flight.finish(group)
			return
		}
	}
	entry, err := safeForwardFetch(ctx, fetch)
	if err == nil && ttl > 0 && entry.StatusCode >= 200 && entry.StatusCode < 300 && len(entry.Body) > 0 {
		storeForward(flight.key, entry, ttl)
	}
	flight.entry, flight.err = entry, err
	flight.finish(group)
}

// finish publishes the result and removes the flight. The result is published
// before the removal, so a caller that finds the flight still registered reads
// the finished answer instead of starting a duplicate attempt.
func (flight *forwardFlight) finish(group *forwardFlightGroup) {
	flight.cancel()
	close(flight.done)
	group.mu.Lock()
	if group.flights[flight.key] == flight {
		delete(group.flights, flight.key)
	}
	group.mu.Unlock()
}

// safeForwardFetch turns a panic in a provider's fetch into an error for every
// waiter. The send state is unknown, so it is reported as possibly sent and the
// caller stops rather than paying for a second candidate.
func safeForwardFetch(ctx context.Context, fetch func(context.Context) (forwardEntry, error)) (entry forwardEntry, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = sentError{fmt.Errorf("websearch: shared fetch panicked: %v", recovered)}
		}
	}()
	return fetch(ctx)
}
