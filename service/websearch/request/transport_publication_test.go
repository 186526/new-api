package request

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// TestForwardStopsTheWalkAfterASentRequestFailsWithoutTrustedEvidence pins the
// reviewer's case at the decision the candidate walk makes, through the real
// Forward call: a transport this package cannot name sends one request to a real
// server, then reports a dial failure while dropping the caller's trace. Trust has
// to be decided on the transport that sends, so this must read as possibly sent and
// the walk must stop; both upstreams count their calls.
func TestForwardStopsTheWalkAfterASentRequestFailsWithoutTrustedEvidence(t *testing.T) {
	var firstHits, secondHits atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		firstHits.Add(1)
		_, _ = fmt.Fprint(writer, `{"results":[]}`)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		secondHits.Add(1)
		_, _ = fmt.Fprint(writer, `{"results":[]}`)
	}))
	defer second.Close()

	realTransport := first.Client().Transport
	answering := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		// The caller's own trace is dropped on purpose: the request is resent on a
		// context that carries no httptrace, so this transport reports neither
		// GotConn nor WroteRequest and nothing proves the request was not written.
		plain := req.WithContext(t.Context())
		response, err := realTransport.RoundTrip(plain)
		if err != nil {
			return nil, err
		}
		_ = response.Body.Close()
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})

	restore := forwardClient
	forwardClient = func(abstract.ChannelContext) (*http.Client, error) {
		return &http.Client{Transport: answering}, nil
	}
	defer func() { forwardClient = restore }()

	firstErr := walkCandidates(t, first.URL+"/v1internal:generateContent", second.URL+"/v1/tools/search")
	if firstErr == nil {
		t.Fatal("the wrapping transport's dial failure was not reported")
	}
	if firstHits.Load() != 1 {
		t.Fatalf("first candidate hits = %d, want 1", firstHits.Load())
	}
	if secondHits.Load() != 0 {
		t.Fatalf("second candidate hits = %d, want 0: one request would be billed twice", secondHits.Load())
	}
}

// TestForwardJudgesTheDefaultTransportItActuallyUses pins the implicit-transport
// resolution. This test binary never initializes the service HTTP client, so the
// production channelHTTPClient returns http.DefaultClient, whose nil transport is
// the replaceable http.DefaultTransport. Replacing that variable with an untrusted
// RoundTripper must make the failure read as possibly sent even though the client
// carries no transport of its own.
func TestForwardJudgesTheDefaultTransportItActuallyUses(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	defer server.Close()
	realTransport := server.Client().Transport

	previous := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		response, err := realTransport.RoundTrip(req.WithContext(t.Context()))
		if err != nil {
			return nil, err
		}
		_ = response.Body.Close()
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})
	defer func() { http.DefaultTransport = previous }()

	_, err := Forward(t.Context(), abstract.ChannelContext{}, func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(`{"query":"x"}`))
	}, ForwardOptions{CacheTTLSeconds: -1, TimeoutSeconds: 5})
	if err == nil {
		t.Fatal("the replaced default transport's failure was not reported")
	}
	if !WasSent(err) {
		t.Fatalf("WasSent = false for a replaced http.DefaultTransport, want true: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits.Load())
	}
}

// TestForwardStillAllowsAFallbackAfterARealRefusedDial pins the other direction on
// the production path: a real net/http transport that cannot connect has written
// nothing, so the request is reported as not sent and the walk may try the next
// candidate.
func TestForwardStillAllowsAFallbackAfterARealRefusedDial(t *testing.T) {
	refused := refusalTarget(t)
	var fallbackHits atomic.Int32
	fallback := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		fallbackHits.Add(1)
		_, _ = fmt.Fprint(writer, `{"results":[]}`)
	}))
	defer fallback.Close()

	if err := walkCandidates(t, refused+"/v1/tools/search", fallback.URL+"/v1/tools/search"); err != nil {
		t.Fatalf("the walk stopped at the refused dial: %v", err)
	}
	if fallbackHits.Load() != 1 {
		t.Fatalf("fallback hits = %d, want 1: a refused dial must allow another candidate", fallbackHits.Load())
	}
}

// walkCandidates sends one request to each candidate in order and applies the rule
// service/websearch/websearch.go applies: a candidate is skipped only when its
// request provably never reached the upstream, and the first answer ends the walk.
// It returns the first failure that stopped the walk, nil when one answered.
func walkCandidates(t *testing.T, targets ...string) error {
	t.Helper()
	for _, target := range targets {
		_, err := Forward(t.Context(), abstract.ChannelContext{}, func(ctx context.Context) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(`{"query":"x"}`))
		}, ForwardOptions{CacheTTLSeconds: -1, TimeoutSeconds: 5})
		if err == nil {
			return nil
		}
		if !WasSent(err) {
			continue
		}
		return err
	}
	return nil
}

// TestForwardDoesNotPublishTheAnswerOfAnAbandonedAttempt pins the ordering that
// ties a canceled attempt to its replacement: once the last waiter leaves, an
// attempt that has not claimed its answer is removed, so its late answer never
// reaches the cache. The replacement publishes first, then the older attempt
// finishes; the cache keeps the replacement's answer. The key is unique per run and
// removed afterwards, so a repeated run starts from an empty entry.
func TestForwardDoesNotPublishTheAnswerOfAnAbandonedAttempt(t *testing.T) {
	group := &forwardFlightGroup{flights: make(map[string]*forwardFlight)}
	key := uniqueCacheKey(t, "publish")

	olderGate := make(chan struct{})
	olderStarted := make(chan struct{})
	olderFetch := func(context.Context) (forwardEntry, error) {
		close(olderStarted)
		<-olderGate
		return forwardEntry{StatusCode: http.StatusOK, Body: []byte("old")}, nil
	}

	olderCtx, olderLeave := context.WithCancel(t.Context())
	olderResult := make(chan error, 1)
	go func() {
		_, _, err := group.join(olderCtx, key, time.Hour, olderFetch)
		olderResult <- err
	}()
	waitWithin(t, olderStarted, "the older attempt never started")

	group.mu.Lock()
	olderFlight := group.flights[key]
	group.mu.Unlock()

	olderLeave()
	select {
	case err := <-olderResult:
		if err == nil || !WasSent(err) {
			t.Fatalf("the leaving waiter returned %v, want a sent error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the leaving waiter was blocked instead of returning its own cancellation")
	}

	// The replacement answers and publishes while the older attempt is still running.
	if _, _, err := group.join(t.Context(), key, time.Hour, func(context.Context) (forwardEntry, error) {
		return forwardEntry{StatusCode: http.StatusOK, Body: []byte("new")}, nil
	}); err != nil {
		t.Fatalf("the replacement failed: %v", err)
	}
	if entry, found, _ := getForwardCache().Get(key); !found || string(entry.Body) != "new" {
		t.Fatalf("the replacement published %q, want %q", entry.Body, "new")
	}

	// Let the abandoned attempt finish; done closes exactly when it publishes.
	close(olderGate)
	select {
	case <-olderFlight.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the abandoned attempt never finished")
	}
	entry, found, _ := getForwardCache().Get(key)
	if !found {
		t.Fatal("the cache lost the replacement's answer")
	}
	if string(entry.Body) != "new" {
		t.Fatalf("cached body = %q, want %q: the abandoned attempt overwrote its replacement", entry.Body, "new")
	}
}

// TestForwardCanceledWaiterReturnsWhileTheCacheWriteIsBlocked pins the cancellation
// rule: leaving never waits for another attempt's cache write. A waiter joins an
// attempt that has already claimed its answer and is blocked inside the store, and
// its own deadline must end its wait rather than the store's completion.
func TestForwardCanceledWaiterReturnsWhileTheCacheWriteIsBlocked(t *testing.T) {
	group := &forwardFlightGroup{flights: make(map[string]*forwardFlight)}
	key := uniqueCacheKey(t, "claim")

	releaseStore := make(chan struct{})
	storeEntered := make(chan struct{})
	var enterOnce sync.Once
	previousStore := storeForwardFunc
	storeForwardFunc = func(string, forwardEntry, time.Duration) {
		enterOnce.Do(func() { close(storeEntered) })
		<-releaseStore
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseStore) }) }
	defer func() {
		release()
		storeForwardFunc = previousStore
	}()

	publisherDone := make(chan struct{})
	go func() {
		defer close(publisherDone)
		_, _, _ = group.join(t.Context(), key, time.Hour, func(context.Context) (forwardEntry, error) {
			return forwardEntry{StatusCode: http.StatusOK, Body: []byte("published")}, nil
		})
	}()
	waitWithin(t, storeEntered, "the publisher never reached the cache write")

	waiterCtx, cancelWaiter := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancelWaiter()
	started := time.Now()
	_, _, err := group.join(waiterCtx, key, time.Hour, func(context.Context) (forwardEntry, error) {
		return forwardEntry{}, errors.New("this waiter must not become the publisher")
	})
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("a canceled waiter was answered successfully")
	}
	if !WasSent(err) {
		t.Fatalf("WasSent = false for a canceled waiter, want true: %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("the canceled waiter returned after %v: it waited for the blocked cache write", elapsed)
	}

	release()
	waitWithin(t, publisherDone, "the publisher never finished")
}

// TestForwardJoinsAClaimedStoreInsteadOfFetchingAgain pins why a claimed attempt
// keeps its registration until the write finishes. The only waiter leaves while the
// store is blocked, a new caller for the same key arrives, and it must join the
// claimed attempt: its fetch is never called and its own deadline ends the wait.
// Once the store is released, the next caller reads the answer it published.
func TestForwardJoinsAClaimedStoreInsteadOfFetchingAgain(t *testing.T) {
	group := &forwardFlightGroup{flights: make(map[string]*forwardFlight)}
	key := uniqueCacheKey(t, "rejoin")

	releaseStore := make(chan struct{})
	storeEntered := make(chan struct{})
	var enterOnce sync.Once
	previousStore := storeForwardFunc
	storeForwardFunc = func(key string, entry forwardEntry, ttl time.Duration) {
		enterOnce.Do(func() { close(storeEntered) })
		<-releaseStore
		previousStore(key, entry, ttl)
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseStore) }) }
	defer func() {
		release()
		storeForwardFunc = previousStore
	}()

	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	defer cancelLeader()
	leaderResult := make(chan error, 1)
	go func() {
		_, _, err := group.join(leaderCtx, key, time.Hour, func(context.Context) (forwardEntry, error) {
			return forwardEntry{StatusCode: http.StatusOK, Body: []byte("claimed")}, nil
		})
		leaderResult <- err
	}()
	waitWithin(t, storeEntered, "the only waiter never reached the cache write")

	group.mu.Lock()
	claimed := group.flights[key]
	group.mu.Unlock()
	if claimed == nil {
		t.Fatal("the claimed attempt was not registered while its store was blocked")
	}

	cancelLeader()
	select {
	case err := <-leaderResult:
		if err == nil || !WasSent(err) {
			t.Fatalf("the only waiter returned %v, want a sent error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the only waiter was blocked instead of returning its own cancellation")
	}

	var laterFetches atomic.Int32
	laterFetch := func(context.Context) (forwardEntry, error) {
		laterFetches.Add(1)
		return forwardEntry{StatusCode: http.StatusOK, Body: []byte("second")}, nil
	}
	laterCtx, cancelLater := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancelLater()
	started := time.Now()
	_, _, err := group.join(laterCtx, key, time.Hour, laterFetch)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("a later caller was answered before the store returned")
	}
	if !WasSent(err) {
		t.Fatalf("WasSent = false for a caller that left the claimed attempt, want true: %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("the later caller returned after %v: it waited for the blocked cache write", elapsed)
	}
	if fetched := laterFetches.Load(); fetched != 0 {
		t.Fatalf("upstream fetches = %d, want 0: a claimed write must answer the same key", fetched)
	}

	release()
	select {
	case <-claimed.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the claimed attempt never finished publishing")
	}

	entry, _, err := group.join(t.Context(), key, time.Hour, laterFetch)
	if err != nil {
		t.Fatalf("the caller after the store returned an error: %v", err)
	}
	if string(entry.Body) != "claimed" {
		t.Fatalf("cached body = %q, want %q", entry.Body, "claimed")
	}
	if fetched := laterFetches.Load(); fetched != 0 {
		t.Fatalf("upstream fetches = %d, want 0: the released answer must come from the cache", fetched)
	}
}

// TestForwardKeepsAnotherKeyRunningWhileOneKeyPublishes pins the scope of a cache
// write: while one key's store is blocked, the group lock is free and a different
// key's attempt completes. The lock probe names the invariant directly; the second
// key's completion shows what a held lock would cost.
func TestForwardKeepsAnotherKeyRunningWhileOneKeyPublishes(t *testing.T) {
	group := &forwardFlightGroup{flights: make(map[string]*forwardFlight)}
	slowKey := uniqueCacheKey(t, "slow")
	fastKey := uniqueCacheKey(t, "fast")

	releaseStore := make(chan struct{})
	storeEntered := make(chan struct{})
	var enterOnce sync.Once
	previousStore := storeForwardFunc
	storeForwardFunc = func(key string, entry forwardEntry, ttl time.Duration) {
		if key != slowKey {
			previousStore(key, entry, ttl)
			return
		}
		enterOnce.Do(func() { close(storeEntered) })
		<-releaseStore
		previousStore(key, entry, ttl)
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseStore) }) }
	defer func() {
		release()
		storeForwardFunc = previousStore
	}()

	slowDone := make(chan struct{})
	go func() {
		defer close(slowDone)
		_, _, _ = group.join(t.Context(), slowKey, time.Hour, func(context.Context) (forwardEntry, error) {
			return forwardEntry{StatusCode: http.StatusOK, Body: []byte("slow")}, nil
		})
	}()
	waitWithin(t, storeEntered, "the slow key never reached the cache write")

	// The probe names the invariant: if the write ran under the group lock, this
	// acquisition could not succeed until the store returned.
	locked := make(chan struct{})
	go func() {
		group.mu.Lock()
		close(locked)
		group.mu.Unlock()
	}()
	select {
	case <-locked:
	case <-time.After(2 * time.Second):
		t.Fatal("the group lock was held while the cache write was blocked")
	}

	fastDone := make(chan error, 1)
	go func() {
		_, _, err := group.join(t.Context(), fastKey, time.Hour, func(context.Context) (forwardEntry, error) {
			return forwardEntry{StatusCode: http.StatusOK, Body: []byte("fast")}, nil
		})
		fastDone <- err
	}()
	select {
	case err := <-fastDone:
		if err != nil {
			t.Fatalf("the other key failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("another key's attempt was blocked by a slow cache write")
	}

	release()
	waitWithin(t, slowDone, "the slow key never finished")
}

// refusalTarget reserves a loopback port, closes it and returns its URL, so a dial
// to it is refused deterministically.
func refusalTarget(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	target := "http://" + listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return target
}

// uniqueCacheKey returns a key no other run of the same test uses and removes it
// afterwards, so a repeated -count run never reads a previous run's answer.
func uniqueCacheKey(t *testing.T, name string) string {
	t.Helper()
	key := fmt.Sprintf("test/%s/%s/%d", name, t.Name(), time.Now().UnixNano())
	t.Cleanup(func() {
		if _, err := getForwardCache().DeleteMany([]string{key}); err != nil {
			t.Errorf("delete %q: %v", key, err)
		}
	})
	return key
}

// waitWithin fails instead of hanging when a signal never arrives.
func waitWithin(t *testing.T, signal <-chan struct{}, message string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal(message)
	}
}

// roundTripFunc adapts a function to http.RoundTripper, so a test can decide what
// one attempt answers without a real transport in the way.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
