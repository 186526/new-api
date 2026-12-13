package channel

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

type upstreamTraceContextKey struct{}

// upstreamTrace records the connection phases of one attempt. The httptrace
// callbacks run on transport goroutines, so every field is guarded by mu.
type upstreamTrace struct {
	mu sync.Mutex

	dnsStart     time.Time
	dnsDone      time.Time
	connectStart time.Time
	connectDone  time.Time
	tlsStart     time.Time
	tlsDone      time.Time
	bodyWritten  time.Time
	firstByte    time.Time

	connectAttempts int
	connReused      bool
	remoteAddr      string
}

// attachUpstreamTrace binds the trace to the request context. The request must
// already carry the client context, otherwise the trace cannot observe it.
func attachUpstreamTrace(req *http.Request) *http.Request {
	trace := &upstreamTrace{}
	clientTrace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) {
			trace.markDNSStart()
		},
		DNSDone: func(httptrace.DNSDoneInfo) {
			trace.markDNSDone()
		},
		ConnectStart: func(_, _ string) {
			trace.markConnectStart()
		},
		ConnectDone: func(_, addr string, err error) {
			trace.markConnectDone(addr, err)
		},
		TLSHandshakeStart: func() {
			trace.markTLSStart()
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			trace.markTLSDone(err)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			trace.markBodyWritten(info.Err)
		},
		GotFirstResponseByte: func() {
			trace.markFirstByte()
		},
		GotConn: func(info httptrace.GotConnInfo) {
			trace.markConn(info)
		},
	}
	ctx := httptrace.WithClientTrace(req.Context(), clientTrace)
	ctx = context.WithValue(ctx, upstreamTraceContextKey{}, trace)
	return req.WithContext(ctx)
}

// commitUpstreamTrace copies the completed trace onto the relay info. It is
// called only after the attempt produced response headers, so a retry does not
// inherit the failed attempt's phases.
func commitUpstreamTrace(req *http.Request, info *relaycommon.RelayInfo, proto string) {
	if req == nil || info == nil {
		return
	}
	trace, _ := req.Context().Value(upstreamTraceContextKey{}).(*upstreamTrace)
	if trace == nil {
		return
	}
	wire := trace.snapshot()
	wire.Proto = proto
	info.UpstreamWireTrace = wire
}

func (t *upstreamTrace) markDNSStart() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dnsStart.IsZero() {
		t.dnsStart = time.Now()
	}
}

func (t *upstreamTrace) markDNSDone() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dnsDone.IsZero() {
		t.dnsDone = time.Now()
	}
}

func (t *upstreamTrace) markConnectStart() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.connectAttempts++
	if t.connectStart.IsZero() {
		t.connectStart = time.Now()
	}
}

func (t *upstreamTrace) markConnectDone(addr string, err error) {
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.connectDone = time.Now()
	t.remoteAddr = addr
}

func (t *upstreamTrace) markTLSStart() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tlsStart.IsZero() {
		t.tlsStart = time.Now()
	}
}

func (t *upstreamTrace) markTLSDone(err error) {
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tlsDone.IsZero() {
		t.tlsDone = time.Now()
	}
}

// markBodyWritten records a completed write. WroteRequest also fires when the
// write failed, and a failed write never finished reading the reader either.
func (t *upstreamTrace) markBodyWritten(err error) {
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.bodyWritten.IsZero() {
		t.bodyWritten = time.Now()
	}
}

// requestBodyWritten reports whether the transport finished its write of the
// request body for this attempt. WroteRequest(nil) means the write operation
// ended and the transport will not read the original reader again; it is not
// proof the upstream received the bytes: the callback runs before the write
// buffer is flushed, and an upstream that answers early can leave the whole
// body unread while the callback still reports success. Releasing the storage
// after this callback is safe because nothing reads it any more, not because
// the body was delivered.
func (t *upstreamTrace) requestBodyWritten() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.bodyWritten.IsZero()
}

// upstreamRequestBodyWritten reports whether the attempt that produced this
// request already ended its write, so the transport no longer reads the
// original reader. A request without a trace never qualifies.
func upstreamRequestBodyWritten(req *http.Request) bool {
	if req == nil {
		return false
	}
	trace, _ := req.Context().Value(upstreamTraceContextKey{}).(*upstreamTrace)
	return trace != nil && trace.requestBodyWritten()
}

func (t *upstreamTrace) markFirstByte() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.firstByte.IsZero() {
		t.firstByte = time.Now()
	}
}

func (t *upstreamTrace) markConn(info httptrace.GotConnInfo) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.connReused = info.Reused
	if info.Conn != nil && info.Conn.RemoteAddr() != nil {
		t.remoteAddr = info.Conn.RemoteAddr().String()
	}
}

func (t *upstreamTrace) snapshot() *relaycommon.UpstreamWireTrace {
	t.mu.Lock()
	defer t.mu.Unlock()
	return &relaycommon.UpstreamWireTrace{
		DNSStart:        t.dnsStart,
		DNSDone:         t.dnsDone,
		ConnectStart:    t.connectStart,
		ConnectDone:     t.connectDone,
		TLSStart:        t.tlsStart,
		TLSDone:         t.tlsDone,
		BodyWritten:     t.bodyWritten,
		FirstByte:       t.firstByte,
		ConnectAttempts: t.connectAttempts,
		ConnReused:      t.connReused,
		RemoteAddr:      t.remoteAddr,
	}
}

// diagnosticUpstreamHeaders keeps only the headers that describe where the
// upstream spent its time. Account-level quota headers are deliberately absent:
// they must not reach a log reader.
func diagnosticUpstreamHeaders(header http.Header) map[string]string {
	keys := []string{
		"x-envoy-upstream-service-time",
		"x-kong-upstream-latency",
		"x-kong-request-id",
		"mistral-correlation-id",
		"cf-ray",
	}
	kept := make(map[string]string, len(keys))
	for _, key := range keys {
		value := strings.TrimSpace(header.Get(key))
		if value == "" {
			continue
		}
		if len(value) > 128 {
			value = value[:128]
		}
		kept[key] = value
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}
