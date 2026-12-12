package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// relayRealtimeGateway serves the production Realtime path for the retry model.
// The gateway upgrades the client before it selects a channel or dials the
// upstream, so the handshake and the relay answer are two separate events. done
// closes once the relay handler returned, which lets a test finish the
// connection before the servers are torn down.
func relayRealtimeGateway(t *testing.T, upstreamURL string) (*httptest.Server, string, <-chan struct{}) {
	t.Helper()
	token := relayRetryFixture(t, upstreamURL, 2)
	// A rejected upstream handshake must not disable the channel behind the
	// test's back while the fixture is being torn down.
	common.AutomaticDisableChannelEnabled = false

	done := make(chan struct{})
	engine := gin.New()
	engine.GET("/v1/realtime", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		defer close(done)
		Relay(c, types.RelayFormatOpenAIRealtime)
	})
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)
	return gateway, token.Key, done
}

// The client handshake is answered before the upstream is dialed. A rejected
// upstream dial is retried even though the gateway writer already settled the
// HTTP status, because the upgrade carried no relay answer: the client reads
// the frame of the attempt that succeeded, below the handshake, and not an
// error document of the first attempt.
func TestRelayRealtimeRetriesAfterTheUpstreamRejectsTheHandshake(t *testing.T) {
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "handshake rejected", http.StatusInternalServerError)
			return
		}
		ws, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer ws.Close()
		_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.created","session":{}}`))
		// Keep the connection until the relay closes it, so the client reads the
		// frame of a connection that is still open.
		_, _, _ = ws.ReadMessage()
	}))
	t.Cleanup(upstream.Close)
	gateway, tokenKey, done := relayRealtimeGateway(t, upstream.URL)

	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/realtime?model="+relayRetryModel,
		http.Header{"Authorization": []string{"Bearer sk-" + tokenKey}})
	require.NoError(t, err, "the gateway must answer the handshake before it reaches the upstream")
	defer func() {
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the relay handler did not return after the client closed")
		}
	}()

	require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, message, err := client.ReadMessage()
	require.NoError(t, err, "the retry must deliver the answer of the attempt that upgraded")
	assert.JSONEq(t, `{"type":"session.created","session":{}}`, string(message))
	assert.Equal(t, int32(2), attempts.Load(), "the rejected dial is retried after the handshake")
}
