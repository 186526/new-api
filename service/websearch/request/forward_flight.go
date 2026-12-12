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
	// claimed records that this attempt has claimed the right to store its
	// answer. It is set once, under the group lock, by the attempt that still
	// owns the key; abandoning an attempt that has not claimed it removes the
	// attempt, so a late cache write can never land after its replacement's.
	claimed bool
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
//
// Leaving never waits for a cache write. The decision is taken under the group
// lock alone: an attempt that has not claimed its answer is removed here, so it
// will not store one, and an attempt that has already claimed it keeps its
// registration until the write finishes, so a replacement cannot start before
// the older answer is stored. Either way this caller's own deadline is what ends
// its wait.
func (flight *forwardFlight) abandon(ctx context.Context, group *forwardFlightGroup) error {
	group.mu.Lock()
	flight.waiters--
	last := flight.waiters <= 0
	// A claimed attempt stays registered until its write is done, so the next
	// caller joins it and reads the answer it is about to publish instead of
	// starting a second upstream request for the same key.
	if last && !flight.claimed && group.flights[flight.key] == flight {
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
			flight.publish(group, entry, nil, 0)
			return
		}
	}
	entry, err := safeForwardFetch(ctx, fetch)
	flight.publish(group, entry, err, ttl)
}

// publish stores the answer when this attempt still owns its key, then answers
// every waiter with it.
//
// Ownership is decided once, under the group lock, before any cache write: an
// attempt that was abandoned while it was still running no longer owns the key,
// so it claims nothing and writes nothing. A later caller that joined before the
// claim would otherwise be reading an answer that never reaches the cache.
//
// The write itself happens outside the lock, so one slow store never blocks a
// waiter that is leaving, another key's attempt, or a replacement for this key.
// A claimed attempt keeps its registration until the write finishes, which is
// what orders it before any replacement. A result that is not stored keeps its
// registration until done closes as well, so a caller arriving meanwhile joins
// this attempt instead of paying for the same upstream request twice.
func (flight *forwardFlight) publish(group *forwardFlightGroup, entry forwardEntry, err error, ttl time.Duration) {
	store := err == nil && ttl > 0 && entry.StatusCode >= 200 && entry.StatusCode < 300 && len(entry.Body) > 0

	group.mu.Lock()
	claim := group.flights[flight.key] == flight && store
	if claim {
		flight.claimed = true
	}
	group.mu.Unlock()

	if claim {
		storeForwardFunc(flight.key, entry, ttl)
	}

	group.mu.Lock()
	flight.entry, flight.err = entry, err
	close(flight.done)
	if group.flights[flight.key] == flight {
		delete(group.flights, flight.key)
	}
	group.mu.Unlock()

	flight.cancel()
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
