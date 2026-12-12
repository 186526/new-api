package request

import (
	"context"
	"testing"
	"time"
)

// TestForwardFlightCancelsTheSharedFetchOnlyWhenTheLastWaiterLeaves pins the
// group's own lifetime rules with a fetch that never sends anything: one waiter
// leaving does not cancel the shared fetch, the last one does.
func TestForwardFlightCancelsTheSharedFetchOnlyWhenTheLastWaiterLeaves(t *testing.T) {
	group := &forwardFlightGroup{flights: make(map[string]*forwardFlight)}
	started := make(chan struct{})
	fetchCanceled := make(chan struct{})
	fetch := func(ctx context.Context) (forwardEntry, error) {
		close(started)
		<-ctx.Done()
		close(fetchCanceled)
		return forwardEntry{}, notSent(ctx.Err())
	}

	firstCtx, firstLeave := context.WithCancel(t.Context())
	firstDone := make(chan error, 1)
	go func() {
		_, _, err := group.join(firstCtx, "k", time.Hour, fetch)
		firstDone <- err
	}()
	<-started

	secondCtx, secondLeave := context.WithCancel(t.Context())
	secondDone := make(chan error, 1)
	go func() {
		_, _, err := group.join(secondCtx, "k", time.Hour, fetch)
		secondDone <- err
	}()
	time.Sleep(30 * time.Millisecond)

	firstLeave()
	if err := <-firstDone; err == nil || !WasSent(err) {
		t.Fatalf("the leaving waiter returned %v, want a sent error", err)
	}
	select {
	case <-fetchCanceled:
		t.Fatal("the shared fetch was canceled while a waiter remained")
	case <-time.After(100 * time.Millisecond):
	}

	group.mu.Lock()
	flight := group.flights["k"]
	group.mu.Unlock()
	if flight == nil {
		t.Fatal("the flight disappeared while a waiter remained")
	}
	if flight.waiters != 1 {
		t.Fatalf("waiters = %d, want 1 after one left", flight.waiters)
	}

	secondLeave()
	select {
	case <-fetchCanceled:
	case <-time.After(time.Second):
		t.Fatal("the last waiter leaving did not cancel the shared fetch")
	}
	if err := <-secondDone; err == nil || !WasSent(err) {
		t.Fatalf("the last waiter returned %v, want a sent error", err)
	}
}
