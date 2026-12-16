package tencent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testSecretID  = "AKIDexampleSecretId"
	testSecretKey = "exampleSecretKey"
)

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

// newDiskBody stores payload on the disk cache and returns the outbound body a
// handler installs on the request. A payload past the threshold is what the chat
// lane sends once the conversation outgrows the spill threshold.
func newDiskBody(t *testing.T, payload []byte) common.ReplayableBody {
	t.Helper()
	storage, err := common.CreateBodyStorage(payload)
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	require.True(t, storage.IsDisk(), "the case only exists for a disk-backed body")
	return common.NewReplayableBodyReader(storage)
}

func newTencentContext(t *testing.T, contentType string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.Header.Set("Content-Type", contentType)
	return c
}

func newTencentInfo(baseURL string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ApiKey:         "1300000000|" + testSecretID + "|" + testSecretKey,
		ChannelBaseUrl: baseURL,
	}}
}

// newSignedAdaptor builds the adaptor the relay would hold after
// ConvertOpenAIRequest parsed the key.
func newSignedAdaptor(info *relaycommon.RelayInfo) *Adaptor {
	adaptor := &Adaptor{}
	adaptor.Init(info)
	adaptor.SecretId = testSecretID
	adaptor.SecretKey = testSecretKey
	return adaptor
}

// The signature covers the bytes the request sends. DoRequest used to read the
// whole outbound body into one heap buffer for that, so a 16 MiB body the cache
// had spilled to disk was read back into memory as well. The body is replayable,
// so the hash is taken from a cursor of its own and the body is handed on
// untouched.
func TestDoRequestStreamsADiskBodyToTheUpstream(t *testing.T) {
	enableDiskCache(t)
	service.InitHttpClient()
	const size = 16 << 20
	payload := bytes.Repeat([]byte("h"), size)
	body := newDiskBody(t, payload)
	// Drop the test's own copy so only the cache file still holds the bytes; a
	// body materialized in memory then shows up as heap growth of its own size.
	payload = nil
	runtime.GC()

	type upstreamRequest struct {
		payloadHash   string
		authorization string
	}
	received := make(chan upstreamRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hash := sha256.New()
		if _, err := io.Copy(hash, r.Body); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		received <- upstreamRequest{
			payloadHash:   hex.EncodeToString(hash.Sum(nil)),
			authorization: r.Header.Get("Authorization"),
		}
		_, _ = io.WriteString(w, `{"Response":{"Id":"chatcmpl-1","Choices":[]}}`)
	}))
	defer server.Close()

	c := newTencentContext(t, "application/json")
	info := newTencentInfo(server.URL)
	adaptor := newSignedAdaptor(info)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	response, err := adaptor.DoRequest(c, info, body)
	require.NoError(t, err)
	httpResponse, ok := response.(*http.Response)
	require.True(t, ok, "DoRequest must hand back the upstream response")
	defer httpResponse.Body.Close()
	_, err = io.ReadAll(httpResponse.Body)
	require.NoError(t, err)
	runtime.ReadMemStats(&after)

	got := <-received
	sent := bytes.Repeat([]byte("h"), size)
	wantSum := sha256.Sum256(sent)
	assert.Equal(t, hex.EncodeToString(wantSum[:]), got.payloadHash, "the upstream must receive the whole cached body")
	assert.Equal(t, tc3Signature(testSecretID, testSecretKey, "ChatCompletions", adaptor.Timestamp,
		serverHost(t, server.URL), "/", "application/json", sent), got.authorization,
		"the signature must cover the bytes and headers the upstream received")

	heapGrowth := after.TotalAlloc - before.TotalAlloc
	t.Logf("heap allocated during the attempt: %d bytes for a %d byte body", heapGrowth, size)
	assert.Less(t, heapGrowth, uint64(size/2),
		"the request must stream the disk body instead of copying it into the heap")
}

func serverHost(t *testing.T, serverURL string) string {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, serverURL, nil)
	require.NoError(t, err)
	return request.URL.Host
}

// The replay cursor is the only thing signing opens, and nothing else closes it:
// only the transport closes an installed reader, and an attempt that fails while
// hashing never reaches it. The disk body is real, so the cursor is a real
// descriptor; the failure is injected at the reader boundary, which is where an
// I/O error on the cache file would surface. The collector is off for the
// duration so the descriptor table is the only evidence.
func TestFailingAttemptLeavesNoDescriptorOpen(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("/proc/self/fd is not available on this platform")
	}
	enableDiskCache(t)
	service.InitHttpClient()
	payload := bytes.Repeat([]byte("h"), 4<<20)

	previousGC := debug.SetGCPercent(-1)
	t.Cleanup(func() { debug.SetGCPercent(previousGC) })

	t.Run("hashing fails", func(t *testing.T) {
		body := newFaultyDiskBody(t, payload, 1<<20)
		c := newTencentContext(t, "application/json")
		info := newTencentInfo("http://127.0.0.1:1")
		adaptor := newSignedAdaptor(info)

		// The first attempt opens whatever the process needs and leaves it open,
		// so the baseline is taken after one warm-up rather than before it.
		_, err := adaptor.DoRequest(c, info, body)
		require.Error(t, err)
		baseline := countOpenDescriptors(t)

		const iterations = 20
		for i := range iterations {
			_, err := adaptor.DoRequest(c, info, body)
			require.Error(t, err, "attempt %d must fail while hashing", i+1)
		}
		assert.Equal(t, baseline, countOpenDescriptors(t),
			"an attempt that never reached the transport must not leave its cursor open")
	})

	t.Run("the send fails", func(t *testing.T) {
		body := newDiskBody(t, payload)
		c := newTencentContext(t, "application/json")
		info := newTencentInfo("http://127.0.0.1:1")
		adaptor := newSignedAdaptor(info)

		_, err := adaptor.DoRequest(c, info, body)
		require.Error(t, err)
		baseline := countOpenDescriptors(t)

		const iterations = 20
		for i := range iterations {
			_, err := adaptor.DoRequest(c, info, body)
			require.Error(t, err, "attempt %d must fail at the refused connection", i+1)
		}
		assert.Equal(t, baseline, countOpenDescriptors(t),
			"the body a refused attempt installed must be closed")
	})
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

// Signing a replayable body must leave the cursor the request carries at its
// start, so the transport sends the whole payload after the hash was taken.
func TestHashRequestBodyDoesNotConsumeTheBody(t *testing.T) {
	enableDiskCache(t)
	payload := bytes.Repeat([]byte("h"), 2<<20)
	body := newDiskBody(t, payload)

	payloadHash, outboundBody, err := hashRequestBody(body)
	require.NoError(t, err)
	assert.Equal(t, hex.EncodeToString(sha256Sum(payload)), payloadHash)
	assert.Equal(t, body, outboundBody, "the replayable body must be handed back as it was")

	sent, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.Equal(t, payload, sent, "the body must still carry the whole payload")
}

// A body without a replay source can only be read once, so it is read here and
// handed back as bytes: the request must still carry what was signed.
func TestHashRequestBodyRewindsABodyWithoutAReplaySource(t *testing.T) {
	payload := []byte(`{"Messages":[{"Role":"user","Content":"hi"}]}`)
	reader := io.NopCloser(bytes.NewReader(payload))

	payloadHash, outboundBody, err := hashRequestBody(reader)
	require.NoError(t, err)
	assert.Equal(t, hex.EncodeToString(sha256Sum(payload)), payloadHash)

	sent, err := io.ReadAll(outboundBody)
	require.NoError(t, err)
	assert.Equal(t, payload, sent)
}

func sha256Sum(payload []byte) []byte {
	sum := sha256.Sum256(payload)
	return sum[:]
}
