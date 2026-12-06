package service

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const (
	// http2SendPingTimeout is how long an idle HTTP/2 connection may stay silent
	// before the client sends a PING.
	http2SendPingTimeout = 15 * time.Second
	// http2PingTimeout is how long the client waits for the PING ACK before it
	// closes the connection.
	http2PingTimeout = 5 * time.Second
	// preferIPv4DialBudget is how long an IPv4 connection attempt may take
	// before the dialer falls back to the transport's normal address order.
	preferIPv4DialBudget = 300 * time.Millisecond
)

// shardedRoundTripper fans requests for each origin across N independent
// transports so each origin can keep N reusable HTTP/2 connections.
type shardedRoundTripper struct {
	shards   []http.RoundTripper
	n        uint32
	policy   HTTPTransportPolicy
	counters sync.Map // origin -> *atomic.Uint32
}

func newShardedRoundTripper(policy HTTPTransportPolicy, factory func() *http.Transport) *shardedRoundTripper {
	n := max(policy.Shards, 1)
	shards := make([]http.RoundTripper, n)
	for i := 0; i < n; i++ {
		transport := factory()
		transport.MaxIdleConns = max(1, transport.MaxIdleConns/n)
		transport.MaxIdleConnsPerHost = max(1, transport.MaxIdleConnsPerHost/n)
		shards[i] = transport
	}
	return &shardedRoundTripper{
		shards: shards,
		n:      uint32(n),
		policy: policy,
	}
}

func originKey(req *http.Request) string {
	if req == nil || req.URL == nil {
		return ""
	}
	return strings.ToLower(req.URL.Scheme) + "://" + req.URL.Host
}

func (s *shardedRoundTripper) pickShard(origin string) uint32 {
	if s.n <= 1 {
		return 0
	}
	counterAny, _ := s.counters.LoadOrStore(origin, &atomic.Uint32{})
	counter := counterAny.(*atomic.Uint32)
	return (counter.Add(1) - 1) % s.n
}

func (s *shardedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	origin := originKey(req)
	idx := s.pickShard(origin)
	resp, err := s.shards[idx].RoundTrip(req)
	if common.DebugEnabled {
		proto := ""
		if resp != nil {
			proto = resp.Proto
		}
		host := ""
		if req != nil && req.URL != nil {
			host = req.URL.Host
		}
		logger.LogDebug(
			req.Context(),
			"http transport: host=%s protocol=%s shard=%d/%d policy=%s negotiated=%s",
			host,
			s.policy.Protocol,
			idx,
			s.n,
			s.policy.cacheKeyPart(),
			proto,
		)
	}
	return resp, err
}

func (s *shardedRoundTripper) CloseIdleConnections() {
	for _, shard := range s.shards {
		closeIdleConnections(shard)
	}
}

func closeIdleConnections(rt http.RoundTripper) {
	type idleCloser interface {
		CloseIdleConnections()
	}
	if closer, ok := rt.(idleCloser); ok {
		closer.CloseIdleConnections()
	}
}

// applyHTTP1Force disables automatic HTTP/2 on a never-used transport.
// ForceAttemptHTTP2=false alone is insufficient; a non-nil empty TLSNextProto
// map prevents net/http from wiring HTTP/2.
func applyHTTP1Force(transport *http.Transport) {
	if transport == nil {
		return
	}
	transport.ForceAttemptHTTP2 = false
	transport.DisableKeepAlives = false
	// A transport that was used for HTTP/2 keeps its probe settings; net/http
	// reads HTTP2 independently of ForceAttemptHTTP2, so clear it as well.
	transport.HTTP2 = nil
	transport.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
	if transport.TLSClientConfig != nil {
		cfg := transport.TLSClientConfig.Clone()
		cfg.NextProtos = nil
		transport.TLSClientConfig = cfg
	}
}

func applyHTTPTransportPolicy(transport *http.Transport, policy HTTPTransportPolicy) {
	if transport == nil {
		return
	}
	if policy.ResponseHeaderTimeoutSeconds > 0 {
		transport.ResponseHeaderTimeout = time.Duration(policy.ResponseHeaderTimeoutSeconds) * time.Second
	}
	if policy.PreferIPv4 {
		applyPreferIPv4Dial(transport)
	}
	if policy.Protocol == dto.HTTPProtocolHTTP1 {
		applyHTTP1Force(transport)
		return
	}
	transport.ForceAttemptHTTP2 = true
	transport.DisableKeepAlives = false
	applyHTTP2HealthCheck(transport)
}

// applyPreferIPv4Dial wraps the transport's dialer so a TCP connection tries
// IPv4 first. If that attempt does not connect within preferIPv4DialBudget,
// the wrapper dials again with the transport's original registry order. The
// wrapper stays in place for every new connection of the transport.
func applyPreferIPv4Dial(transport *http.Transport) {
	if transport == nil {
		return
	}
	dial := transport.DialContext
	if dial == nil {
		dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		dial = dialer.DialContext
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" && network != "tcp4" {
			return dial(ctx, network, address)
		}
		ipv4Ctx, cancel := context.WithTimeout(ctx, preferIPv4DialBudget)
		defer cancel()
		if conn, err := dial(ipv4Ctx, "tcp4", address); err == nil {
			return conn, nil
		}
		return dial(ctx, network, address)
	}
}

// applyHTTP2HealthCheck makes the HTTP/2 client probe an idle connection.
// Without it a connection the upstream or a middlebox dropped without a FIN
// stays in the pool, and every request multiplexed onto it waits for the full
// header timeout instead of failing over to a new connection.
func applyHTTP2HealthCheck(transport *http.Transport) {
	// net/http builds its own HTTP/2 transport from Transport.HTTP2 when that
	// field is set, so the probe settings have to live there.
	if transport.HTTP2 == nil {
		transport.HTTP2 = &http.HTTP2Config{}
	}
	transport.HTTP2.SendPingTimeout = http2SendPingTimeout
	transport.HTTP2.PingTimeout = http2PingTimeout
}
