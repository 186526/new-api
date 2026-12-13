package common

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newBodyReleaseContext(t *testing.T, payload []byte) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "http://example.com/v1/chat/completions", bytes.NewReader(payload))
	c.Request.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(payload)), nil
	}
	return c
}

func TestReleaseRequestBodyStorageClosesMemoryStorage(t *testing.T) {
	payload := []byte(`{"model":"test-model","input":"hello"}`)
	c := newBodyReleaseContext(t, payload)

	storage, err := GetBodyStorage(c)
	require.NoError(t, err)
	require.False(t, storage.IsDisk())
	memory := storage.(*memoryStorage)
	require.Len(t, memory.data, len(payload))
	assert.EqualValues(t, len(payload), GetRequestBodyBytes(c))

	ReleaseRequestBodyStorage(c)

	_, err = storage.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed, "the inbound body must be released")
	assert.Empty(t, memory.data, "closing a memory storage must drop the backing array")
	assert.Nil(t, memory.reader, "closing a memory storage must drop the reader over the backing array")
	assert.EqualValues(t, len(payload), memory.Size(), "the recorded size stays readable after the release")
	assert.EqualValues(t, len(payload), GetRequestBodyBytes(c), "request-size reporting must survive the release")
}

func TestReleaseRequestBodyStorageKeepsAnInstalledOutboundBody(t *testing.T) {
	payload := []byte(`{"model":"test-model","input":"hello"}`)
	c := newBodyReleaseContext(t, payload)

	inbound, err := GetBodyStorage(c)
	require.NoError(t, err)

	// A preprocessing pass installs its rewritten body under KeyBodyStorage for
	// the duration of the attempt. The release must not touch it.
	outbound, err := CreateBodyStorage([]byte(`{"model":"test-model","input":"rewritten"}`))
	require.NoError(t, err)
	defer outbound.Close()
	c.Set(KeyBodyStorage, outbound)

	ReleaseRequestBodyStorage(c)

	_, err = inbound.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed)
	kept, err := outbound.Bytes()
	require.NoError(t, err, "the installed outbound body outlives the client body")
	assert.Contains(t, string(kept), "rewritten")
	current, exists := c.Get(KeyBodyStorage)
	require.True(t, exists)
	assert.Equal(t, outbound, current)
}

func TestReleaseRequestBodyStorageIsIdempotent(t *testing.T) {
	payload := []byte(`{"model":"test-model","input":"hello"}`)
	c := newBodyReleaseContext(t, payload)

	storage, err := GetBodyStorage(c)
	require.NoError(t, err)
	before := GetDiskCacheStats().ActiveMemoryBuffers

	ReleaseRequestBodyStorage(c)
	ReleaseRequestBodyStorage(c)

	after := GetDiskCacheStats().ActiveMemoryBuffers
	assert.Equal(t, before-1, after, "a repeated release must not decrement twice")
	_, err = storage.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed)
}

func TestReleaseRequestBodyStorageSkippedWithoutInboundBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "http://example.com/v1/chat/completions", nil)
	before := GetDiskCacheStats().ActiveMemoryBuffers

	ReleaseRequestBodyStorage(c)

	assert.Equal(t, before, GetDiskCacheStats().ActiveMemoryBuffers)
	assert.EqualValues(t, 0, GetRequestBodyBytes(c))
}

func TestReleaseRequestBodyStorageClosesDiskStorage(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	cacheRoot := t.TempDir()
	SetDiskCacheConfig(DiskCacheConfig{Enabled: true, ThresholdMB: 1, MaxSizeMB: 64, Path: cacheRoot})

	payload := bytes.Repeat([]byte("a"), 2<<20)
	c := newBodyReleaseContext(t, payload)
	require.Positive(t, c.Request.ContentLength)

	baseline := GetDiskCacheStats()
	storage, err := GetBodyStorage(c)
	require.NoError(t, err)
	require.True(t, storage.IsDisk())

	during := GetDiskCacheStats()
	assert.Equal(t, baseline.ActiveDiskFiles+1, during.ActiveDiskFiles)
	entries, err := os.ReadDir(filepath.Join(cacheRoot, diskCacheDir))
	require.NoError(t, err)
	require.Len(t, entries, 1)

	ReleaseRequestBodyStorage(c)

	after := GetDiskCacheStats()
	assert.Equal(t, baseline.ActiveDiskFiles, after.ActiveDiskFiles)
	assert.Equal(t, baseline.CurrentDiskUsageBytes, after.CurrentDiskUsageBytes)
	entries, err = os.ReadDir(filepath.Join(cacheRoot, diskCacheDir))
	require.NoError(t, err)
	assert.Empty(t, entries, "the cache file must be unlinked with the storage")
	_, err = storage.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed)
}
