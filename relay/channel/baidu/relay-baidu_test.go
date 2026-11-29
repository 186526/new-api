package baidu

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tokenEndpoint serves one OAuth answer and counts how many times it was
// reached, so a test can tell a cache hit from a fresh exchange.
func tokenEndpoint(t *testing.T, expiresIn int, reaches *atomic.Int32) {
	t.Helper()
	// The adaptor shares the process-wide outbound client, which main.go
	// initialises at startup.
	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reaches.Add(1)
		_, _ = w.Write([]byte(`{"access_token":"token-` + strconv.Itoa(int(reaches.Load())) + `","expires_in":` + strconv.Itoa(expiresIn) + `}`))
	}))
	t.Cleanup(server.Close)
	previous := baiduTokenEndpoint
	baiduTokenEndpoint = server.URL
	t.Cleanup(func() { baiduTokenEndpoint = previous })
}

func resetBaiduTokenStore(t *testing.T) {
	t.Helper()
	baiduTokenStore.Range(func(key, _ any) bool {
		baiduTokenStore.Delete(key)
		return true
	})
}

// A token cached by one request has to serve the next one: the cache is the
// only thing keeping a busy channel off Baidu's OAuth endpoint.
func TestGetBaiduAccessTokenReusesTheCachedToken(t *testing.T) {
	resetBaiduTokenStore(t)
	var reaches atomic.Int32
	tokenEndpoint(t, 30*24*3600, &reaches)

	const key = "client-id|client-secret"
	first, err := getBaiduAccessToken(key)
	require.NoError(t, err)
	second, err := getBaiduAccessToken(key)
	require.NoError(t, err)

	assert.Equal(t, first, second)
	assert.EqualValues(t, 1, reaches.Load(), "the second call must read the cache")
}

// An expired token cannot be sent: Baidu answers it with an auth error, and the
// old code handed the stale value back while refreshing in the background.
func TestGetBaiduAccessTokenReplacesAnExpiredToken(t *testing.T) {
	resetBaiduTokenStore(t)
	var reaches atomic.Int32
	tokenEndpoint(t, 30*24*3600, &reaches)
	baiduTokenStore.Store("client-id|client-secret", BaiduAccessToken{
		AccessToken: "stale",
		ExpiresAt:   time.Now().Add(-time.Minute),
	})

	token, err := getBaiduAccessToken("client-id|client-secret")
	require.NoError(t, err)

	assert.NotEqual(t, "stale", token)
	assert.EqualValues(t, 1, reaches.Load())
}

// The chat endpoint authenticates with the ?access_token= query value. The
// channel key is the client-id|client-secret pair used to mint that token, so
// it must never be sent upstream as a bearer credential.
func TestSetupRequestHeaderDoesNotSendTheClientSecret(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	header := http.Header{}
	err := (&Adaptor{}).SetupRequestHeader(c, &header, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "client-id|client-secret"},
	})
	require.NoError(t, err)

	assert.Empty(t, header.Get("Authorization"))
	assert.NotContains(t, header.Get("Authorization"), "client-secret")
}
