package request

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/websearch_setting"

	"github.com/QuantumNous/new-api/service/redaction"
	"github.com/samber/hot"
)

const (
	// forwardCacheNamespace carries a version because forwardEntry is what the
	// cache serializes: an entry written by a build whose forwardEntry had
	// fewer fields would be read back with the new ones unset.
	forwardCacheNamespace = "websearch:forward:v6"
	forwardCacheCapacity  = 5000
	// forwardResponseLimit caps one upstream body. Every provider this package
	// speaks to answers with a search result list or one extracted page, so 8
	// MiB is far beyond a legitimate body and bounds a misbehaving upstream. A
	// body past the limit is an error rather than a truncated answer.
	forwardResponseLimit = 8 << 20
)

// errForwardResponseTooLarge marks an upstream body past forwardResponseLimit.
// The upstream already received the request, so it is reported as sent: another
// candidate must not be billed for the same client request.
var errForwardResponseTooLarge = errors.New("websearch: upstream response exceeds the size limit")

// forwardEntry is what the cache stores: the parts of an answer a renderer
// reads. Header is kept because a native pass-through returns the upstream's own
// headers to the client.
//
// Outline and Language are what a fetched page's footer needs to describe the
// document. They are stored rather than derived, because the response that named
// the document's type is gone by the time a later range reads the entry: the
// address names the file, and the address is not part of the entry.
type forwardEntry struct {
	StatusCode  int    `json:"status_code"`
	ContentType string `json:"content_type"`
	Body        []byte `json:"body"`
	Title       string `json:"title"`
	Outline     string `json:"outline,omitempty"`
	Language    string `json:"language,omitempty"`
	// FinalURL is the address a redirect finished at. It is stored for the same
	// reason the outline is: an answer read back from the cache never sees the
	// response that carried the address.
	FinalURL string      `json:"final_url,omitempty"`
	Header   http.Header `json:"header"`
	// Local entries with validators outlive their freshness window.
	FreshUntil  int64 `json:"fresh_until,omitempty"`
	publication *localPublication
}

var (
	forwardCacheOnce sync.Once
	forwardCache     *cachex.HybridCache[forwardEntry]
	forwardFlights   = &forwardFlightGroup{flights: make(map[string]*forwardFlight)}
)

func getForwardCache() *cachex.HybridCache[forwardEntry] {
	forwardCacheOnce.Do(func() {
		forwardCache = cachex.NewHybridCache[forwardEntry](cachex.HybridCacheConfig[forwardEntry]{
			Namespace:  cachex.Namespace(forwardCacheNamespace),
			Redis:      common.RDB,
			RedisCodec: cachex.JSONCodec[forwardEntry]{},
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			Memory: func() *hot.HotCache[string, forwardEntry] {
				return hot.NewHotCache[string, forwardEntry](hot.LRU, forwardCacheCapacity).
					WithTTL(time.Duration(effectiveSearchTTL(0)) * time.Second).
					WithJanitor().
					Build()
			},
		})
	})
	return forwardCache
}

// ForwardOptions tunes one forwarded request. Every field falls back to the
// global setting when it is zero, so a caller only fills what it overrides.
type ForwardOptions struct {
	// CacheKey is what the answer depends on beyond the URL and the body, such
	// as the query text.
	CacheKey string
	// Search selects the search cache TTL over the fetch one.
	Search bool
	// CacheTTLSeconds overrides the TTL for this request. Zero follows the
	// global setting, a negative value skips the cache entirely.
	CacheTTLSeconds int
	// TimeoutSeconds overrides the header wait. Zero follows the global setting.
	TimeoutSeconds int
	cacheSubject   string
	stableBodyKey  bool // CacheKey replaces a body containing generated, nonsemantic fields.
	normalize      func(context.Context, forwardEntry) (forwardEntry, error)
}

// Forward returns the first upstream response, including refusals. Only a
// failure known to precede transmission permits another candidate.
//
// The request is built once here, on the caller's goroutine, and the shared
// attempt that follows only sends the bytes it captured: a builder that reads a
// gin context therefore never runs after the caller's request ended.
func Forward(ctx context.Context, channel abstract.ChannelContext, build func(context.Context) (*http.Request, error), options ForwardOptions) (Upstream, error) {
	settings := websearch_setting.Get()

	timeout := options.TimeoutSeconds
	if timeout <= 0 {
		timeout = settings.ResponseHeaderTimeoutSeconds
	}
	if timeout <= 0 {
		timeout = 25
	}
	headerWait := time.Duration(timeout) * time.Second

	plan, err := buildForwardPlan(ctx, build)
	if err != nil {
		return Upstream{}, notSent(err)
	}
	client, err := forwardClient(channel)
	if err != nil {
		return Upstream{}, notSent(err)
	}
	// Resolve the transport once: a client without one is sent through
	// http.DefaultTransport, which is a variable, so the instance that decides
	// trust has to be the instance that sends.
	transport := forwardTransport(client)
	trusted := trustedTransport(transport)
	fetch := func(ctx context.Context) (forwardEntry, error) {
		attemptCtx, cancel := context.WithTimeout(ctx, headerWait)
		defer cancel()
		entry, err := forwardOnce(attemptCtx, client, transport, plan, trusted)
		if err != nil || options.normalize == nil {
			return entry, err
		}
		return options.normalize(attemptCtx, entry)
	}
	ttl := forwardCacheTTL(options, settings)
	if redaction.IsProtectedRequest(ctx) || ttl <= 0 {
		entry, err := fetch(ctx)
		return entryUpstream(entry, false), err
	}

	key, err := forwardKey(ctx, channel, plan, options)
	if err != nil {
		return Upstream{}, notSent(err)
	}
	entry, cached, err := forwardCached(ctx, options.cacheSubject, key, ttl, fetch)
	if err != nil {
		return Upstream{}, err
	}
	return entryUpstream(entry, cached), nil
}

// forwardThrough answers one request from the shared cache, and otherwise runs
// fetch once on behalf of every caller that arrived with the same key.
//
// It is the path every provider takes, including the one that fetches in
// process and therefore builds no *http.Request: a page read locally is cached
// and merged exactly like a page an upstream was asked for.
func forwardThrough(ctx context.Context, key string, ttl time.Duration, fetch func(context.Context) (forwardEntry, error)) (forwardEntry, bool, error) {
	if ttl > 0 {
		if entry, found := lookupForward(key); found {
			return entry, true, nil
		}
	}
	return forwardFlights.join(ctx, key, ttl, fetch)
}

// CacheKeyFor builds the key a provider that has no request of its own uses,
// so its answers live in the same cache as the rest without colliding with
// another provider's entry for the same input.
func CacheKeyFor(namespace, input string) string {
	sum := sha256.Sum256([]byte(namespace + "\x00" + input))
	return hex.EncodeToString(sum[:])
}

// CacheTTL resolves the lifetime a provider that builds no request of its own
// uses, from the same two levels Forward reads.
func CacheTTL(search bool, override int) time.Duration {
	return forwardCacheTTL(ForwardOptions{Search: search, CacheTTLSeconds: override}, websearch_setting.Get())
}

func entryUpstream(entry forwardEntry, cached bool) Upstream {
	return Upstream{
		StatusCode: entry.StatusCode,
		Header:     entry.Header,
		Body:       entry.Body,
		Title:      entry.Title,
		Cached:     cached,
	}
}

// forwardPlan is one request captured on the caller's goroutine: method, URL,
// headers and body are copied out of the *http.Request the builder produced, so
// the shared attempt that sends it reads nothing the caller still owns. A
// builder that signs headers through a gin context therefore runs exactly once,
// before the caller returns, and never from the merge goroutine.
type forwardPlan struct {
	method string
	target *url.URL
	host   string
	header http.Header
	body   []byte
}

func buildForwardPlan(ctx context.Context, build func(context.Context) (*http.Request, error)) (forwardPlan, error) {
	req, err := build(ctx)
	if err != nil {
		return forwardPlan{}, err
	}
	if req == nil {
		return forwardPlan{}, errors.New("websearch: request builder returned no request")
	}
	if req.URL == nil {
		return forwardPlan{}, errors.New("websearch: request builder returned a request without a URL")
	}
	plan := forwardPlan{
		method: req.Method,
		target: cloneURL(req.URL),
		host:   req.Host,
		header: req.Header.Clone(),
	}
	if req.Body != nil {
		body, readErr := io.ReadAll(req.Body)
		closeErr := req.Body.Close()
		if readErr != nil {
			return forwardPlan{}, readErr
		}
		if closeErr != nil {
			return forwardPlan{}, closeErr
		}
		plan.body = body
	}
	return plan, nil
}

// request rebuilds the request for one attempt. GetBody stays unset for the
// same reason forwardOnce used to clear it: the transport must not replay a
// body this package was paid once to send.
func (plan forwardPlan) request(ctx context.Context) *http.Request {
	req := &http.Request{
		Method:     plan.method,
		URL:        cloneURL(plan.target),
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     plan.header.Clone(),
		Host:       plan.host,
	}
	if len(plan.body) > 0 {
		req.Body = io.NopCloser(bytes.NewReader(plan.body))
		req.ContentLength = int64(len(plan.body))
	} else {
		req.Body = http.NoBody
	}
	return req.WithContext(ctx)
}

func forwardOnce(ctx context.Context, client *http.Client, transport http.RoundTripper, plan forwardPlan, trusted bool) (forwardEntry, error) {
	if err := ctx.Err(); err != nil {
		return forwardEntry{}, notSent(err)
	}

	// The client is shared with other relays. Do not change their redirect policy,
	// and send through the transport instance trust was decided on: a client with
	// no transport would otherwise read http.DefaultTransport again at send time,
	// after another init could have replaced it.
	oneShot := *client
	oneShot.Transport = transport
	oneShot.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	delivery := &forwardDelivery{}
	req := plan.request(ctx)
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), delivery.clientTrace()))
	resp, err := oneShot.Do(req)
	if err != nil {
		return forwardEntry{}, classifyForwardError(err, trusted, delivery)
	}
	defer resp.Body.Close()

	// Read one byte past the limit: a body at the limit is answered, a body
	// past it is refused rather than silently truncated and cached.
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, forwardResponseLimit+1))
	if readErr != nil {
		return forwardEntry{}, sentError{readErr}
	}
	if len(body) > forwardResponseLimit {
		return forwardEntry{}, sentError{errForwardResponseTooLarge}
	}
	return forwardEntry{
		StatusCode:  resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
		Body:        body,
		Header:      resp.Header.Clone(),
	}, nil
}

// forwardDelivery records what the transport reported about the wire of one
// attempt. It is the evidence that decides whether a dial error really happened
// before the request was written.
type forwardDelivery struct {
	gotConn atomic.Bool
	wrote   atomic.Bool
}

func (delivery *forwardDelivery) clientTrace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		GotConn:      func(httptrace.GotConnInfo) { delivery.gotConn.Store(true) },
		WroteHeaders: func() { delivery.wrote.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { delivery.wrote.Store(true) },
	}
}

// provesNothingWritten reports whether no connection was obtained and no
// request byte was written, which is what a dial failure looks like when it
// really preceded transmission.
func (delivery *forwardDelivery) provesNothingWritten() bool {
	return !delivery.gotConn.Load() && !delivery.wrote.Load()
}

// classifyForwardError separates the send failures that provably precede
// transmission from the rest. Three facts must hold together: the transport is
// one this package can trust, the error is a dial or the CONNECT a proxy needs,
// and the trace saw neither a connection nor a written request. Every other error
// — a TLS handshake, a write after the request went out, an error from a
// RoundTripper this package does not know, or a plain error — may already have
// been billed and is reported as sent.
func classifyForwardError(err error, trusted bool, delivery *forwardDelivery) error {
	if trusted && delivery != nil && delivery.provesNothingWritten() {
		var opErr *net.OpError
		if errors.As(err, &opErr) && (opErr.Op == "dial" || opErr.Op == "proxyconnect") {
			return notSent(err)
		}
	}
	return sentError{err}
}

// cloneURL copies a request URL so the captured plan never aliases a value the
// caller built and may still change.
func cloneURL(target *url.URL) *url.URL {
	if target == nil {
		return nil
	}
	cloned := *target
	return &cloned
}

// sentError marks a failure that may already have been billed, so the caller
// stops trying candidates instead of paying twice for one client request.
type sentError struct{ error }

func (e sentError) Unwrap() error { return e.error }

// notSent marks a failure that provably never reached the upstream: a bad
// request built here, missing credentials, or a dial failure.
func notSent(err error) error {
	if err == nil {
		return nil
	}
	return &unsentError{error: err}
}

type unsentError struct{ error }

func (e *unsentError) Unwrap() error { return e.error }

// WasSent reports whether the request may have reached the upstream, which is
// the only question that decides whether another candidate may be tried.
func WasSent(err error) bool {
	if err == nil {
		return false
	}
	var sent sentError
	if errors.As(err, &sent) {
		return true
	}
	var unsent *unsentError
	return !errors.As(err, &unsent)
}

// forwardClient builds the client one forwarded request is sent through. It is a
// variable so a test can drive a transport this package cannot build, such as one
// that answers a request and then reports a dial failure; trust is still decided
// by trustedTransport, so an injected transport never licenses a second candidate.
var forwardClient = channelHTTPClient

// trustedTransport reports whether a dial failure from this transport proves that
// nothing was written. Only a transport that dials, then writes, and reports both
// through httptrace keeps that property. A transport this package cannot name — a
// wrapper, a replacement, one that answers a request and then reports a dial — is
// treated as possibly sent, so it never licenses a second billed candidate.
//
// It judges the instance forwardTransport resolved, which is the same one
// forwardOnce sends: a client with no transport of its own would otherwise be
// read as http.DefaultTransport at send time, after it may have been replaced.
func trustedTransport(transport http.RoundTripper) bool {
	// A nil transport decides nothing: http.DefaultTransport itself is a variable
	// and a caller may have cleared it, and reflect.TypeOf(nil) has no Kind.
	if transport == nil {
		return false
	}
	// net/http's own transport reports the dial, the connection and the write
	// through the request's trace.
	if _, standard := transport.(*http.Transport); standard {
		return true
	}
	// The client pool's sharded transport lives in the service package and
	// delegates every request to a net/http transport with the same request
	// context, so the recorded trace still describes the wire. Anything else is
	// unknown.
	concrete := reflect.TypeOf(transport)
	if concrete.Kind() == reflect.Pointer {
		concrete = concrete.Elem()
	}
	return concrete.PkgPath() == "github.com/QuantumNous/new-api/service" && concrete.Name() == "shardedRoundTripper"
}

// forwardTransport resolves the transport one forwarded request is sent through.
// A client without one uses http.DefaultTransport, and that value is read once
// here so the instance trust is judged on is the instance that sends.
func forwardTransport(client *http.Client) http.RoundTripper {
	if client.Transport != nil {
		return client.Transport
	}
	return http.DefaultTransport
}

// channelHTTPClient builds the client a channel's proxy and transport settings
// ask for, which is the same client the relay paths use so a channel's timeout
// and proxy settings apply here too.
//
// An explicit configuration that cannot be honored is an error, never a reason
// to use http.DefaultClient: that would send around a proxy the operator
// configured.
func channelHTTPClient(channel abstract.ChannelContext) (*http.Client, error) {
	client, err := service.GetHttpClientWithProxySettings(channel.Settings.Proxy, channel.Settings)
	if err != nil {
		return nil, fmt.Errorf("websearch: channel %d proxy configuration: %w", channel.ChannelID, err)
	}
	if client == nil {
		return nil, fmt.Errorf("websearch: channel %d proxy configuration produced no client", channel.ChannelID)
	}
	return client, nil
}

// forwardCacheTTL resolves the cache lifetime for one request. A channel
// setting wins over the global default, and a negative value on either level
// disables the cache.
func forwardCacheTTL(options ForwardOptions, settings websearch_setting.WebSearchSetting) time.Duration {
	if options.CacheTTLSeconds < 0 {
		return 0
	}
	ttlSeconds := options.CacheTTLSeconds
	if ttlSeconds == 0 {
		ttlSeconds = settings.FetchCacheTTLSeconds
		if options.Search {
			ttlSeconds = settings.SearchCacheTTLSeconds
		}
	}
	if ttlSeconds < 0 {
		return 0
	}
	if ttlSeconds == 0 {
		ttlSeconds = 600
		if !options.Search {
			ttlSeconds = 3600
		}
	}
	return time.Duration(ttlSeconds) * time.Second
}

// effectiveSearchTTL keeps the memory cache's default lifetime in step with the
// configured search TTL, which is the shorter of the two the cache serves.
func effectiveSearchTTL(ttlSeconds int) int {
	if ttlSeconds <= 0 {
		ttlSeconds = websearch_setting.SearchCacheTTL()
	}
	if ttlSeconds <= 0 {
		ttlSeconds = 600
	}
	return ttlSeconds
}

// forwardKey separates the provider from its input, so two providers that
// answer the same query never read each other's entry.
func forwardKey(ctx context.Context, channel abstract.ChannelContext, plan forwardPlan, options ForwardOptions) (string, error) {
	policy, _ := abstract.RequestRoutingPolicy(ctx)
	hash := sha256.New()
	fmt.Fprintf(hash, "http:%d:%d:%s\x00%s\x00%s\x00%s\x00", channel.ChannelType, channel.ChannelID, policy.Group, plan.method, plan.target.String(), options.CacheKey)
	if err := plan.header.Write(hash); err != nil {
		return "", err
	}
	if !options.stableBodyKey {
		if _, err := hash.Write(plan.body); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func lookupForward(key string) (forwardEntry, bool) {
	entry, found, err := getForwardCache().Get(key)
	if err != nil {
		logger.LogWarn(context.Background(), "websearch: forward cache read failed: %v", err)
		return forwardEntry{}, false
	}
	entry.publication = nil
	return entry, found && (entry.FreshUntil == 0 || entry.FreshUntil > time.Now().UnixNano())
}

func storeForward(key string, entry forwardEntry, ttl time.Duration) {
	if publication := entry.publication; publication != nil {
		if publication.key == "" {
			return
		}
		key, ttl = publication.key, publication.retention
		if ttl <= 0 {
			if _, err := getForwardCache().DeleteMany([]string{key}); err != nil {
				logger.LogWarn(context.Background(), "websearch: local cache eviction failed: %v", err)
			}
			return
		}
		entry.publication = nil
	}
	if err := getForwardCache().SetWithTTL(key, entry, ttl); err != nil {
		logger.LogWarn(context.Background(), "websearch: forward cache write failed: %v", err)
	}
}

// storeForwardFunc is the write publication uses, so a test can hold one store
// open and prove that a leaving waiter does not wait for it.
var storeForwardFunc = storeForward
