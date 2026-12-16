package channel

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	common2 "github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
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
	// signal it records is what tells doRequest the write ended and the original
	// reader is no longer needed.
	return attachUpstreamTrace(req)
}

func newStreamChatContext(t *testing.T, payload []byte) (*gin.Context, common2.BodyStorage) {
	t.Helper()
	c, storage := newChatContextWithStorage(t, payload)
	require.False(t, storage.IsDisk())
	return c, storage
}

// newChatContextWithStorage builds the context an attempt runs on and owns the
// body it stores: the production BodyCleanup middleware closes it at the end of
// the request, and a test without that middleware has to close it itself or it
// leaks a buffer and its accounting.
func newChatContextWithStorage(t *testing.T, payload []byte) (*gin.Context, common2.BodyStorage) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload)).WithContext(ctx)
	storage, err := common2.GetBodyStorage(c)
	require.NoError(t, err)
	t.Cleanup(func() {
		// A heartbeat started for this attempt owns a goroutine that writes
		// through this writer, so it has to stop before the recorder goes away.
		stopKeepalive(c)
		_ = storage.Close()
	})
	return c, storage
}

// startHeartbeat turns the stream heartbeat on for one test. With it on, the
// keepalive commits the response before doRequest decides whether to release
// the body; with it off (the default) nothing is written and the body stays.
func startHeartbeat(t *testing.T) {
	t.Helper()
	settings := operation_setting.GetGeneralSetting()
	previous := settings.PingIntervalEnabled
	settings.PingIntervalEnabled = true
	t.Cleanup(func() { settings.PingIntervalEnabled = previous })
}

func stopKeepalive(c *gin.Context) {
	if stopper, ok := c.Writer.(interface{ StopKeepalive() }); ok {
		stopper.StopKeepalive()
	}
}

// expectStorageCountsReturnToBaseline asserts that every body this test opened
// is closed again. It must run before the test opens one: cleanups run in
// reverse order, so the storages close first and the check sees the final
// counts. Closing a body must also give its memory and disk space back, not
// only unlink the file.
func expectStorageCountsReturnToBaseline(t *testing.T) {
	t.Helper()
	baseline := common2.GetDiskCacheStats()
	t.Cleanup(func() {
		after := common2.GetDiskCacheStats()
		assert.Equal(t, baseline.ActiveMemoryBuffers, after.ActiveMemoryBuffers, "every memory body is closed")
		assert.Equal(t, baseline.ActiveDiskFiles, after.ActiveDiskFiles, "every disk body is closed")
		assert.EqualValues(t, baseline.CurrentMemoryUsageBytes, after.CurrentMemoryUsageBytes, "memory accounting is released")
		assert.EqualValues(t, baseline.CurrentDiskUsageBytes, after.CurrentDiskUsageBytes, "disk accounting is released")
	})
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

// With the heartbeat off, StartRelayStreamKeepAlive sets the headers but writes
// no byte, so the response is still uncommitted when doRequest runs its release
// check. An error frame can still follow and be retried, so the body must stay.
func TestDoRequestKeepsClientBodyAfterStreamAcceptedWithoutHeartbeat(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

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

	kept, err := storage.Bytes()
	require.NoError(t, err, "an uncommitted stream keeps the body for a retryable in-stream error")
	assert.Equal(t, payload, kept)
	assert.Equal(t, buffersDuring, common2.GetDiskCacheStats().ActiveMemoryBuffers, "the body stays accounted for")
	assert.EqualValues(t, len(payload), common2.GetRequestBodyBytes(c), "request-size reporting must not change")
}

// With the heartbeat on, the first heartbeat commits and flushes the response
// before doRequest runs its release check. The client already reads the answer,
// so a retry can no longer follow and the body is released.
func TestDoRequestReleasesClientBodyAfterHeartbeatCommits(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	startHeartbeat(t)
	expectStorageCountsReturnToBaseline(t)

	payload := []byte(`{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	received := make(chan []byte, 1)
	upstream := newEventStreamServer(t, payload, received)
	defer upstream.Close()

	c, storage := newStreamChatContext(t, payload)
	require.EqualValues(t, len(payload), common2.GetRequestBodyBytes(c))

	info := streamChatInfo()
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, payload, <-received)

	_, err = storage.Bytes()
	require.ErrorIs(t, err, common2.ErrStorageClosed, "a committed stream no longer needs the client body")
	assert.EqualValues(t, len(payload), common2.GetRequestBodyBytes(c), "request-size reporting must not change")
}

// The disk-backed body is released the same way, and its file and accounting go
// with it.
func TestDoRequestReleasesDiskClientBodyAfterHeartbeatCommits(t *testing.T) {
	previous := common2.GetDiskCacheConfig()
	t.Cleanup(func() { common2.SetDiskCacheConfig(previous) })
	common2.SetDiskCacheConfig(common2.DiskCacheConfig{Enabled: true, ThresholdMB: 1, MaxSizeMB: 64, Path: t.TempDir()})
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	startHeartbeat(t)
	expectStorageCountsReturnToBaseline(t)

	payload := largeStreamPayload(2 << 20)
	received := make(chan []byte, 1)
	upstream := newEventStreamServer(t, payload, received)
	defer upstream.Close()

	c, storage := newChatContextWithStorage(t, payload)
	require.True(t, storage.IsDisk())
	require.EqualValues(t, len(payload), common2.GetRequestBodyBytes(c))

	info := streamChatInfo()
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, upstream.URL, storage), info)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, payload, <-received)

	_, err = storage.Bytes()
	require.ErrorIs(t, err, common2.ErrStorageClosed, "a committed stream no longer needs the client body")
	assert.EqualValues(t, len(payload), common2.GetRequestBodyBytes(c), "request-size reporting must not change")
}

func TestDoRequestKeepsClientBodyWhenAttemptMayRetry(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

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

	kept, err = storage.Bytes()
	require.NoError(t, err, "an uncommitted accepted stream keeps the body for the next retry decision")
	assert.Equal(t, payload, kept)
}

func TestDoRequestKeepsClientBodyOnNonStreamSuccess(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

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
// the stream without committing it keeps both; a committed stream releases the
// client body and leaves the installed one readable, because the pass still
// owns it.
func TestDoRequestKeepsInstalledOutboundBodyAfterStreamAccepted(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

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

	keptClient, err := clientBody.Bytes()
	require.NoError(t, err, "an uncommitted stream keeps the client body")
	assert.Equal(t, payload, keptClient)
	kept, err := outbound.Bytes()
	require.NoError(t, err, "the installed outbound body belongs to the preprocessing pass")
	assert.Equal(t, outboundPayload, kept)
	current, exists := c.Get(common2.KeyBodyStorage)
	require.True(t, exists)
	assert.Equal(t, common2.BodyStorage(outbound), current)
}

// A committed stream releases only the client's own body; the body a
// preprocessing pass installed stays with that pass.
func TestDoRequestReleasesInstalledOutboundBodyAfterHeartbeatCommits(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	startHeartbeat(t)
	expectStorageCountsReturnToBaseline(t)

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
	expectStorageCountsReturnToBaseline(t)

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
	expectStorageCountsReturnToBaseline(t)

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

	// The response arrived before the write ended, so this attempt never saw the
	// committed-plus-written state the release requires; the body must remain
	// readable for whatever the handler decides next.
	kept, err := storage.Bytes()
	require.NoError(t, err, "a body the transport may still read must stay open")
	assert.Equal(t, payload, kept)
}

func TestDoRequestSendsWholeMemoryBodyWhenUpstreamAnswersFirst(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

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
	expectStorageCountsReturnToBaseline(t)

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
	expectStorageCountsReturnToBaseline(t)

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

	kept, err = storage.Bytes()
	require.NoError(t, err, "the accepted retry keeps the body until its response is committed")
	assert.Equal(t, payload, kept)
}

func TestDoRequestKeepsClientBodyForCreatedStatus(t *testing.T) {
	assertNonOK2xxKeepsBodyForRetry(t, http.StatusCreated)
}

func TestDoRequestKeepsClientBodyForAcceptedStatus(t *testing.T) {
	assertNonOK2xxKeepsBodyForRetry(t, http.StatusAccepted)
}

// The completions lane shares the OpenAI chat stream handler, so it is in the
// release set too. Without a heartbeat the response stays uncommitted, so the
// body is kept.
func TestDoRequestKeepsClientBodyForCompletionsStream(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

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

	kept, err := storage.Bytes()
	require.NoError(t, err, "an uncommitted stream keeps the body")
	assert.Equal(t, payload, kept)
}

// An accepted stream on a lane that can still raise a retryable in-stream error
// keeps the body; the retry that follows must still find it, or the loop would
// turn into a 400 instead of a second attempt.
func TestDoRequestReplaysClaudeStreamBodyOnRetry(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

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

// A failed write never finished reading the reader, so the trace must not turn a
// failed WroteRequest into the release signal.
func TestUpstreamTraceIgnoresFailedBodyWrite(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "http://example.com", strings.NewReader("body"))
	require.NoError(t, err)
	req = attachUpstreamTrace(req)
	trace, ok := req.Context().Value(upstreamTraceContextKey{}).(*upstreamTrace)
	require.True(t, ok)
	require.False(t, upstreamRequestBodyWritten(req))

	trace.markBodyWritten(io.ErrUnexpectedEOF)
	assert.False(t, upstreamRequestBodyWritten(req), "a failed write is not a completed write")

	trace.markBodyWritten(nil)
	assert.True(t, upstreamRequestBodyWritten(req))
}

// releaseBillingRequestBody is the second half of the release: it drops the
// tiered_expr snapshot's alias of the payload, but only when the frozen
// expression never reads it. Settlement re-runs the expression, so a body
// cleared on an expression that calls param() would silently move the charge to
// another tier.
func TestReleaseBillingRequestBodyDropsOnlyUnreadPayload(t *testing.T) {
	t.Run("expression without a request probe drops the body", func(t *testing.T) {
		expr := `len <= 100000 ? tier("small", p * 1 + c * 2) : tier("large", p * 2 + c * 4)`
		info := &relaycommon.RelayInfo{
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{
				BillingMode:   "tiered_expr",
				ExprString:    expr,
				ExprHash:      billingexpr.ExprHashString(expr),
				EstimatedTier: "small",
			},
			BillingRequestInput: &billingexpr.RequestInput{Body: []byte(`{"service_tier":"fast"}`)},
		}

		releaseBillingRequestBody(info)

		assert.Nil(t, info.BillingRequestInput.Body, "an unread payload is released with the storage")
	})

	t.Run("enumerable probes are required before the body goes", func(t *testing.T) {
		payload := []byte(`{"service_tier":"fast"}`)
		cases := map[string]*billingexpr.BillingSnapshot{
			"expression missing from the cache and unparsable": {
				BillingMode: "tiered_expr",
				ExprString:  `p +`,
				ExprHash:    "not-a-hash-of-this-expression",
			},
			"empty expression": {
				BillingMode: "tiered_expr",
				ExprString:  "",
				ExprHash:    billingexpr.ExprHashString(""),
			},
		}
		for name, snapshot := range cases {
			t.Run(name, func(t *testing.T) {
				info := &relaycommon.RelayInfo{
					TieredBillingSnapshot: snapshot,
					BillingRequestInput:   &billingexpr.RequestInput{Body: payload},
				}

				releaseBillingRequestBody(info)

				assert.Equal(t, payload, info.BillingRequestInput.Body,
					"a nil used-var set means the probes could not be enumerated, so the body must stay readable")
			})
		}
	})

	t.Run("expression reading param keeps the body for settlement", func(t *testing.T) {
		expr := `(param("service_tier") == "fast" ? 2 : 1) * p`
		info := &relaycommon.RelayInfo{
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{
				BillingMode:   "tiered_expr",
				ExprString:    expr,
				ExprHash:      billingexpr.ExprHashString(expr),
				EstimatedTier: "normal",
			},
			BillingRequestInput: &billingexpr.RequestInput{Body: []byte(`{"service_tier":"fast"}`)},
		}

		releaseBillingRequestBody(info)

		assert.Equal(t, []byte(`{"service_tier":"fast"}`), info.BillingRequestInput.Body,
			"settlement re-runs param(), so the body must stay readable")
	})

	t.Run("no tiered snapshot leaves the input alone", func(t *testing.T) {
		info := &relaycommon.RelayInfo{BillingRequestInput: &billingexpr.RequestInput{Body: []byte(`{"a":1}`)}}

		releaseBillingRequestBody(info)

		assert.Equal(t, []byte(`{"a":1}`), info.BillingRequestInput.Body)
	})
}

// A retried attempt must read the stored body from a reader of its own. The
// transport copies req.Body from its own goroutine, and an upstream that
// answers before it drained the body leaves that goroutine reading while the
// relay starts the next attempt. With one shared cursor the two readers split
// the bytes between them, so the retry declares the full ContentLength and then
// sends a prefix: net/http fails it with "ContentLength=N with Body length M".
func TestDoRequestRetryReplaysWholeBodyFromItsOwnReader(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

	type upstreamRead struct {
		n   int64
		err error
	}
	read := make(chan upstreamRead, 1)
	payload := largeStreamPayload(8 << 20)
	var attempts atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			// A rate limiter in front of the application: it refuses on the
			// headers without reading, so the relay's write goroutine is still
			// copying the body when the retry starts against the same storage.
			require.NoError(t, http.NewResponseController(w).EnableFullDuplex())
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"try later"}}`)
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
			_, _ = io.Copy(io.Discard, r.Body)
			return
		}
		n, err := io.Copy(io.Discard, r.Body)
		read <- upstreamRead{n: n, err: err}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	server.Start()
	defer server.Close()

	c, storage := newStreamChatContext(t, payload)
	info := streamChatInfo()
	resp, err := doRequest(c, newRelayRequestForStorage(t, c, server.URL, storage), info)
	require.NoError(t, err)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	_ = resp.Body.Close()

	// The relay retries by re-reading the stored body, exactly as
	// GetBodyStorage does.
	retryStorage, err := common2.GetBodyStorage(c)
	require.NoError(t, err)
	resp, err = doRequest(c, newRelayRequestForStorage(t, c, server.URL, retryStorage), info)
	require.NoError(t, err, "the retry must reach the upstream with the whole body")
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	sent := <-read
	require.NoError(t, sent.err, "the upstream must read the whole retried body")
	assert.EqualValues(t, len(payload), sent.n, "the retry must send every byte it declared")
}

// The transport closes req.Body once the request is sent, and net/http calls
// that Close from its own goroutine. The body it is handed must therefore be a
// reader whose Close releases nothing but that reader: closing it must neither
// close the storage a retry still needs nor truncate an attempt whose write is
// still in flight.
func TestApplyUpstreamBodyMetadataHandsTheTransportItsOwnReader(t *testing.T) {
	payload := []byte(`{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`)
	storage, err := common2.CreateBodyStorage(payload)
	require.NoError(t, err)
	defer storage.Close()

	body := common2.NewReplayableBodyReader(storage)
	req, err := http.NewRequest(http.MethodPost, "http://example.com/v1/chat/completions", body)
	require.NoError(t, err)
	ApplyUpstreamBodyMetadata(req, body)

	sent, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, payload, sent)
	require.NoError(t, req.Body.Close(), "the transport closes the body it was handed")

	kept, err := storage.Bytes()
	require.NoError(t, err, "closing the transport's reader must not close the storage")
	assert.Equal(t, payload, kept)

	// The reader the transport consumed is not the one the next attempt reads:
	// the shared reader still holds its own cursor over the payload.
	replayed, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.Equal(t, payload, replayed, "the shared reader is untouched by the attempt")
}

// headerFailingAdaptor is the shape of the adaptors whose SetupRequestHeader
// rejects a channel key (a malformed key JSON, a missing token, an unsupported
// endpoint): the request is built and its body installed, then the attempt ends
// before it is ever sent.
type headerFailingAdaptor struct {
	Adaptor
	// BaseURL is where the attempt would have been sent; the tests point it at a
	// closed port so a path that does reach the network fails loudly.
	BaseURL string
	// setupErr is what SetupRequestHeader returns. A nil value lets the header
	// step succeed, so the attempt reaches the client construction.
	setupErr error
}

func (a *headerFailingAdaptor) GetRequestURL(*relaycommon.RelayInfo) (string, error) {
	return a.BaseURL + "/v1/chat/completions", nil
}

func (a *headerFailingAdaptor) SetupRequestHeader(*gin.Context, *http.Header, *relaycommon.RelayInfo) error {
	return a.setupErr
}

// countOpenDescriptors reads the process descriptor table. linux exposes it
// per process; a port that does not is skipped by the caller.
func countOpenDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	require.NoError(t, err)
	return len(entries)
}

// The reader ApplyUpstreamBodyMetadata installs is a separate descriptor for a
// disk body, and only the transport closes it. An attempt that ends between the
// install and the send therefore has to close it itself: the storage already
// released its ledger claim on the bytes, so an unclosed descriptor keeps an
// unlinked cache file alive with nothing accounting for it. The finalizer on
// os.File would eventually collect it, which is why the check below disables
// the collector for its duration rather than collecting and hoping.
func TestRequestBuildersCloseBodyWhenHeaderSetupFails(t *testing.T) {
	for _, builder := range []struct {
		name string
		send func(*headerFailingAdaptor, *gin.Context, common2.BodyStorage) (*http.Response, error)
	}{
		{
			name: "api",
			send: func(a *headerFailingAdaptor, c *gin.Context, storage common2.BodyStorage) (*http.Response, error) {
				return DoApiRequest(a, c, streamChatInfo(), common2.NewReplayableBodyReader(storage))
			},
		},
		{
			name: "form",
			send: func(a *headerFailingAdaptor, c *gin.Context, storage common2.BodyStorage) (*http.Response, error) {
				return DoFormRequest(a, c, streamChatInfo(), common2.NewReplayableBodyReader(storage))
			},
		},
	} {
		t.Run(builder.name, func(t *testing.T) {
			assertHeaderFailureClosesBody(t, builder.send)
		})
	}
}

func assertHeaderFailureClosesBody(t *testing.T, send func(*headerFailingAdaptor, *gin.Context, common2.BodyStorage) (*http.Response, error)) {
	t.Helper()
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("/proc/self/fd is not available on this platform")
	}
	previousConfig := common2.GetDiskCacheConfig()
	t.Cleanup(func() { common2.SetDiskCacheConfig(previousConfig) })
	common2.SetDiskCacheConfig(common2.DiskCacheConfig{Enabled: true, ThresholdMB: 1, MaxSizeMB: 64, Path: t.TempDir()})
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

	payload := largeStreamPayload(4 << 20)
	c, storage := newChatContextWithStorage(t, payload)
	require.True(t, storage.IsDisk(), "the regression only exists for a disk-backed body")

	previousGC := debug.SetGCPercent(-1)
	t.Cleanup(func() { debug.SetGCPercent(previousGC) })

	adaptor := &headerFailingAdaptor{BaseURL: "http://127.0.0.1:1", setupErr: fmt.Errorf("channel key rejected")}
	const iterations = 20
	// The first attempt opens whatever the process needs and leaves it open, so
	// the baseline is taken after one warm-up rather than before it.
	_, err := send(adaptor, c, storage)
	require.Error(t, err)
	baseline := countOpenDescriptors(t)

	for i := range iterations {
		_, err := send(adaptor, c, storage)
		require.Error(t, err, "attempt %d must fail at header setup", i+1)
	}

	assert.Equal(t, baseline, countOpenDescriptors(t),
		"an attempt that never reached the transport must not leave its body open")
}

// The second gate is inside doRequest: the adaptor returned no error, the body
// was handed over, and the send still never happened because the channel's
// proxy URL is invalid. net/http's contract does not cover this return, so
// doRequest has to close the body itself.
func TestDoApiRequestClosesBodyWhenProxyClientFails(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("/proc/self/fd is not available on this platform")
	}
	previousConfig := common2.GetDiskCacheConfig()
	t.Cleanup(func() { common2.SetDiskCacheConfig(previousConfig) })
	common2.SetDiskCacheConfig(common2.DiskCacheConfig{Enabled: true, ThresholdMB: 1, MaxSizeMB: 64, Path: t.TempDir()})
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	expectStorageCountsReturnToBaseline(t)

	payload := largeStreamPayload(4 << 20)
	c, storage := newChatContextWithStorage(t, payload)
	require.True(t, storage.IsDisk(), "the regression only exists for a disk-backed body")

	previousGC := debug.SetGCPercent(-1)
	t.Cleanup(func() { debug.SetGCPercent(previousGC) })

	adaptor := &headerFailingAdaptor{BaseURL: "http://127.0.0.1:1"}
	info := streamChatInfo()
	info.ChannelSetting.Proxy = "ftp://proxy.invalid:21"

	const iterations = 20
	_, err := DoApiRequest(adaptor, c, info, common2.NewReplayableBodyReader(storage))
	require.Error(t, err)
	baseline := countOpenDescriptors(t)

	for i := range iterations {
		_, err := DoApiRequest(adaptor, c, info, common2.NewReplayableBodyReader(storage))
		require.Error(t, err, "attempt %d must fail while building the client", i+1)
	}

	assert.Equal(t, baseline, countOpenDescriptors(t),
		"an attempt whose client failed to build must not leave its body open")
}
