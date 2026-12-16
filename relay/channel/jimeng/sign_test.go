package jimeng

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"runtime/debug"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const jimengTestKey = "test-access-key|test-secret-key"

func enableDiskCache(t *testing.T) {
	t.Helper()
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	common.SetDiskCacheConfig(common.DiskCacheConfig{
		Enabled:     true,
		ThresholdMB: 1,
		MaxSizeMB:   256,
		Path:        t.TempDir(),
	})
}

// newDiskBody stores payload on the disk cache and returns the outbound body
// the handlers install on the request. A payload past the threshold is what the
// image lane sends once the request carries an inlined picture.
func newDiskBody(t *testing.T, payload []byte) common.ReplayableBody {
	t.Helper()
	storage, err := common.CreateBodyStorage(payload)
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	require.True(t, storage.IsDisk(), "the case only exists for a disk-backed body")
	return common.NewReplayableBodyReader(storage)
}

func newJimengContext(t *testing.T, ctx context.Context) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil).WithContext(ctx)
	return c
}

func newJimengInfo(baseURL string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ApiKey:         jimengTestKey,
		ChannelBaseUrl: baseURL,
	}}
}

func payloadHash(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// Sign hashes the bytes the request will send. It used to do that by reading
// req.Body into a buffer and replacing it, which defeats the disk spill: a
// 30 MiB image body lived on disk and then again, whole, on the heap. The
// replay metadata installed before Sign offers a cursor of its own, so the
// installed reader is neither read nor replaced.
func TestSignHashesPayloadWithoutConsumingTheInstalledBody(t *testing.T) {
	enableDiskCache(t)
	payload := bytes.Repeat([]byte("j"), 2<<20)

	body := newDiskBody(t, payload)
	c := newJimengContext(t, context.Background())
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, "https://example.com/?Action=CVProcess&Version=2022-08-31", body)
	require.NoError(t, err)
	channel.ApplyUpstreamBodyMetadata(req, body)
	require.NotNil(t, req.GetBody, "a replayable body must come with a replay source")
	installed := req.Body

	before := common.GetDiskCacheStats()
	require.NoError(t, Sign(c, req, jimengTestKey))

	assert.True(t, req.Body == installed, "the installed reader must stay the one the transport closes")
	assert.Equal(t, int64(len(payload)), req.ContentLength)
	assert.Equal(t, payloadHash(payload), req.Header.Get("X-Content-Sha256"),
		"the signature must cover the body's sha256")

	// The reader is untouched at its start, so the transport sends the whole body.
	sent, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, payload, sent)

	after := common.GetDiskCacheStats()
	assert.Equal(t, before.ActiveMemoryBuffers, after.ActiveMemoryBuffers,
		"signing a disk body must not copy it into memory")
	assert.Equal(t, before.CurrentMemoryUsageBytes, after.CurrentMemoryUsageBytes)
}

// A body with no replay source is all Sign can read itself. It rewinds the
// body so the request still carries it, and closes the reader it read when the
// read fails: only the transport closes an installed reader, and this request
// may never reach it.
func TestSignRewindsUnreplayableBodyAndClosesItWhenTheReadFails(t *testing.T) {
	payload := []byte(`{"req_key":"jimeng_high_aes_general_v21_L","prompt":"hi"}`)
	c := newJimengContext(t, context.Background())

	t.Run("rewinds", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodPost, "https://example.com/", io.NopCloser(bytes.NewReader(payload)))
		require.NoError(t, err)
		require.Nil(t, req.GetBody)

		require.NoError(t, Sign(c, req, jimengTestKey))
		assert.Equal(t, payloadHash(payload), req.Header.Get("X-Content-Sha256"))
		sent, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		assert.Equal(t, payload, sent, "the request must still carry the whole body")
	})

	t.Run("closes on a failed read", func(t *testing.T) {
		reader := &failingReader{}
		req, err := http.NewRequest(http.MethodPost, "https://example.com/", reader)
		require.NoError(t, err)

		err = Sign(c, req, jimengTestKey)
		require.Error(t, err)
		assert.True(t, reader.isClosed(), "the body this call read must be closed when the read fails")
	})
}

type failingReader struct {
	mu     sync.Mutex
	closed bool
}

func (r *failingReader) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

func (r *failingReader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	return nil
}

func (r *failingReader) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// Sign used to read the installed reader itself, so a failed read returned
// before closing it: that reader is a separate descriptor over an unlinked
// cache file, only the transport closes it, and this attempt never reached the
// transport. The finalizer would collect it eventually, so the collector is off
// for the duration and the descriptor table is the only evidence. The disk body
// is real; the read failure is injected at the reader boundary, which is where
// an I/O error on the cache file would surface.
func TestDoRequestClosesSpilledBodyWhenSigningFails(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("/proc/self/fd is not available on this platform")
	}
	enableDiskCache(t)
	payload := bytes.Repeat([]byte("j"), 4<<20)
	body := newFaultyDiskBody(t, payload, 1<<20)
	c := newJimengContext(t, context.Background())
	info := newJimengInfo("http://127.0.0.1:1")

	previousGC := debug.SetGCPercent(-1)
	t.Cleanup(func() { debug.SetGCPercent(previousGC) })

	adaptor := &Adaptor{}
	// The first attempt opens whatever the process needs and leaves it open, so
	// the baseline is taken after one warm-up rather than before it.
	_, err := adaptor.DoRequest(c, info, body)
	require.Error(t, err)
	baseline := countOpenDescriptors(t)

	const iterations = 20
	for i := range iterations {
		_, err := adaptor.DoRequest(c, info, body)
		require.Error(t, err, "attempt %d must fail while signing", i+1)
	}
	assert.Equal(t, baseline, countOpenDescriptors(t),
		"an attempt that never reached the transport must not leave its body open")
}

// faultyDiskBody stores the payload on the disk cache, so every reader it hands
// out is a real descriptor over that file, and fails a read past failAfter. The
// failure is what a cache-file I/O error looks like to the code that reads it.
type faultyDiskBody struct {
	storage   common.BodyStorage
	failAfter int64
}

func newFaultyDiskBody(t *testing.T, payload []byte, failAfter int64) *faultyDiskBody {
	t.Helper()
	storage, err := common.CreateBodyStorage(payload)
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	require.True(t, storage.IsDisk(), "the case only exists for a disk-backed body")
	return &faultyDiskBody{storage: storage, failAfter: failAfter}
}

func (b *faultyDiskBody) Read(p []byte) (int, error) {
	return b.storage.Read(p)
}

func (b *faultyDiskBody) Size() int64 {
	return b.storage.Size()
}

func (b *faultyDiskBody) NewReader() (io.ReadCloser, error) {
	reader, err := b.storage.NewReader()
	if err != nil {
		return nil, err
	}
	return &faultyReader{ReadCloser: reader, failAfter: b.failAfter}, nil
}

type faultyReader struct {
	io.ReadCloser
	read      int64
	failAfter int64
}

func (r *faultyReader) Read(p []byte) (int, error) {
	if r.read >= r.failAfter {
		return 0, errors.New("injected read failure")
	}
	if remaining := r.failAfter - r.read; int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := r.ReadCloser.Read(p)
	r.read += int64(n)
	return n, err
}

func countOpenDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	require.NoError(t, err)
	return len(entries)
}

// The disk spill must survive the whole attempt: Sign used to pull the body into
// one heap buffer, so the upstream received the same bytes either way and only
// the allocation shows the difference. The payload is written to the cache and
// dropped before the measurement, so a body materialized in memory shows up as
// a heap growth of its own size.
func TestDoRequestStreamsADiskBodyToTheUpstream(t *testing.T) {
	enableDiskCache(t)
	const size = 16 << 20
	payload := bytes.Repeat([]byte("j"), size)
	body := newDiskBody(t, payload)
	// Drop the test's own copy so only the cache file still holds the bytes.
	payload = nil
	runtime.GC()

	received := make(chan []byte, 1)
	signedHash := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hash := sha256.New()
		if _, err := io.Copy(hash, r.Body); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		signedHash <- r.Header.Get("X-Content-Sha256")
		received <- hash.Sum(nil)
		_, _ = w.Write([]byte(`{"code":10000,"data":{"image_urls":["https://example.com/out.png"]}}`))
	}))
	defer server.Close()

	c := newJimengContext(t, context.Background())
	info := newJimengInfo(server.URL)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	response, err := (&Adaptor{}).DoRequest(c, info, body)
	require.NoError(t, err)
	httpResponse, ok := response.(*http.Response)
	require.True(t, ok)
	defer httpResponse.Body.Close()
	_, err = io.ReadAll(httpResponse.Body)
	require.NoError(t, err)
	runtime.ReadMemStats(&after)

	sentHash := <-received
	wantSum := sha256.Sum256(bytes.Repeat([]byte("j"), size))
	assert.Equal(t, wantSum[:], sentHash, "the upstream must receive the whole cached body")
	assert.Equal(t, hex.EncodeToString(wantSum[:]), <-signedHash,
		"the signature must cover the bytes the upstream received")
	heapGrowth := after.TotalAlloc - before.TotalAlloc
	t.Logf("heap allocated during the attempt: %d bytes for a %d byte body", heapGrowth, size)
	assert.Less(t, heapGrowth, uint64(size/2),
		"the request must stream the disk body instead of copying it into the heap")
}

// DoApiRequest binds every attempt to the client's context. jimeng built its
// request without one, so a client that hung up kept the upstream call alive
// until the upstream answered.
func TestDoRequestStopsWhenTheClientContextIsCanceled(t *testing.T) {
	received := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(received) })
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = w.Write([]byte(`{"code":10000}`))
	}))
	defer server.Close()
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	c := newJimengContext(t, ctx)
	info := newJimengInfo(server.URL)
	body, closer, err := newOutboundBody([]byte(`{"prompt":"hi"}`))
	require.NoError(t, err)
	defer closer.Close()

	done := make(chan error, 1)
	go func() {
		_, err := (&Adaptor{}).DoRequest(c, info, body)
		done <- err
	}()

	select {
	case <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("the upstream never received the request")
	}
	cancel()

	select {
	case err := <-done:
		require.Error(t, err, "a canceled client request must fail the attempt")
	case <-time.After(2 * time.Second):
		t.Fatal("the attempt outlived the client's context")
	}
}

// newOutboundBody keeps the test's intent readable: the handler hands DoRequest
// a replayable body, not a bytes.Reader.
func newOutboundBody(payload []byte) (common.ReplayableBody, io.Closer, error) {
	storage, err := common.CreateBodyStorage(payload)
	if err != nil {
		return nil, nil, err
	}
	return common.NewReplayableBodyReader(storage), storage, nil
}
