package channel

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	common2 "github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newRelayRequestForStorage(t *testing.T, c *gin.Context, url string, storage common2.BodyStorage) *http.Request {
	t.Helper()
	body := common2.NewReplayableBodyReader(storage)
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, url, body)
	require.NoError(t, err)
	ApplyUpstreamBodyMetadata(req, body)
	return req
}

func TestDoRequestReleasesClientBodyAfterStreamAccepted(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	received := make(chan []byte, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		received <- body
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))

	storage, err := common2.GetBodyStorage(c)
	require.NoError(t, err)
	require.False(t, storage.IsDisk())
	buffersDuring := common2.GetDiskCacheStats().ActiveMemoryBuffers
	require.EqualValues(t, len(payload), common2.GetRequestBodyBytes(c))

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, IsStream: true}
	req := newRelayRequestForStorage(t, c, upstream.URL, storage)

	resp, err := doRequest(c, req, info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, payload, <-received, "the upstream must receive the whole client payload")

	_, err = storage.Bytes()
	require.ErrorIs(t, err, common2.ErrStorageClosed, "the client body is no longer needed once the stream is accepted")
	assert.Equal(t, buffersDuring-1, common2.GetDiskCacheStats().ActiveMemoryBuffers)
	assert.EqualValues(t, len(payload), common2.GetRequestBodyBytes(c), "request-size reporting must not change")
}

func TestDoRequestKeepsClientBodyWhenAttemptMayRetry(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, payload, body)
		attempt := attempts.Add(1)
		if attempt == 1 {
			// A rejected attempt is retryable, so the body must stay readable.
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"try later"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, IsStream: true}

	storage, err := common2.GetBodyStorage(c)
	require.NoError(t, err)
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	_ = resp.Body.Close()

	kept, err := storage.Bytes()
	require.NoError(t, err, "a rejected stream attempt keeps its body for the retry")
	assert.Equal(t, payload, kept)

	// The relay retries by re-reading the stored body, exactly as
	// GetBodyStorage does.
	retryStorage, err := common2.GetBodyStorage(c)
	require.NoError(t, err)
	require.Equal(t, common2.BodyStorage(storage), retryStorage)

	resp, err = doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, retryStorage), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.EqualValues(t, 2, attempts.Load())

	_, err = storage.Bytes()
	require.ErrorIs(t, err, common2.ErrStorageClosed, "the accepted retry releases the body")
}

func TestDoRequestKeepsClientBodyOnNonStreamSuccess(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"hi"}}]}`)
	}))
	defer upstream.Close()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))

	storage, err := common2.GetBodyStorage(c)
	require.NoError(t, err)

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, IsStream: false}
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	kept, err := storage.Bytes()
	require.NoError(t, err, "a non-stream attempt keeps its body")
	assert.Equal(t, payload, kept)
}

// A preprocessing pass replaces KeyBodyStorage with the body the upstream will
// receive and keeps the client's body only for the request's lifetime. Accepting
// the stream must release the client body and leave the installed one readable,
// because the pass still owns it.
func TestDoRequestKeepsInstalledOutboundBodyAfterStreamAccepted(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	outboundPayload := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"rewritten"}]}`)
	received := make(chan []byte, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		received <- body
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))

	clientBody, err := common2.GetBodyStorage(c)
	require.NoError(t, err)

	outbound, err := common2.CreateBodyStorage(outboundPayload)
	require.NoError(t, err)
	defer outbound.Close()
	c.Set(common2.KeyBodyStorage, outbound)
	c.Set(common2.KeyRawBodyStorage, clientBody)

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, IsStream: true}
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, outbound), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, outboundPayload, <-received)

	_, err = clientBody.Bytes()
	require.ErrorIs(t, err, common2.ErrStorageClosed, "the client body is released")
	kept, err := outbound.Bytes()
	require.NoError(t, err, "the installed outbound body belongs to the preprocessing pass")
	assert.Equal(t, outboundPayload, kept)
	current, exists := c.Get(common2.KeyBodyStorage)
	require.True(t, exists)
	assert.Equal(t, common2.BodyStorage(outbound), current)
}

// The stream flag may be raised from the answer's media type after the send, so
// the release decision must use the flag the request was sent with.
func TestDoRequestKeepsClientBodyWhenOnlyUpstreamStreams(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))

	storage, err := common2.GetBodyStorage(c)
	require.NoError(t, err)

	// The client asked for one JSON body; only the upstream answered as a stream.
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, IsStream: false}
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()

	info.IsStream = true
	kept, err := storage.Bytes()
	require.NoError(t, err, "an upstream-only stream does not release a client body that may be read again")
	assert.Equal(t, payload, kept)
}
