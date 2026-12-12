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
	mu       sync.Mutex
	flights  map[string]*forwardFlight
	keyLocks map[string]*forwardKeyLock
}

// forwardKeyLock orders the publication of one key against the abandonment of
// an older attempt for that same key. A cache write holds its own key's lock,
// never the group, so another key's write is not kept waiting behind it.
type forwardKeyLock struct {
	mu   sync.Mutex
	refs int
}

type forwardFlight struct {
	key     string
	done    chan struct{}
	entry   forwardEntry
	err     error
	waiters int
	cancel  context.CancelFunc
	publish *forwardKeyLock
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
		flight = &forwardFlight{
			key: key, done: make(chan struct{}), waiters: 1, cancel: cancel,
			publish: group.acquireKeyLockLocked(key),
		}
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
// Taking the key's publication lock makes the drop wait for a cache write that
// is already running. Once the flight is gone, no later write of it can still
// land: a fresh attempt for the key writes after the removed attempt finished.
func (flight *forwardFlight) abandon(ctx context.Context, group *forwardFlightGroup) error {
	flight.publish.mu.Lock()
	group.mu.Lock()
	flight.waiters--
	last := flight.waiters <= 0
	if last && group.flights[flight.key] == flight {
		delete(group.flights, flight.key)
	}
	group.mu.Unlock()
	flight.publish.mu.Unlock()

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
			flight.publishResult(group, entry, nil, 0)
			return
		}
	}
	entry, err := safeForwardFetch(ctx, fetch)
	flight.publishResult(group, entry, err, ttl)
}

// publishResult stores the answer when the attempt still owns its key, then
// answers every waiter with it.
//
// A flight that was abandoned before it answered stores nothing: the key no
// longer resolves to it, so writing its answer would let a canceled request
// overwrite the replacement's entry. The ownership check and the cache write
// happen under the key's publication lock, which abandonment also takes, so the
// two orderings are the only ones possible — either the store precedes the drop,
// in which case the replacement's own store follows it, or the drop precedes the
// store, in which case the store is refused.
func (flight *forwardFlight) publishResult(group *forwardFlightGroup, entry forwardEntry, err error, ttl time.Duration) {
	flight.publish.mu.Lock()
	owned := group.owns(flight)
	if owned && err == nil && ttl > 0 && entry.StatusCode >= 200 && entry.StatusCode < 300 && len(entry.Body) > 0 {
		storeForward(flight.key, entry, ttl)
	}
	flight.publish.mu.Unlock()

	group.mu.Lock()
	flight.entry, flight.err = entry, err
	close(flight.done)
	if group.flights[flight.key] == flight {
		delete(group.flights, flight.key)
	}
	group.mu.Unlock()

	flight.cancel()
	group.releaseKeyLock(flight.key)
}

// owns reports whether this flight is still the attempt its key resolves to.
func (group *forwardFlightGroup) owns(flight *forwardFlight) bool {
	group.mu.Lock()
	defer group.mu.Unlock()
	return group.flights[flight.key] == flight
}

// acquireKeyLockLocked hands out the publication lock of one key, counting the
// attempts that share it. The caller holds group.mu.
func (group *forwardFlightGroup) acquireKeyLockLocked(key string) *forwardKeyLock {
	if group.keyLocks == nil {
		group.keyLocks = make(map[string]*forwardKeyLock)
	}
	lock, found := group.keyLocks[key]
	if !found {
		lock = &forwardKeyLock{}
		group.keyLocks[key] = lock
	}
	lock.refs++
	return lock
}

func (group *forwardFlightGroup) releaseKeyLock(key string) {
	group.mu.Lock()
	defer group.mu.Unlock()
	lock, found := group.keyLocks[key]
	if !found {
		return
	}
	lock.refs--
	if lock.refs <= 0 {
		delete(group.keyLocks, key)
	}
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
