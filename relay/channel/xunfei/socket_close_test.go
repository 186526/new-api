package xunfei

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gorilla/websocket"
)

// framesUpstream accepts the upstream socket, writes the given frames, and then
// stalls. handlerDone closes when the upstream handler returned, which only the
// relay closing the socket makes happen: a hijacked connection is not tracked
// by httptest.Server, so closing the server does not end it.
func framesUpstream(t *testing.T, frames ...string) (socketURL string, handlerDone <-chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		for _, frame := range frames {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				conn.Close()
				return
			}
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				conn.Close()
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	// The upgrade is what hands the 101 back to the dialer, so by the time
	// xunfeiMakeRequest returns its socket is accepted and this handler is
	// stalled in ReadMessage.
	return "ws" + strings.TrimPrefix(server.URL, "http"), done
}

// dialThrough points the adaptor's socket seam at the upstream and, when wrap
// is set, wraps the raw connection the adaptor writes through.
func dialThrough(t *testing.T, socketURL string, wrap func(net.Conn) net.Conn) {
	t.Helper()
	original := xunfeiDialSocket
	t.Cleanup(func() { xunfeiDialSocket = original })
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	if wrap != nil {
		dialer.NetDial = func(network, address string) (net.Conn, error) {
			conn, err := net.Dial(network, address)
			if err != nil {
				return nil, err
			}
			return wrap(conn), nil
		}
	}
	xunfeiDialSocket = func(string) (*websocket.Conn, error) {
		conn, _, err := dialer.Dial(socketURL, nil)
		return conn, err
	}
}

// TestClosingDoneReleasesTheBlockedReader pins that closing done ends the
// reader and the socket together. A stream's client stops reading all the time,
// and the handler's deferred close(done) is the only signal the reader gets; a
// reader that cannot be interrupted there keeps a goroutine and an established
// upstream socket alive for every abandoned request until the upstream closes.
func TestClosingDoneReleasesTheBlockedReader(t *testing.T) {
	socketURL, handlerDone := framesUpstream(t)
	dialThrough(t, socketURL, nil)

	_, _, done, err := xunfeiMakeRequest(dto.GeneralOpenAIRequest{Model: "generalv3.5"}, "generalv3.5", socketURL, "app")
	if err != nil {
		t.Fatalf("xunfeiMakeRequest() error: %v", err)
	}

	close(done)

	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the upstream socket is still open after done closed: the reader is still blocked and the socket leaked")
	}
}

// failingFrameConn is a connection whose opening handshake succeeds and whose
// frame writes fail, the way an over-buffered or half-closed socket fails.
// Closing it does reach the upstream, so the upstream only learns the socket is
// gone if the adaptor closes it.
type failingFrameConn struct {
	net.Conn
	frames atomic.Int32
}

func (c *failingFrameConn) Write(p []byte) (int, error) {
	// The HTTP upgrade request starts with GET; every byte after it is a
	// websocket frame.
	if bytes.HasPrefix(p, []byte("GET ")) {
		return c.Conn.Write(p)
	}
	c.frames.Add(1)
	return 0, net.ErrClosed
}

// TestFailedRequestWriteClosesTheSocket pins the handshake that succeeded: the
// request frame is refused, so the adaptor must close the socket it opened.
// Returning the error alone leaves an established upstream connection with no
// owner and no reader.
func TestFailedRequestWriteClosesTheSocket(t *testing.T) {
	socketURL, handlerDone := framesUpstream(t)
	var mu sync.Mutex
	var failing *failingFrameConn
	dialThrough(t, socketURL, func(conn net.Conn) net.Conn {
		mu.Lock()
		defer mu.Unlock()
		failing = &failingFrameConn{Conn: conn}
		return failing
	})

	_, _, _, err := xunfeiMakeRequest(dto.GeneralOpenAIRequest{Model: "generalv3.5"}, "generalv3.5", socketURL, "app")
	if err == nil {
		t.Fatal("xunfeiMakeRequest() error = nil, want the refused request frame reported")
	}
	mu.Lock()
	if failing == nil || failing.frames.Load() < 1 {
		mu.Unlock()
		t.Fatalf("the request frame was never attempted on the wrapped connection")
	}
	mu.Unlock()

	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the upstream socket is still open after the request frame was refused")
	}
}
