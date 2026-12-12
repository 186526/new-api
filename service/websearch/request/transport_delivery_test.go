package request

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// oversizedAnswer writes one body of the given size, so the reader limit is
// exercised without a provider's own shape in the way.
func oversizedAnswer(t *testing.T, size int) []byte {
	t.Helper()
	body := make([]byte, size)
	for index := range body {
		body[index] = 'x'
	}
	return body
}

// TestForwardRefusesAnOversizedUpstreamResponse pins the reader limit: a body
// one byte past the limit is an error, not a silently truncated answer, and it
// is marked sent because the upstream may already have billed it. A refusal is
// never cached, so the same key asks the upstream again.
func TestForwardRefusesAnOversizedUpstreamResponse(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = writer.Write(oversizedAnswer(t, forwardResponseLimit+1))
	}))
	defer server.Close()

	build := func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/oversized", nil)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		_, err := Forward(t.Context(), abstract.ChannelContext{}, build, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 2})
		if err == nil {
			t.Fatalf("attempt %d: an oversized body was accepted", attempt)
		}
		if !errors.Is(err, errForwardResponseTooLarge) {
			t.Fatalf("attempt %d: error = %v, want errForwardResponseTooLarge", attempt, err)
		}
		if !WasSent(err) {
			t.Fatalf("attempt %d: WasSent = false, want true: an oversized answer was already received", attempt)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream attempts = %d, want 2: an oversized answer must not be cached", calls.Load())
	}
}

// TestForwardAcceptsABodyAtTheLimit pins the other side of the boundary: a body
// exactly at the limit is a normal answer and is cached.
func TestForwardAcceptsABodyAtTheLimit(t *testing.T) {
	answer := oversizedAnswer(t, forwardResponseLimit)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = writer.Write(answer)
	}))
	defer server.Close()

	build := func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/at-limit", nil)
	}
	first, err := Forward(t.Context(), abstract.ChannelContext{}, build, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 5})
	if err != nil {
		t.Fatalf("first attempt: %v", err)
	}
	if len(first.Body) != forwardResponseLimit {
		t.Fatalf("body length = %d, want %d", len(first.Body), forwardResponseLimit)
	}
	second, err := Forward(t.Context(), abstract.ChannelContext{}, build, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 5})
	if err != nil {
		t.Fatalf("second attempt: %v", err)
	}
	if !second.Cached {
		t.Fatal("the second attempt was not served from the cache")
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream attempts = %d, want 1", calls.Load())
	}
}

// TestForwardNeverFallsBackToADirectClientWhenTheProxyIsInvalid pins that an
// explicit proxy configuration which cannot be honored is a pre-send failure:
// the request is not quietly sent around the proxy, and another candidate may
// still be tried.
func TestForwardNeverFallsBackToADirectClientWhenTheProxyIsInvalid(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = writer.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()

	channel := abstract.ChannelContext{Settings: dto.ChannelSettings{Proxy: "ftp://127.0.0.1:1"}}
	_, err := Forward(t.Context(), channel, func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPost, server.URL, nil)
	}, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 2})
	if err == nil {
		t.Fatal("an invalid proxy configuration was accepted")
	}
	if WasSent(err) {
		t.Fatalf("WasSent = true, want false: nothing was sent: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("upstream attempts = %d, want 0: the request bypassed the configured proxy", calls.Load())
	}
}

// TestForwardTreatsADialFailureAsUnsent pins the one Do failure that provably
// precedes transmission. The port is reserved and closed first, so the dial is
// refused deterministically.
func TestForwardTreatsADialFailureAsUnsent(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	target := "http://" + listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}

	_, err = Forward(t.Context(), abstract.ChannelContext{}, func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(`{"q":"birds"}`))
	}, ForwardOptions{CacheTTLSeconds: -1, TimeoutSeconds: 2})
	if err == nil {
		t.Fatal("a refused connection was not reported")
	}
	if WasSent(err) {
		t.Fatalf("WasSent = true, want false for a refused dial: %v", err)
	}
}

// TestForwardKeepsTheHeaderWaitAndCallerValuesInTheSharedAttempt pins that the
// merged attempt still carries the total timeout and the caller's values even
// though it no longer inherits the caller's cancellation.
func TestForwardKeepsTheHeaderWaitAndCallerValuesInTheSharedAttempt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()

	ctx := abstract.WithCacheTenant(t.Context(), 7)
	var (
		sawDeadline  bool
		remaining    time.Duration
		tenant       int
		attemptAlive bool
	)
	build := func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPost, server.URL, nil)
	}
	_, err := Forward(ctx, abstract.ChannelContext{}, build, ForwardOptions{
		CacheTTLSeconds: 60,
		TimeoutSeconds:  2,
		normalize: func(attemptCtx context.Context, entry forwardEntry) (forwardEntry, error) {
			deadline, ok := attemptCtx.Deadline()
			sawDeadline = ok
			if ok {
				remaining = time.Until(deadline)
			}
			tenant = abstract.CacheTenant(attemptCtx)
			attemptAlive = attemptCtx.Err() == nil
			return entry, nil
		},
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if !sawDeadline {
		t.Fatal("the merged attempt carried no deadline: the header wait was lost")
	}
	if remaining <= 0 || remaining > 2*time.Second {
		t.Fatalf("attempt deadline is %v away, want it inside the 2s header wait", remaining)
	}
	if tenant != 7 {
		t.Fatalf("CacheTenant = %d, want 7: the caller's values were lost", tenant)
	}
	if !attemptAlive {
		t.Fatal("the merged attempt was already canceled")
	}
}

// TestForwardSharesOneUpstreamAttemptAcrossConcurrentCallers pins the merge:
// ten callers with one key produce one upstream request, each caller builds its
// own request once on its own goroutine, and at least one waiter is answered by
// the shared attempt rather than by a later cache hit.
func TestForwardSharesOneUpstreamAttemptAcrossConcurrentCallers(t *testing.T) {
	var (
		calls  atomic.Int32
		builds atomic.Int32
	)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		time.Sleep(150 * time.Millisecond)
		_, _ = writer.Write([]byte(`{"results":[{"url":"https://example.com"}]}`))
	}))
	defer server.Close()

	const callers = 10
	build := func(ctx context.Context) (*http.Request, error) {
		builds.Add(1)
		return http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/merged", strings.NewReader(`{"q":"birds"}`))
	}

	type answer struct {
		upstream Upstream
		err      error
	}
	start := make(chan struct{})
	results := make(chan answer, callers)
	var wait sync.WaitGroup
	for index := 0; index < callers; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			upstream, err := Forward(t.Context(), abstract.ChannelContext{}, build, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 5})
			results <- answer{upstream, err}
		}()
	}
	close(start)
	wait.Wait()
	close(results)

	merged := 0
	for result := range results {
		if result.err != nil {
			t.Fatalf("caller failed: %v", result.err)
		}
		if !result.upstream.Cached {
			merged++
		}
		if !strings.Contains(string(result.upstream.Body), "example.com") {
			t.Fatalf("answer body = %q", result.upstream.Body)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream attempts = %d, want 1", calls.Load())
	}
	if merged < 2 {
		t.Fatalf("callers served by the shared attempt = %d, want at least 2: the requests were serialized", merged)
	}
	if builds.Load() != callers {
		t.Fatalf("request builds = %d, want %d: every caller must build on its own goroutine", builds.Load(), callers)
	}
}

// TestForwardCancelsTheSharedAttemptOnlyWhenTheLastWaiterLeaves pins the
// lifetime of a merged attempt: while one caller still waits, another caller
// leaving must not abort the upstream request, and once the last one leaves the
// attempt is canceled.
func TestForwardCancelsTheSharedAttemptOnlyWhenTheLastWaiterLeaves(t *testing.T) {
	var (
		calls        atomic.Int32
		upstreamGone atomic.Int32
		arrived      = make(chan struct{}, 1)
		release      = make(chan struct{})
	)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		_, _ = io.ReadAll(req.Body)
		if calls.Add(1) == 1 {
			arrived <- struct{}{}
		}
		select {
		case <-release:
		case <-req.Context().Done():
			upstreamGone.Add(1)
			return
		}
		_, _ = writer.Write([]byte(`{"results":[{"url":"https://example.com"}]}`))
	}))
	defer server.Close()

	build := func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/lifetime", strings.NewReader(`{"q":"birds"}`))
	}

	leavingCtx, leave := context.WithCancel(t.Context())
	leaveResult := make(chan error, 1)
	go func() {
		_, err := Forward(leavingCtx, abstract.ChannelContext{}, build, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 5})
		leaveResult <- err
	}()
	<-arrived

	waitingResult := make(chan error, 1)
	go func() {
		_, err := Forward(t.Context(), abstract.ChannelContext{}, build, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 5})
		waitingResult <- err
	}()
	// Let the second caller join the running attempt, then take the first one out.
	time.Sleep(50 * time.Millisecond)
	leave()

	if err := <-leaveResult; err == nil || !WasSent(err) {
		t.Fatalf("the leaving caller reported err = %v, WasSent = %v; want a sent error so it does not retry", err, WasSent(err))
	}
	if upstreamGone.Load() != 0 {
		t.Fatal("the shared attempt was canceled while a caller was still waiting")
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream attempts = %d after one waiter left, want 1", calls.Load())
	}

	close(release)
	if err := <-waitingResult; err != nil {
		t.Fatalf("the remaining caller failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream attempts = %d, want 1", calls.Load())
	}
}

// TestForwardCanceledWaiterDoesNotRestartTheAttempt pins that the last waiter
// leaving cancels the upstream call instead of leaving it running, and that the
// canceled caller is told the request may have been sent so it does not try a
// second, billable candidate.
func TestForwardCanceledWaiterDoesNotRestartTheAttempt(t *testing.T) {
	var (
		calls  atomic.Int32
		gone   atomic.Int32
		start  = make(chan struct{}, 1)
		failed error
	)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		_, _ = io.ReadAll(req.Body)
		calls.Add(1)
		start <- struct{}{}
		<-req.Context().Done()
		gone.Add(1)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Forward(ctx, abstract.ChannelContext{}, func(ctx context.Context) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/canceled", strings.NewReader(`{"q":"birds"}`))
		}, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 30})
		done <- err
	}()
	<-start
	failed = <-done
	if failed == nil {
		t.Fatal("a canceled caller was answered")
	}
	if !WasSent(failed) {
		t.Fatalf("WasSent = false for a canceled caller, want true: %v", failed)
	}
	deadline := time.Now().Add(2 * time.Second)
	for gone.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if gone.Load() == 0 {
		t.Fatal("the shared attempt kept running after the last waiter left")
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream attempts = %d, want 1", calls.Load())
	}
}

// TestForwardAppliesTheHeaderWaitToTheSharedAttempt pins that the merged attempt
// still times out: an upstream that never answers fails the caller inside the
// configured header wait instead of running forever.
func TestForwardAppliesTheHeaderWaitToTheSharedAttempt(t *testing.T) {
	blocked := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		<-blocked
	}))
	defer server.Close()
	defer close(blocked)

	started := time.Now()
	_, err := Forward(t.Context(), abstract.ChannelContext{}, func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/slow", nil)
	}, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 1})
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("a silent upstream was answered")
	}
	if !WasSent(err) {
		t.Fatalf("WasSent = false for a silent upstream, want true: %v", err)
	}
	if elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("Forward returned after %v, want it inside the 1s header wait", elapsed)
	}
}

// TestForwardSendsTheCapturedBodyVerbatim pins the request snapshot: the body
// and headers built once on the caller's goroutine are what the upstream
// receives, whichever goroutine sends them.
func TestForwardSendsTheCapturedBodyVerbatim(t *testing.T) {
	const payload = `{"query":"birds","count":3}`
	var seen atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		seen.Store(string(body) + "\x00" + req.Method + "\x00" + req.Header.Get("X-Signature") + "\x00" + req.URL.Path)
		_, _ = writer.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()

	_, err := Forward(t.Context(), abstract.ChannelContext{}, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/verbatim", strings.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-Signature", "signed-once")
		return req, nil
	}, ForwardOptions{CacheTTLSeconds: -1, TimeoutSeconds: 2})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	want := payload + "\x00POST\x00signed-once\x00/verbatim"
	if got := seen.Load().(string); got != want {
		t.Fatalf("upstream saw %q, want %q", got, want)
	}
}

// TestClassifyForwardErrorSeparatesDialFailures pins the send classification
// itself: a dial and a proxy CONNECT fail before any request byte is sent, and
// everything else may already have reached the upstream. A dial error also has to
// come from a transport this package built and from an attempt that never
// obtained a connection nor wrote a request, otherwise it is only possibly sent.
func TestClassifyForwardErrorSeparatesDialFailures(t *testing.T) {
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	proxy := &net.OpError{Op: "proxyconnect", Net: "tcp", Err: errors.New("proxy refused")}
	write := &net.OpError{Op: "write", Net: "tcp", Err: errors.New("broken pipe")}
	untouched := &forwardDelivery{}
	connected := &forwardDelivery{}
	connected.gotConn.Store(true)
	written := &forwardDelivery{}
	written.wrote.Store(true)

	for _, tc := range []struct {
		name     string
		err      error
		trusted  bool
		delivery *forwardDelivery
		sent     bool
	}{
		{"a dial failure before any connection", dial, true, untouched, false},
		{"a wrapped dial failure before any connection", fmt.Errorf("post: %w", dial), true, untouched, false},
		{"a proxy CONNECT failure before any connection", proxy, true, untouched, false},
		{"a dial failure from a transport this package did not build", dial, false, untouched, true},
		{"a dial failure after a connection was obtained", dial, true, connected, true},
		{"a dial failure after a request was written", dial, true, written, true},
		{"a write failure", write, true, written, true},
		{"a TLS handshake failure", errors.New("tls: handshake failure"), true, connected, true},
		{"an error from an unknown round tripper", errors.New("round tripper failed"), true, untouched, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := WasSent(classifyForwardError(tc.err, tc.trusted, tc.delivery)); got != tc.sent {
				t.Fatalf("WasSent = %v, want %v", got, tc.sent)
			}
		})
	}
}

// TestTrustedTransportAcceptsOnlyTheStandardTransport pins which transports may
// report a dial as proof that nothing was sent. A wrapped transport is the case
// the rule exists for: the wrapper can answer a request and then return a dial
// error, so neither it nor any other foreign transport may license another
// candidate. A client with no transport of its own is judged as the
// http.DefaultTransport instance it resolves to, which is a variable.
func TestTrustedTransportAcceptsOnlyTheStandardTransport(t *testing.T) {
	sharded, err := service.GetHttpClientWithProxySettings("", dto.ChannelSettings{HTTP2ConnectionShards: 3})
	if err != nil {
		t.Fatalf("sharded client: %v", err)
	}
	if _, ok := sharded.Transport.(*http.Transport); ok {
		t.Fatal("the sharded client unexpectedly used a bare transport")
	}
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()

	for _, tc := range []struct {
		name      string
		transport http.RoundTripper
		want      bool
	}{
		{"a standard transport", &http.Transport{}, true},
		{"the client pool's sharded transport", sharded.Transport, true},
		{"a wrapped standard transport", answeringRoundTripper{&http.Transport{}}, false},
		{"a foreign transport", &countingRoundTripper{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := trustedTransport(tc.transport); got != tc.want {
				t.Fatalf("trustedTransport = %v, want %v", got, tc.want)
			}
		})
	}

	http.DefaultTransport = &countingRoundTripper{}
	if got := forwardTransport(&http.Client{}); got != http.DefaultTransport {
		t.Fatalf("a client with no transport resolved to %T, want http.DefaultTransport", got)
	}
	if trustedTransport(forwardTransport(&http.Client{})) {
		t.Fatal("a replaced http.DefaultTransport was trusted")
	}
	http.DefaultTransport = &http.Transport{}
	if !trustedTransport(forwardTransport(&http.Client{})) {
		t.Fatal("a standard http.DefaultTransport was not trusted")
	}
}

// answeringRoundTripper wraps a transport and reports a dial failure instead of
// forwarding the request, which is how a transport can claim a send that never
// happened.
type answeringRoundTripper struct{ inner http.RoundTripper }

func (r answeringRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
}

// countingRoundTripper answers with a fixed body and counts how often it was
// asked, so a test can prove an attempt was or was not made.
type countingRoundTripper struct {
	calls atomic.Int32
}

func (r *countingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	r.calls.Add(1)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"results":[{"url":"https://example.com"}]}`)),
	}, nil
}

// TestForwardBuildsTheRequestOnce pins the gin-context rule: the builder runs
// once on the caller's goroutine even when the answer comes from the cache and
// the attempt is shared, so a builder that reads a request-scoped context never
// runs after the request ended.
func TestForwardBuildsTheRequestOnce(t *testing.T) {
	var builds atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()

	build := func(ctx context.Context) (*http.Request, error) {
		builds.Add(1)
		return http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/once", strings.NewReader(`{"q":"birds"}`))
	}
	for attempt := 0; attempt < 3; attempt++ {
		if _, err := Forward(t.Context(), abstract.ChannelContext{}, build, ForwardOptions{CacheTTLSeconds: 60, TimeoutSeconds: 2}); err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
	}
	if builds.Load() != 3 {
		t.Fatalf("builds = %d, want 3: one per call, never two", builds.Load())
	}
}
