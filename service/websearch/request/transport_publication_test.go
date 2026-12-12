package request

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// TestForwardStopsTheWalkAfterATransportThatAnswersThenDials pins the reviewer's
// case at the decision the candidate walk makes: a RoundTripper this package does
// not know performs the POST, closes the answer and returns a wrapped dial error.
// That transport may have written the request before it failed, so the failure has
// to read as possibly sent; a second candidate must not be asked, because one
// client request would then be billed twice.
func TestForwardStopsTheWalkAfterATransportThatAnswersThenDials(t *testing.T) {
	var firstHits, secondHits atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		firstHits.Add(1)
		_, _ = writer.Write([]byte(`{"results":[]}`))
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		secondHits.Add(1)
		_, _ = writer.Write([]byte(`{"results":[]}`))
	}))
	defer second.Close()

	realTransport := first.Client().Transport
	answering := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		resp, err := realTransport.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		_ = resp.Body.Close()
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})

	restore := forwardClient
	forwardClient = func(abstract.ChannelContext) (*http.Client, error) {
		return &http.Client{Transport: answering}, nil
	}
	defer func() { forwardClient = restore }()

	forward := func(target string) error {
		_, err := Forward(t.Context(), abstract.ChannelContext{}, func(ctx context.Context) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(`{"query":"x"}`))
		}, ForwardOptions{CacheTTLSeconds: -1, TimeoutSeconds: 5})
		return err
	}

	// The first candidate answers the POST through the unknown transport.
	err := forward(first.URL + "/v1internal:generateContent")
	if err == nil {
		t.Fatal("the wrapping transport's dial failure was not reported")
	}
	if !WasSent(err) {
		t.Fatalf("WasSent = false for a transport this package did not build, want true: %v", err)
	}
	// This is the branch service/websearch/websearch.go takes after a failure.
	if !WasSent(err) {
		_ = forward(second.URL + "/v1/tools/search")
	}
	if firstHits.Load() != 1 {
		t.Fatalf("first candidate hits = %d, want 1", firstHits.Load())
	}
	if secondHits.Load() != 0 {
		t.Fatalf("second candidate hits = %d, want 0: one request would be billed twice", secondHits.Load())
	}
}

// TestForwardStillAllowsAFallbackAfterARefusedDial pins the other direction: a
// real transport that fails to connect has written nothing, so the caller learns
// the request was not sent and the walk may try the next candidate.
func TestForwardStillAllowsAFallbackAfterARefusedDial(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	target := "http://" + listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}

	var fallbackHits atomic.Int32
	fallback := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		fallbackHits.Add(1)
		_, _ = writer.Write([]byte(`{"results":[]}`))
	}))
	defer fallback.Close()

	forward := func(target string) error {
		_, err := Forward(t.Context(), abstract.ChannelContext{}, func(ctx context.Context) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(`{"query":"x"}`))
		}, ForwardOptions{CacheTTLSeconds: -1, TimeoutSeconds: 2})
		return err
	}

	err = forward(target + "/v1internal:generateContent")
	if err == nil {
		t.Fatal("a refused connection was not reported")
	}
	if WasSent(err) {
		t.Fatalf("WasSent = true for a refused connection, want false: %v", err)
	}
	if !WasSent(err) {
		if err := forward(fallback.URL + "/v1/tools/search"); err != nil {
			t.Fatalf("the fallback candidate failed: %v", err)
		}
	}
	if fallbackHits.Load() != 1 {
		t.Fatalf("fallback hits = %d, want 1: a refused dial must allow another candidate", fallbackHits.Load())
	}
}

// TestForwardDoesNotPublishTheAnswerOfAnAbandonedAttempt pins the ordering that
// ties a canceled attempt to its replacement: once the last waiter leaves, the key
// belongs to whatever runs next, so the older attempt's late answer must not reach
// the cache. The replacement publishes first, then the older attempt finishes; the
// cache keeps the replacement's answer.
func TestForwardDoesNotPublishTheAnswerOfAnAbandonedAttempt(t *testing.T) {
	group := &forwardFlightGroup{flights: make(map[string]*forwardFlight)}
	key := "publish/" + t.Name()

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
	<-olderStarted

	group.mu.Lock()
	olderFlight := group.flights[key]
	group.mu.Unlock()

	olderLeave()
	if err := <-olderResult; err == nil || !WasSent(err) {
		t.Fatalf("the leaving waiter returned %v, want a sent error", err)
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

// roundTripFunc adapts a function to http.RoundTripper, so a test can decide what
// one attempt answers without a real transport in the way.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
