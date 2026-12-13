package common

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
