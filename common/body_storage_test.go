package common

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewReplayableBodyReaderKeepsStorageLifecycleWithCaller(t *testing.T) {
	payload := []byte(`{"model":"test-model","input":"hello"}`)
	storage, err := CreateBodyStorage(payload)
	require.NoError(t, err)
	defer storage.Close()

	body := NewReplayableBodyReader(storage)
	assert.EqualValues(t, len(payload), body.Size())
	_, exposesCloser := any(body).(io.Closer)
	assert.False(t, exposesCloser, "the request body must not expose the storage closer")

	req, err := http.NewRequest(http.MethodPost, "https://example.com", body)
	require.NoError(t, err)
	require.NoError(t, req.Body.Close())

	replayBody, err := body.NewReader()
	require.NoError(t, err, "closing the HTTP request body must not close the storage")
	replay, err := io.ReadAll(replayBody)
	require.NoError(t, err)
	require.NoError(t, replayBody.Close())
	assert.Equal(t, payload, replay)

	require.NoError(t, storage.Close())
	_, err = body.NewReader()
	require.ErrorIs(t, err, ErrStorageClosed)
}

func newBodyCleanupContext(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "http://example.com/v1/chat/completions", strings.NewReader(`{"model":"test-model"}`))
	c.Request.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(`{"model":"test-model"}`)), nil
	}
	return c
}

// installForTest synthesizes the state install() holds for the duration of one
// attempt: the client body anchored under KeyRawBodyStorage and the outbound
// body under KeyBodyStorage. No production path reaches cleanup in this state —
// install() and ApplyForAttempt restore the baseline before the request ends —
// so tests using it pin the ownership contract, not a reachable sequence.
func installForTest(t *testing.T, c *gin.Context, rewritten []byte) BodyStorage {
	t.Helper()
	baseline, exists := c.Get(KeyBodyStorage)
	require.True(t, exists, "the client body must have been read first")
	c.Set(KeyRawBodyStorage, baseline)
	storage, err := CreateBodyStorage(rewritten)
	require.NoError(t, err)
	c.Set(KeyBodyStorage, storage)
	return storage
}

// The contract answers for every body key the context holds, not only the one
// an attempt last installed: cleanup closes and clears both KeyBodyStorage and
// KeyRawBodyStorage. The install state below is synthesized, because the relay
// restores the baseline before the request ends; the test states the release
// invariant that keeps cleanup correct if a future path ever ends earlier.
func TestCleanupBodyStorageClosesEveryOwnedKey(t *testing.T) {
	c := newBodyCleanupContext(t)
	before := GetDiskCacheStats().ActiveMemoryBuffers

	clientBody, err := GetBodyStorage(c)
	require.NoError(t, err)
	rewritten := installForTest(t, c, []byte(`{"model":"test-model","input":"rewritten"}`))

	CleanupBodyStorage(c)

	_, err = clientBody.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed, "cleanup releases the anchored client body too")
	_, err = rewritten.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed, "cleanup releases the body the attempt installed")
	assert.Equal(t, before, GetDiskCacheStats().ActiveMemoryBuffers, "both buffers must be released exactly once")
	for _, key := range []string{KeyBodyStorage, KeyRawBodyStorage} {
		value, exists := c.Get(key)
		require.True(t, exists, key)
		assert.Nil(t, value, "%s must be cleared", key)
	}
}

// With no attempt installed, both keys name one storage. Cleanup closes it once
// through each key; the CAS guard makes the second Close a no-op, so the
// accounting is decremented exactly once.
func TestCleanupBodyStorageClosesOneStorageThroughBothKeysOnce(t *testing.T) {
	c := newBodyCleanupContext(t)
	before := GetDiskCacheStats().ActiveMemoryBuffers

	storage, err := GetBodyStorage(c)
	require.NoError(t, err)
	raw, _ := c.Get(KeyRawBodyStorage)
	require.Same(t, storage, raw, "without an install both keys name one storage")

	CleanupBodyStorage(c)

	_, err = storage.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed)
	assert.Equal(t, before, GetDiskCacheStats().ActiveMemoryBuffers, "double Close must decrement once")
}

// KeyBodyStorage holds a present-but-nil value, which is what
// ReleaseRequestBodyStorage leaves when it releases a body this context held
// under the same key. The test pins the ownership gate's reading of that shape:
// the key exists, so cleanup proceeds and releases the anchor too. What it
// synthesizes is only the absence of a parent anchor — production reaches this
// shape mid-attempt, not with an orphaned KeyRawBodyStorage. The absent-key
// case, in TestCleanupBodyStorageWithoutARequestBodyLeavesTheAnchor, is the
// shape that leaves an anchor alone.
func TestCleanupBodyStorageReleasesAnAnchorBehindANilBody(t *testing.T) {
	c := newBodyCleanupContext(t)
	before := GetDiskCacheStats().ActiveMemoryBuffers

	clientBody, err := GetBodyStorage(c)
	require.NoError(t, err)
	c.Set(KeyBodyStorage, nil)

	CleanupBodyStorage(c)

	_, err = clientBody.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed, "a present-but-nil KeyBodyStorage still counts as ownership")
	assert.Equal(t, before, GetDiskCacheStats().ActiveMemoryBuffers)
}

// A disk-backed body must unlink its cache file and release its disk accounting
// on cleanup, through whichever key holds it. The install state is synthesized
// as in TestCleanupBodyStorageClosesEveryOwnedKey.
func TestCleanupBodyStorageReleasesTheAnchoredDiskBody(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	cacheRoot := t.TempDir()
	SetDiskCacheConfig(DiskCacheConfig{Enabled: true, ThresholdMB: 1, MaxSizeMB: 64, Path: cacheRoot})

	payload := bytes.Repeat([]byte("a"), 2<<20)
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "http://example.com/v1/chat/completions", bytes.NewReader(payload))
	c.Request.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(payload)), nil
	}

	clientBody, err := GetBodyStorage(c)
	require.NoError(t, err)
	require.True(t, clientBody.IsDisk())
	installForTest(t, c, []byte(`{"model":"test-model","input":"rewritten"}`))

	CleanupBodyStorage(c)

	entries, err := os.ReadDir(filepath.Join(cacheRoot, diskCacheDir))
	require.NoError(t, err)
	assert.Empty(t, entries, "the body's cache file must be unlinked with its storage")
	_, err = clientBody.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed)
}

// service/websearch builds its tool context with gin.Context.Copy, which shares
// the key values, then deliberately deletes KeyBodyStorage while the inherited
// KeyRawBodyStorage still names the parent request's storage. Cleanup on that
// copy must leave the parent body alone: the relay is still reading it.
func TestCleanupBodyStorageLeavesTheRawAnchorOfACopiedContextAlone(t *testing.T) {
	parent := newBodyCleanupContext(t)
	clientBody, err := GetBodyStorage(parent)
	require.NoError(t, err)

	copied := parent.Copy()
	copied.Keys = map[string]any{}
	for key, value := range parent.Keys {
		if key == KeyBodyStorage {
			continue
		}
		copied.Keys[key] = value
	}

	CleanupBodyStorage(copied)

	_, err = clientBody.Bytes()
	require.NoError(t, err, "a copy that does not own the body must not close it")
}

// A context that never read a body has nothing to clean. The anchor must not be
// closed through a stale key on its own.
func TestCleanupBodyStorageWithoutARequestBodyLeavesTheAnchor(t *testing.T) {
	c := newBodyCleanupContext(t)
	anchored, err := CreateBodyStorage([]byte(`{"model":"test-model"}`))
	require.NoError(t, err)
	defer anchored.Close()
	c.Set(KeyRawBodyStorage, anchored)

	CleanupBodyStorage(c)

	_, err = anchored.Bytes()
	require.NoError(t, err, "an anchor without a KeyBodyStorage owner is not this context's to close")
}

// useBodyStorageCacheConfig installs a disk-cache configuration for one test and
// restores the previous one on cleanup.
func useBodyStorageCacheConfig(t *testing.T, thresholdMB, maxSizeMB int) string {
	t.Helper()
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	cacheRoot := t.TempDir()
	SetDiskCacheConfig(DiskCacheConfig{
		Enabled:     true,
		ThresholdMB: thresholdMB,
		MaxSizeMB:   maxSizeMB,
		Path:        cacheRoot,
	})
	return cacheRoot
}

// bodyCacheFileCount counts the files the body cache directory currently holds.
// A missing directory counts as zero.
func bodyCacheFileCount(t *testing.T, cacheRoot string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(cacheRoot, diskCacheDir))
	if os.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	return len(entries)
}

// totalAllocDelta runs fn and reports how many bytes it allocated in total.
// TotalAlloc counts every allocation fn made, freed or not, so it measures the
// transient heap a body copy costs rather than whatever survived the call.
func totalAllocDelta(fn func()) uint64 {
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A request whose body length is not declared — every decoded gzip, brotli or
// zstd request, because decoding resets ContentLength to -1 — must not buffer
// the whole payload in the heap before spilling it to the cache file. What it
// allocates stays bounded by the threshold rather than growing with the body.
func TestCreateBodyStorageFromReaderSpillsAnUndeclaredBodyWithoutBufferingItWhole(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 512)
	threshold := int64(thresholdMB) << 20

	// Poorly compressible bytes, so a gzip body's decoded size is close to its
	// compressed size and the payload really is on the wire at this size.
	payload := make([]byte, 64*threshold)
	if _, err := rand.Read(payload); err != nil {
		t.Fatalf("fill payload: %v", err)
	}

	var storage BodyStorage
	allocated := totalAllocDelta(func() {
		var err error
		storage, err = CreateBodyStorageFromReader(bytes.NewReader(payload), -1, int64(len(payload)))
		require.NoError(t, err)
	})
	t.Cleanup(func() { storage.Close() })

	require.True(t, storage.IsDisk(), "a body past the threshold belongs on disk")
	assert.EqualValues(t, len(payload), storage.Size())
	stored, err := storage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, payload, stored, "the spilled body must round-trip")

	// The read buffer is one chunk plus the probe, both independent of the
	// payload, so the heap grows with the threshold and not with the body. Eight
	// thresholds is the bound a threshold-sized probe meets even under -race
	// (4.5 MB measured); a probe that grew with the payload would not.
	t.Logf("allocated %d bytes for a %d-byte undeclared body, threshold %d", allocated, len(payload), threshold)
	assert.Less(t, allocated, uint64(8*threshold),
		"the heap must stay bounded by the threshold, not grow with the payload")
}

// A body that ends below the threshold never reaches the disk.
func TestCreateBodyStorageFromReaderKeepsAShortUndeclaredBodyInMemory(t *testing.T) {
	const thresholdMB = 4
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	threshold := int64(thresholdMB) << 20

	payload := bytes.Repeat([]byte("v"), int(threshold)-1)

	storage, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, threshold*4)
	require.NoError(t, err)
	t.Cleanup(func() { storage.Close() })

	require.False(t, storage.IsDisk(), "a body under the threshold stays in the heap")
	assert.EqualValues(t, len(payload), storage.Size())
	stored, err := storage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, payload, stored)
	assert.Zero(t, bodyCacheFileCount(t, cacheRoot), "no cache file is created for a short body")
}

// The exact-threshold body lands on the same side of the boundary as a declared
// body of the same size: on disk. CreateBodyStorage and the declared-length
// branch both spill at >= threshold, so an undeclared body must not diverge.
func TestCreateBodyStorageFromReaderSpillsABodyOfExactlyTheThreshold(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 64)
	threshold := int64(thresholdMB) << 20

	payload := bytes.Repeat([]byte("e"), int(threshold))

	undeclared, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, threshold*4)
	require.NoError(t, err)
	t.Cleanup(func() { undeclared.Close() })
	require.True(t, undeclared.IsDisk(), "an undeclared body of exactly the threshold belongs on disk")

	declared, err := CreateBodyStorageFromReader(bytes.NewReader(payload), threshold, threshold*4)
	require.NoError(t, err)
	t.Cleanup(func() { declared.Close() })
	require.True(t, declared.IsDisk(), "the declared path spills at the threshold too")

	for name, storage := range map[string]BodyStorage{"undeclared": undeclared, "declared": declared} {
		stored, err := storage.Bytes()
		require.NoError(t, err)
		assert.Equal(t, payload, stored, name)
	}
}

// A body that crosses the threshold lands on disk with its bytes intact.
func TestCreateBodyStorageFromReaderSpillsABodyJustPastTheThreshold(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	threshold := int64(thresholdMB) << 20

	payload := bytes.Repeat([]byte("w"), int(threshold)+1)
	baseline := GetDiskCacheStats()

	storage, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, threshold*4)
	require.NoError(t, err)
	t.Cleanup(func() { storage.Close() })

	require.True(t, storage.IsDisk(), "one byte past the threshold spills to the cache file")
	assert.EqualValues(t, len(payload), storage.Size())
	stored, err := storage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, payload, stored, "spilling must not lose or reorder bytes")
	assert.Equal(t, baseline.ActiveDiskFiles+1, GetDiskCacheStats().ActiveDiskFiles)
	assert.Equal(t, 1, bodyCacheFileCount(t, cacheRoot))
}

// maxBytes still bounds an undeclared body, and a refusal leaves no cache file.
func TestCreateBodyStorageFromReaderRefusesAnUndeclaredBodyPastMaxBytes(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	threshold := int64(thresholdMB) << 20
	maxBytes := threshold * 2
	filesBefore := bodyCacheFileCount(t, cacheRoot)
	baseline := GetDiskCacheStats()

	payload := bytes.Repeat([]byte("x"), int(maxBytes)+1)
	_, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, maxBytes)

	require.ErrorIs(t, err, ErrRequestBodyTooLarge)
	assert.Equal(t, filesBefore, bodyCacheFileCount(t, cacheRoot), "a refused body must leave no cache file behind")
	assert.Equal(t, baseline.ActiveDiskFiles, GetDiskCacheStats().ActiveDiskFiles)
	assert.Equal(t, baseline.ActiveMemoryBuffers, GetDiskCacheStats().ActiveMemoryBuffers)
}

// A body refused before it ever reaches the threshold leaves no file either.
func TestCreateBodyStorageFromReaderRefusesASmallUndeclaredBodyPastMaxBytes(t *testing.T) {
	const thresholdMB = 4
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	threshold := int64(thresholdMB) << 20
	maxBytes := threshold / 4

	payload := bytes.Repeat([]byte("y"), int(maxBytes)+1)
	_, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, maxBytes)

	require.ErrorIs(t, err, ErrRequestBodyTooLarge)
	assert.Zero(t, bodyCacheFileCount(t, cacheRoot))
}

// occupyDiskCacheBudget stores a body that takes part of the disk-cache budget
// before the body under test is read.
func occupyDiskCacheBudget(t *testing.T, size int64) {
	t.Helper()
	occupied, err := CreateBodyStorage(bytes.Repeat([]byte("z"), int(size)))
	require.NoError(t, err)
	require.True(t, occupied.IsDisk(), "the fixture must occupy disk budget")
	t.Cleanup(func() { occupied.Close() })
}

// IsDiskCacheAvailable can turn false after the entry check, because another
// request may take the budget while this body is streaming. The body must then
// fall back to memory, not fail the request.
func TestCreateBodyStorageFromReaderFallsBackToMemoryWhenTheCacheBudgetFillsMidStream(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 4)
	threshold := int64(thresholdMB) << 20

	payload := bytes.Repeat([]byte("m"), int(threshold*3))
	// The reader takes the budget on the read that crosses the threshold, so the
	// availability check after the probe sees it already spent.
	reader := &budgetStealingReader{
		payload: payload,
		after:   threshold,
		steal: func() {
			occupyDiskCacheBudget(t, GetDiskCacheMaxSizeBytes()-threshold+1)
		},
	}

	storage, err := CreateBodyStorageFromReader(reader, -1, int64(len(payload)))
	require.NoError(t, err, "a cache budget spent mid-stream must fall back, not fail the request")
	t.Cleanup(func() { storage.Close() })

	assert.False(t, storage.IsDisk(), "no cache file could be admitted, so the body stays in memory")
	stored, err := storage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, payload, stored, "the fallback must still hold every byte")
	assert.Equal(t, 1, bodyCacheFileCount(t, cacheRoot), "the fixture's file and nothing else")
}

// budgetStealingReader yields payload and runs steal once the reader has
// supplied after bytes.
type budgetStealingReader struct {
	payload []byte
	after   int64
	read    int64
	stolen  bool
	steal   func()
}

func (r *budgetStealingReader) Read(p []byte) (int, error) {
	if r.read >= int64(len(r.payload)) {
		return 0, io.EOF
	}
	limit := int64(len(p))
	if limit > int64(len(r.payload))-r.read {
		limit = int64(len(r.payload)) - r.read
	}
	copy(p[:limit], r.payload[r.read:r.read+limit])
	r.read += limit
	if !r.stolen && r.read >= r.after {
		r.stolen = true
		r.steal()
	}
	return int(limit), nil
}

// With no room left at entry, an undeclared body is buffered in memory.
func TestCreateBodyStorageFromReaderFallsBackToMemoryWhenTheCacheIsFullOnEntry(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 4)
	threshold := int64(thresholdMB) << 20

	occupyDiskCacheBudget(t, threshold*3+1)
	require.False(t, IsDiskCacheAvailable(threshold), "the fixture must leave no room for a spilling body")

	payload := bytes.Repeat([]byte("m"), int(threshold)+(1<<10))
	storage, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, threshold*8)
	require.NoError(t, err)
	t.Cleanup(func() { storage.Close() })

	assert.False(t, storage.IsDisk(), "no cache file could be admitted, so the body stays in memory")
	stored, err := storage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, payload, stored)
	assert.Equal(t, 1, bodyCacheFileCount(t, cacheRoot), "only the fixture's cache file exists")
}

// With the disk cache disabled, an undeclared body is buffered in memory even
// when it is far past the threshold.
func TestCreateBodyStorageFromReaderBuffersADisabledCacheInMemory(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	SetDiskCacheConfig(DiskCacheConfig{Enabled: false, ThresholdMB: 1, MaxSizeMB: 64, Path: t.TempDir()})

	payload := bytes.Repeat([]byte("d"), 2<<20)
	storage, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, 8<<20)
	require.NoError(t, err)
	t.Cleanup(func() { storage.Close() })

	require.False(t, storage.IsDisk())
	assert.EqualValues(t, len(payload), storage.Size())
}

// With the disk cache disabled — the default configuration — the fallback must
// not cost more heap than the pre-change path did. That path was one io.ReadAll
// into a single storage, so the test measures both in the same run and compares
// them: anything that materialises the body twice shows up as roughly a doubling,
// which the pre-change path never did.
func TestCreateBodyStorageFromReaderBuffersADisabledCacheInOneBuffer(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	SetDiskCacheConfig(DiskCacheConfig{Enabled: false, ThresholdMB: 4, MaxSizeMB: 64, Path: t.TempDir()})

	payload := make([]byte, 32<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatalf("fill payload: %v", err)
	}
	reader := func() io.Reader {
		return io.LimitReader(bytes.NewReader(payload), int64(len(payload))+1)
	}

	// The pre-change path, measured here so the bound is the implementation it
	// replaces rather than a guess about growth slack.
	var reference BodyStorage
	referenceAllocated := totalAllocDelta(func() {
		data, err := io.ReadAll(reader())
		require.NoError(t, err)
		reference = newMemoryStorage(data)
	})
	reference.Close()

	var storage BodyStorage
	allocated := totalAllocDelta(func() {
		var err error
		storage, err = CreateBodyStorageFromReader(reader(), -1, int64(len(payload)))
		require.NoError(t, err)
	})
	t.Cleanup(func() { storage.Close() })

	require.False(t, storage.IsDisk())
	stored, err := storage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, payload, stored)

	t.Logf("allocated %d bytes for a %d-byte body with the disk cache disabled, pre-change path %d",
		allocated, len(payload), referenceAllocated)
	assert.LessOrEqual(t, allocated, referenceAllocated+1<<20,
		"the disabled-cache fallback must not allocate more than the single-buffer read it replaced")
}

// An unknown-length body has no declaration to bound it against the cache
// budget, so the budget is re-checked as the body arrives. A body that would
// take usage past MaxSizeMB finishes in memory instead of overcommitting.
func TestCreateBodyStorageFromReaderDoesNotOvercommitTheDiskBudget(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 4)
	threshold := int64(thresholdMB) << 20
	baseline := GetDiskCacheStats()

	// Eight thresholds into a four-megabyte budget: the body is admitted at the
	// probe and must be abandoned once the remaining room is spent.
	payload := bytes.Repeat([]byte("o"), int(threshold)*8)
	storage, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, int64(len(payload)))
	require.NoError(t, err)
	t.Cleanup(func() { storage.Close() })

	after := GetDiskCacheStats()
	assert.LessOrEqual(t, after.CurrentDiskUsageBytes, GetDiskCacheMaxSizeBytes(),
		"disk usage must stay within MaxSizeMB")
	assert.LessOrEqual(t, after.CurrentDiskUsageBytes-baseline.CurrentDiskUsageBytes, GetDiskCacheMaxSizeBytes(),
		"one unknown-length body must not take more than the configured budget")
	assert.False(t, storage.IsDisk(), "the spill was cut short, so the body finished in memory")
	assert.Zero(t, bodyCacheFileCount(t, cacheRoot), "the cut-short spill must unlink its cache file")

	stored, err := storage.Bytes()
	require.NoError(t, err, "the body must still be delivered, from memory if not from disk")
	assert.Equal(t, payload, stored, "the bytes written before the spill was cut short must be recovered")
}

// A body the branch refuses must not be counted as a memory-cache hit: the
// counter feeds a Prometheus counter and the performance panel, and master
// incremented it only after the body was accepted.
func TestCreateBodyStorageFromReaderDoesNotCountARefusedBodyAsAMemoryHit(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	SetDiskCacheConfig(DiskCacheConfig{Enabled: false, ThresholdMB: 4, MaxSizeMB: 64, Path: t.TempDir()})

	t.Run("body past maxBytes", func(t *testing.T) {
		before := GetDiskCacheStats()
		payload := bytes.Repeat([]byte("r"), 2<<20)

		_, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, 1<<20)

		require.ErrorIs(t, err, ErrRequestBodyTooLarge)
		after := GetDiskCacheStats()
		assert.Equal(t, before.MemoryCacheHits, after.MemoryCacheHits, "a refused body is not a memory hit")
		assert.Equal(t, before.ActiveMemoryBuffers, after.ActiveMemoryBuffers, "a refused body holds no buffer")
		assert.Equal(t, before.CurrentMemoryUsageBytes, after.CurrentMemoryUsageBytes)
	})

	t.Run("source fails while reading", func(t *testing.T) {
		before := GetDiskCacheStats()
		reader := &failingBodyReader{payload: bytes.Repeat([]byte("f"), 2<<20), failAfter: 512 << 10}

		_, err := CreateBodyStorageFromReader(reader, -1, 8<<20)

		require.ErrorIs(t, err, errBodySourceFailed)
		after := GetDiskCacheStats()
		assert.Equal(t, before.MemoryCacheHits, after.MemoryCacheHits, "a failed read is not a memory hit")
		assert.Equal(t, before.ActiveMemoryBuffers, after.ActiveMemoryBuffers)
	})

	t.Run("accepted body", func(t *testing.T) {
		before := GetDiskCacheStats()

		storage, err := CreateBodyStorageFromReader(bytes.NewReader([]byte(`{"model":"test-model"}`)), -1, 8<<20)
		require.NoError(t, err)
		t.Cleanup(func() { storage.Close() })

		assert.Equal(t, before.MemoryCacheHits+1, GetDiskCacheStats().MemoryCacheHits,
			"an accepted body is one memory hit")
	})
}

var errBodySourceFailed = errors.New("body source failed")

// failingBodyReader yields payload up to failAfter bytes, then fails.
type failingBodyReader struct {
	payload   []byte
	failAfter int
	read      int
}

func (r *failingBodyReader) Read(p []byte) (int, error) {
	if r.read >= r.failAfter {
		return 0, errBodySourceFailed
	}
	limit := len(p)
	if limit > len(r.payload)-r.read {
		limit = len(r.payload) - r.read
	}
	if limit > r.failAfter-r.read {
		limit = r.failAfter - r.read
	}
	copy(p[:limit], r.payload[r.read:r.read+limit])
	r.read += limit
	return limit, nil
}

// The budget is checked per chunk against the bytes about to be written, not the
// bytes already written. These two cases straddle MaxSizeMB by a single byte,
// which is the narrowest margin the check can get wrong: a body one byte under
// fits entirely, a body one byte over must not commit the byte that would pass
// the budget.
func TestCreateBodyStorageFromReaderStopsAtTheBudgetToTheByte(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 4)
	budget := GetDiskCacheMaxSizeBytes()

	t.Run("one byte under the budget", func(t *testing.T) {
		baseline := GetDiskCacheStats()
		payload := bytes.Repeat([]byte("b"), int(budget)-1)

		storage, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, budget*2)
		require.NoError(t, err)
		t.Cleanup(func() { storage.Close() })

		usage := GetDiskCacheStats().CurrentDiskUsageBytes - baseline.CurrentDiskUsageBytes
		assert.LessOrEqual(t, usage, budget, "a body that fits must not exceed the budget")
		assert.EqualValues(t, len(payload), usage, "the whole body fits, so all of it is on disk")
		require.True(t, storage.IsDisk())
		stored, err := storage.Bytes()
		require.NoError(t, err)
		assert.Equal(t, payload, stored)
	})

	t.Run("one byte over the budget", func(t *testing.T) {
		baseline := GetDiskCacheStats()
		payload := bytes.Repeat([]byte("b"), int(budget)+1)

		storage, err := CreateBodyStorageFromReader(bytes.NewReader(payload), -1, budget*2)
		require.NoError(t, err, "the body must still be delivered")
		t.Cleanup(func() { storage.Close() })

		usage := GetDiskCacheStats().CurrentDiskUsageBytes - baseline.CurrentDiskUsageBytes
		assert.LessOrEqual(t, usage, budget, "the byte that would pass the budget must not be committed")
		assert.False(t, storage.IsDisk(), "the spill was cut short, so the body finished in memory")
		stored, err := storage.Bytes()
		require.NoError(t, err)
		assert.Equal(t, payload, stored)
	})
}

// Every storage the spill path creates releases its accounting on Close, so the
// counters return to the values they had before the test allocated anything.
func TestCreateBodyStorageFromReaderSpillAccountingReturnsToBaseline(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 64)
	threshold := int64(thresholdMB) << 20
	baseline := GetDiskCacheStats()

	var storages []BodyStorage
	for _, size := range []int64{threshold - 1, threshold + 1, threshold * 3, -1} {
		var reader io.Reader = bytes.NewReader(bytes.Repeat([]byte("b"), int(threshold*3)))
		if size >= 0 {
			reader = bytes.NewReader(bytes.Repeat([]byte("b"), int(size)))
		}
		storage, err := CreateBodyStorageFromReader(reader, -1, threshold*8)
		require.NoError(t, err)
		storages = append(storages, storage)
	}
	require.Equal(t, baseline.ActiveMemoryBuffers+1, GetDiskCacheStats().ActiveMemoryBuffers,
		"the under-threshold body is the only heap buffer while they stay open")
	require.Equal(t, baseline.ActiveDiskFiles+3, GetDiskCacheStats().ActiveDiskFiles,
		"the three bodies past the threshold are on disk while they stay open")

	for _, storage := range storages {
		require.NoError(t, storage.Close())
	}

	after := GetDiskCacheStats()
	assert.Equal(t, baseline.ActiveDiskFiles, after.ActiveDiskFiles)
	assert.Equal(t, baseline.CurrentDiskUsageBytes, after.CurrentDiskUsageBytes)
	assert.Equal(t, baseline.ActiveMemoryBuffers, after.ActiveMemoryBuffers)
	assert.Equal(t, baseline.CurrentMemoryUsageBytes, after.CurrentMemoryUsageBytes)
}

// spillChunkReader hands out its payload in fixed-size steps, so a test can
// observe how much the storage pulled.
type spillChunkReader struct {
	payload []byte
	read    int
	chunk   int
}

func (r *spillChunkReader) Read(p []byte) (int, error) {
	if r.read >= len(r.payload) {
		return 0, io.EOF
	}
	limit := len(p)
	if limit > r.chunk {
		limit = r.chunk
	}
	remaining := len(r.payload) - r.read
	if limit > remaining {
		limit = remaining
	}
	copy(p[:limit], r.payload[r.read:r.read+limit])
	r.read += limit
	return limit, nil
}

// The spill path must not read the body past the point where it gives up: a
// body over maxBytes is refused as soon as the bound is crossed, so a hostile
// stream cannot make the reader run forever.
func TestCreateBodyStorageFromReaderStopsAtMaxBytes(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 64)
	threshold := int64(thresholdMB) << 20
	maxBytes := threshold * 2

	// far more bytes than maxBytes; the reader must not be drained.
	reader := &spillChunkReader{payload: bytes.Repeat([]byte("s"), int(maxBytes*4)), chunk: 64 << 10}
	_, err := CreateBodyStorageFromReader(reader, -1, maxBytes)
	require.ErrorIs(t, err, ErrRequestBodyTooLarge)

	assert.LessOrEqual(t, reader.read, int(maxBytes)+1+(2<<20),
		"the read must stop just past maxBytes, not consume the whole stream")
}

// nonStickyFailingReader hands back payload, reports io.ErrUnexpectedEOF once
// together with the bytes of that read, and then behaves like an ordinary
// drained reader. That is the shape the spill used to swallow: the failing
// chunk was written to the file and the fallback read the (now empty) rest of
// the stream without ever looking at the error, so the caller got a short body
// and a nil error.
type nonStickyFailingReader struct {
	payload []byte
	read    int
	failed  bool
}

func (r *nonStickyFailingReader) Read(p []byte) (int, error) {
	if r.failed || r.read >= len(r.payload) {
		return 0, io.EOF
	}
	limit := len(p)
	remaining := len(r.payload) - r.read
	if limit > remaining {
		limit = remaining
	}
	copy(p[:limit], r.payload[r.read:r.read+limit])
	r.read += limit
	r.failed = true
	return limit, io.ErrUnexpectedEOF
}

// A read may hand back bytes and a failure at once. The spill must report that
// failure even when the budget has just run out and the body would otherwise
// finish in memory: the bytes of the failing chunk are not the whole body, and a
// fallback that reads on sees an empty stream. This pins the exact ordering —
// the read check runs before the budget check's fallback.
func TestSpillBodyToCacheReportsAReadFailureThatCarriesBytesUnderBudgetPressure(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 4)
	budget := GetDiskCacheMaxSizeBytes()

	// held leaves 1 KiB of budget, so a 2 KiB chunk is refused by the budget on
	// the same read that fails. maxBytes is generous, so the size bound is not
	// what stops the spill.
	held := bytes.Repeat([]byte("h"), int(budget)-(1<<10))
	reader := &nonStickyFailingReader{payload: bytes.Repeat([]byte("r"), 2<<10)}

	storage, err := spillBodyToCache(held, reader, budget*2)

	require.Nil(t, storage, "a body whose source failed must not be returned")
	require.ErrorIs(t, err, io.ErrUnexpectedEOF,
		"a read that carries bytes and a failure must be reported, not stitched into a short body")
}

// A source that fails before the body reaches the threshold never creates a
// cache file, and the failure reaches the caller there too.
func TestCreateBodyStorageFromReaderReportsAShortReadFailure(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)

	reader := &failingBodyReader{payload: bytes.Repeat([]byte("q"), 1<<20), failAfter: 4 << 10}

	_, err := CreateBodyStorageFromReader(reader, -1, 8<<20)

	require.ErrorIs(t, err, errBodySourceFailed)
	assert.Zero(t, bodyCacheFileCount(t, cacheRoot), "no cache file is created for a body that failed below the threshold")
}

// Concurrent spilling bodies must share one budget. Each body is larger than
// half of it, and each pauses before it finishes, so all of them are mid-spill
// at the same time. Without a reservation that is visible before the bytes land,
// each one checks a budget that none of the others has spent yet and the
// accounted usage passes the maximum. Every byte released on Close must bring
// the counter back to where it started.
func TestSpillBodyToCacheReservesTheBudgetAcrossConcurrentBodies(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 4)
	budget := GetDiskCacheMaxSizeBytes()
	threshold := int64(thresholdMB) << 20

	// Three quarters of the budget per body: at most one can be admitted, and a
	// second can only proceed if it does not see the first body's claim.
	payload := bytes.Repeat([]byte("c"), int(budget*3/4))
	baseline := GetDiskCacheStats()

	const bodies = 3
	entered := make(chan struct{}, bodies)
	proceed := make(chan struct{})
	results := make(chan BodyStorage, bodies)
	failures := make(chan error, bodies)
	for i := 0; i < bodies; i++ {
		go func() {
			reader := &pacedReader{payload: payload, pauseAfter: int(threshold) + (64 << 10), entered: entered, proceed: proceed}
			storage, err := CreateBodyStorageFromReader(reader, -1, int64(len(payload)))
			if err != nil {
				failures <- err
				return
			}
			results <- storage
		}()
	}

	// Let every body reach its pause, which is after its first write and before
	// any of them finishes, then check the ledger at the worst moment.
	for i := 0; i < bodies; i++ {
		<-entered
	}
	midFlight := GetDiskCacheStats()
	assert.LessOrEqual(t, midFlight.CurrentDiskUsageBytes-baseline.CurrentDiskUsageBytes, budget,
		"bodies still being written must share one budget")
	close(proceed)

	var storages []BodyStorage
	for i := 0; i < bodies; i++ {
		select {
		case storage := <-results:
			storages = append(storages, storage)
		case err := <-failures:
			t.Fatalf("an oversized body must fall back to memory, not fail: %v", err)
		}
	}

	afterCreate := GetDiskCacheStats()
	assert.LessOrEqual(t, afterCreate.CurrentDiskUsageBytes-baseline.CurrentDiskUsageBytes, budget,
		"concurrent spills must not overcommit the budget")

	for _, storage := range storages {
		stored, err := storage.Bytes()
		require.NoError(t, err)
		assert.Equal(t, payload, stored, "a body that fell back to memory must still hold every byte")
		require.NoError(t, storage.Close())
	}

	afterClose := GetDiskCacheStats()
	assert.Equal(t, baseline.CurrentDiskUsageBytes, afterClose.CurrentDiskUsageBytes,
		"every released body must hand its bytes back exactly once")
	assert.Equal(t, baseline.ActiveDiskFiles, afterClose.ActiveDiskFiles)
}

// pacedReader yields payload, then blocks at pauseAfter until proceed closes.
// entered receives one value at the pause, so a test can hold several readers
// there at once.
type pacedReader struct {
	payload    []byte
	pauseAfter int
	read       int
	entered    chan<- struct{}
	proceed    <-chan struct{}
}

func (r *pacedReader) Read(p []byte) (int, error) {
	if r.read >= len(r.payload) {
		return 0, io.EOF
	}
	if r.read >= r.pauseAfter && r.entered != nil {
		r.entered <- struct{}{}
		r.entered = nil
		<-r.proceed
	}
	limit := len(p)
	remaining := len(r.payload) - r.read
	if limit > remaining {
		limit = remaining
	}
	copy(p[:limit], r.payload[r.read:r.read+limit])
	r.read += limit
	return limit, nil
}

// A sync that rebuilds the usage from the files on disk must keep the room of a
// body that is still being written: that body has claimed bytes no file accounts
// for yet, and the next request must not be handed the same room twice.
func TestSyncDiskCacheStatsKeepsTheRoomOfAPendingSpill(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 8)
	baseline := GetDiskCacheStats()
	threshold := int64(thresholdMB) << 20
	reserve := threshold * 3

	// One body holds a claim that is not on disk, exactly the state a mid-write
	// spill is in.
	require.NoError(t, ReserveDiskCacheBytes(reserve))

	SyncDiskCacheStats()
	synced := GetDiskCacheStats()
	assert.GreaterOrEqual(t, synced.CurrentDiskUsageBytes-baseline.CurrentDiskUsageBytes, reserve,
		"a sync must not drop the room a body has claimed but not yet written")
	assert.False(t, IsDiskCacheAvailable(GetDiskCacheMaxSizeBytes()-reserve+1),
		"the claimed room must still count against the next request")

	// The claim never reached a file, so it leaves both counters: pending first,
	// then the usage it was part of. Leaving pending behind would follow every
	// later test in this package.
	SettleDiskCacheBytes(reserve)
	ReleaseDiskCacheBytes(reserve)
	assert.Equal(t, baseline.CurrentDiskUsageBytes, GetDiskCacheStats().CurrentDiskUsageBytes,
		"releasing the claim returns the ledger to where it was")
}

// diskStorage.Close is idempotent, and the accounting must not go negative when
// it is called twice: the claim is handed back on the first call only.
func TestDiskStorageCloseIsIdempotentForTheBudget(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 64)
	baseline := GetDiskCacheStats()

	payload := bytes.Repeat([]byte("i"), int(int64(thresholdMB)<<20)+1)
	storage, err := CreateBodyStorage(payload)
	require.NoError(t, err)
	require.True(t, storage.IsDisk())

	during := GetDiskCacheStats()
	assert.Equal(t, baseline.CurrentDiskUsageBytes+int64(len(payload)), during.CurrentDiskUsageBytes,
		"an open disk body holds exactly its own bytes")

	require.NoError(t, storage.Close())
	require.NoError(t, storage.Close())

	after := GetDiskCacheStats()
	assert.Equal(t, baseline.CurrentDiskUsageBytes, after.CurrentDiskUsageBytes,
		"a repeated Close must not release the bytes a second time")
	assert.Equal(t, baseline.ActiveDiskFiles, after.ActiveDiskFiles)
}
