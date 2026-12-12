package channel

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	common2 "github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// streamChatInfo is a request the OpenAI chat lane sends: the only lane whose
// in-stream errors all skip the retry loop.
func streamChatInfo() *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ApiType: appconstant.APITypeOpenAI},
		RelayMode:   relayconstant.RelayModeChatCompletions,
		IsStream:    true,
	}
}

func newRelayRequestForStorage(t *testing.T, c *gin.Context, url string, storage common2.BodyStorage) *http.Request {
	t.Helper()
	body := common2.NewReplayableBodyReader(storage)
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, url, body)
	require.NoError(t, err)
	ApplyUpstreamBodyMetadata(req, body)
	// DoApiRequest attaches the upstream trace to every attempt; the body-written
	// signal it records is what tells doRequest the body is safe to release.
	return attachUpstreamTrace(req)
}

func newStreamChatContext(t *testing.T, payload []byte) (*gin.Context, common2.BodyStorage) {
	t.Helper()
	c, storage := newChatContextWithStorage(t, payload)
	require.False(t, storage.IsDisk())
	return c, storage
}

func newChatContextWithStorage(t *testing.T, payload []byte) (*gin.Context, common2.BodyStorage) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
	storage, err := common2.GetBodyStorage(c)
	require.NoError(t, err)
	return c, storage
}

func newEventStreamServer(t *testing.T, expected []byte, received chan<- []byte) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, expected, body, "the upstream must receive the whole client payload")
		if received != nil {
			received <- body
		}
		// The body-written signal fires in the transport's write goroutine right
		// after the last chunk is written. The pause lets that callback land
		// before the response reaches doRequest, as it does against a real
		// upstream that takes longer to answer than to read.
		time.Sleep(5 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
}

func TestDoRequestReleasesClientBodyAfterStreamAccepted(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	received := make(chan []byte, 1)
	upstream := newEventStreamServer(t, payload, received)
	defer upstream.Close()

	c, storage := newStreamChatContext(t, payload)
	buffersDuring := common2.GetDiskCacheStats().ActiveMemoryBuffers
	require.EqualValues(t, len(payload), common2.GetRequestBodyBytes(c))

	info := streamChatInfo()
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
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

	c, storage := newStreamChatContext(t, payload)
	info := streamChatInfo()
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

	c, storage := newStreamChatContext(t, payload)
	info := streamChatInfo()
	info.IsStream = false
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
	upstream := newEventStreamServer(t, outboundPayload, received)
	defer upstream.Close()

	c, clientBody := newStreamChatContext(t, payload)

	outbound, err := common2.CreateBodyStorage(outboundPayload)
	require.NoError(t, err)
	defer outbound.Close()
	c.Set(common2.KeyBodyStorage, outbound)
	c.Set(common2.KeyRawBodyStorage, clientBody)

	info := streamChatInfo()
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
	upstream := newEventStreamServer(t, payload, nil)
	defer upstream.Close()

	c, storage := newStreamChatContext(t, payload)
	// The client asked for one JSON body; only the upstream answered as a stream.
	info := streamChatInfo()
	info.IsStream = false
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()

	info.IsStream = true
	kept, err := storage.Bytes()
	require.NoError(t, err, "an upstream-only stream does not release a client body that may be read again")
	assert.Equal(t, payload, kept)
}

// keepClientBodyAfterStream asserts that a 2xx stream from the given lane left
// the client's body readable, because an error raised while that body is read
// can still be retried.
func keepClientBodyAfterStream(t *testing.T, info *relaycommon.RelayInfo) {
	t.Helper()
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	upstream := newEventStreamServer(t, payload, nil)
	defer upstream.Close()

	c, storage := newStreamChatContext(t, payload)
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	kept, err := storage.Bytes()
	require.NoError(t, err, "a lane that can still retry keeps the client body")
	assert.Equal(t, payload, kept)
	anchored, exists := c.Get(common2.KeyRawBodyStorage)
	require.True(t, exists)
	assert.Equal(t, common2.BodyStorage(storage), anchored)
}

// A Claude channel turns an error envelope inside a 2xx stream into a 500 the
// retry policy matches, so the body has to survive the accepted stream.
func TestDoRequestKeepsClientBodyForClaudeChannelStream(t *testing.T) {
	keepClientBodyAfterStream(t, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ApiType: appconstant.APITypeAnthropic},
		RelayMode:   relayconstant.RelayModeChatCompletions,
		IsStream:    true,
	})
}

// Gemini's stream handlers raise ErrorCodeBadResponse with a 500 for a frame
// they cannot read, which the retry policy also matches.
func TestDoRequestKeepsClientBodyForGeminiChannelStream(t *testing.T) {
	keepClientBodyAfterStream(t, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ApiType: appconstant.APITypeGemini},
		RelayMode:   relayconstant.RelayModeChatCompletions,
		IsStream:    true,
	})
}

// The OpenAI adaptor serves the Responses lane too, and its converters raise
// ErrorCodeBadResponse with a 500 for a failed event.
func TestDoRequestKeepsClientBodyForResponsesStream(t *testing.T) {
	keepClientBodyAfterStream(t, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ApiType: appconstant.APITypeOpenAI},
		RelayMode:   relayconstant.RelayModeResponses,
		IsStream:    true,
	})
}

// fullDuplexUpstream answers 200 before it has read the request body, which a
// real upstream may do as soon as it sees the headers. Releasing the client body
// on the response alone would close the reader the transport is still copying
// from and truncate the request, so the full body must arrive and the client
// must still receive the terminal frame.
func fullDuplexUpstream(t *testing.T, bodySize int, beforeRead time.Duration) (*httptest.Server, <-chan error) {
	t.Helper()
	type result struct {
		read int64
		err  error
	}
	results := make(chan result, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, http.NewResponseController(w).EnableFullDuplex(), "the test upstream must read the body after answering")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		if beforeRead > 0 {
			time.Sleep(beforeRead)
		}
		n, err := io.Copy(io.Discard, r.Body)
		results <- result{read: n, err: err}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	server.Start()
	t.Cleanup(server.Close)
	done := make(chan error, 1)
	go func() {
		outcome := <-results
		if outcome.err != nil {
			done <- fmt.Errorf("upstream read %d of %d bytes: %w", outcome.read, bodySize, outcome.err)
			return
		}
		if outcome.read != int64(bodySize) {
			done <- fmt.Errorf("upstream read %d of %d bytes: %w", outcome.read, bodySize, io.ErrUnexpectedEOF)
			return
		}
		done <- nil
	}()
	return server, done
}

func largeStreamPayload(size int) []byte {
	prefix := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"`)
	suffix := []byte(`"}]}`)
	pad := size - len(prefix) - len(suffix)
	return append(append(append([]byte{}, prefix...), bytes.Repeat([]byte("a"), pad)...), suffix...)
}

func assertFullDuplexStreamSurvives(t *testing.T, c *gin.Context, storage common2.BodyStorage, url string, payload []byte, upstreamDone <-chan error) {
	t.Helper()
	info := streamChatInfo()
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, url, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		upstreamErr := <-upstreamDone
		require.NoError(t, fmt.Errorf("client read failed (%v); upstream result: %v", err, upstreamErr),
			"the client must receive the whole answer, not a closed connection")
	}
	require.Contains(t, string(body), "data: [DONE]")
	require.NoError(t, <-upstreamDone, "the upstream must receive the whole request body")
}

func TestDoRequestSendsWholeMemoryBodyWhenUpstreamAnswersFirst(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := largeStreamPayload(16 << 20)
	c, storage := newStreamChatContext(t, payload)
	require.False(t, storage.IsDisk())
	upstream, upstreamDone := fullDuplexUpstream(t, len(payload), 50*time.Millisecond)

	assertFullDuplexStreamSurvives(t, c, storage, upstream.URL, payload, upstreamDone)
}

func TestDoRequestSendsWholeDiskBodyWhenUpstreamAnswersFirst(t *testing.T) {
	previous := common2.GetDiskCacheConfig()
	t.Cleanup(func() { common2.SetDiskCacheConfig(previous) })
	common2.SetDiskCacheConfig(common2.DiskCacheConfig{Enabled: true, ThresholdMB: 1, MaxSizeMB: 64, Path: t.TempDir()})
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := largeStreamPayload(16 << 20)
	c, storage := newChatContextWithStorage(t, payload)
	require.True(t, storage.IsDisk())
	upstream, upstreamDone := fullDuplexUpstream(t, len(payload), 50*time.Millisecond)

	assertFullDuplexStreamSurvives(t, c, storage, upstream.URL, payload, upstreamDone)
}

// A 201 or 202 is a 2xx but not an accepted stream: the handler only treats 200
// as one. Such a status still runs the error path and can be mapped to a
// retryable code, so the client body has to survive for the replay.
func assertNonOK2xxKeepsBodyForRetry(t *testing.T, status int) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, payload, body)
		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"message":"envelope in a 2xx"}}`)
			return
		}
		time.Sleep(5 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	c, storage := newStreamChatContext(t, payload)
	info := streamChatInfo()
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, status, resp.StatusCode)

	// The real relay reads the error, applies the channel's status mapping and
	// asks the retry policy, in that order.
	apiErr := service.RelayErrorHandler(c.Request.Context(), resp, false)
	require.NotNil(t, apiErr)
	mapping := fmt.Sprintf(`{"%d":500}`, status)
	c.Set(string(appconstant.ContextKeyChannelStatusCodeMapping), mapping)
	service.ResetStatusCode(apiErr, mapping)
	decision := service.DecideRelayRetry(c, apiErr, 3)
	require.Equal(t, "retry", decision.Action, "the mapping makes the status retryable")

	retryStorage, err := common2.GetBodyStorage(c)
	require.NoError(t, err, "GetBodyStorage must still hand the retry its body")
	require.Equal(t, common2.BodyStorage(storage), retryStorage)
	kept, err := retryStorage.Bytes()
	require.NoError(t, err, "the body must not be closed by a non-200 2xx")
	assert.Equal(t, payload, kept)

	resp2, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, retryStorage), info)
	require.NoError(t, err)
	defer resp2.Body.Close()
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	require.EqualValues(t, 2, attempts.Load(), "the retry must reach the upstream with the whole body")

	_, err = storage.Bytes()
	require.ErrorIs(t, err, common2.ErrStorageClosed, "the accepted 200 retry releases the body")
}

func TestDoRequestKeepsClientBodyForCreatedStatus(t *testing.T) {
	assertNonOK2xxKeepsBodyForRetry(t, http.StatusCreated)
}

func TestDoRequestKeepsClientBodyForAcceptedStatus(t *testing.T) {
	assertNonOK2xxKeepsBodyForRetry(t, http.StatusAccepted)
}

// The completions lane shares the OpenAI chat stream handler, so it is in the
// release set too.
func TestDoRequestReleasesClientBodyForCompletionsStream(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","stream":true,"prompt":"hello"}`)
	received := make(chan []byte, 1)
	upstream := newEventStreamServer(t, payload, received)
	defer upstream.Close()

	c, storage := newStreamChatContext(t, payload)
	info := streamChatInfo()
	info.RelayMode = relayconstant.RelayModeCompletions
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, payload, <-received)

	_, err = storage.Bytes()
	require.ErrorIs(t, err, common2.ErrStorageClosed, "the completions lane cannot retry a committed stream")
}

// An accepted stream on a lane that can still raise a retryable in-stream error
// keeps the body; the retry that follows must still find it, or the loop would
// turn into a 400 instead of a second attempt.
func TestDoRequestReplaysClaudeStreamBodyOnRetry(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, payload, body)
		time.Sleep(5 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if attempts.Add(1) == 1 {
			// The stream ends with an error envelope the Claude handler turns
			// into a retryable 500.
			_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"overloaded\"}}\n\n")
			return
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	c, storage := newStreamChatContext(t, payload)
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ApiType: appconstant.APITypeAnthropic},
		RelayMode:   relayconstant.RelayModeChatCompletions,
		IsStream:    true,
	}
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	kept, err := storage.Bytes()
	require.NoError(t, err, "a lane that can still retry keeps the client body")
	assert.Equal(t, payload, kept)

	retryStorage, err := common2.GetBodyStorage(c)
	require.NoError(t, err)
	resp2, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, retryStorage), info)
	require.NoError(t, err)
	defer resp2.Body.Close()
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	require.EqualValues(t, 2, attempts.Load(), "the retry must reach the upstream instead of failing on a closed body")
}

// A write that failed never proves the body reached the upstream, so the trace
// must not turn a failed WroteRequest into the release signal.
func TestUpstreamTraceIgnoresFailedBodyWrite(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "http://example.com", strings.NewReader("body"))
	require.NoError(t, err)
	req = attachUpstreamTrace(req)
	trace, ok := req.Context().Value(upstreamTraceContextKey{}).(*upstreamTrace)
	require.True(t, ok)
	require.False(t, upstreamRequestBodyWritten(req))

	trace.markBodyWritten(io.ErrUnexpectedEOF)
	assert.False(t, upstreamRequestBodyWritten(req), "a failed write is not a completed body")

	trace.markBodyWritten(nil)
	assert.True(t, upstreamRequestBodyWritten(req))
}
