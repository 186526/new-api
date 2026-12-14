package common

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ageCacheFiles moves every cache file's modification time into the past so a
// cleanup with a short maxAge sees them as idle.
func ageCacheFiles(t *testing.T, cacheRoot string) {
	t.Helper()
	dir := filepath.Join(cacheRoot, diskCacheDir)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	require.NoError(t, err)
	old := time.Now().Add(-time.Hour)
	for _, entry := range entries {
		require.NoError(t, os.Chtimes(filepath.Join(dir, entry.Name()), old, old))
	}
}

// cacheFileNames lists the files a cache directory holds right now.
func cacheFileNames(t *testing.T, cacheRoot string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(cacheRoot, diskCacheDir))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// A body still being written is reachable by both cleanup call sites: the
// five-minute sweep at startup and the ten-minute clear-cache action. Removing
// its file would truncate the body, break NewReader, and make the storage's
// Close charge the ledger for bytes cleanup already charged. The file must
// survive the sweep and the body must still be complete afterwards.
func TestCleanupOldDiskCacheFilesLeavesABodyStillBeingWritten(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	threshold := int64(thresholdMB) << 20
	payload := bytes.Repeat([]byte("p"), int(threshold*3))
	baseline := GetDiskCacheStats()

	entered := make(chan struct{}, 1)
	proceed := make(chan struct{})
	reader := &pacedReader{
		payload:    payload,
		pauseAfter: int(threshold) + 64<<10,
		entered:    entered,
		proceed:    proceed,
	}

	type result struct {
		storage BodyStorage
		err     error
	}
	created := make(chan result, 1)
	go func() {
		storage, err := CreateBodyStorageFromReader(reader, -1, int64(len(payload)))
		created <- result{storage: storage, err: err}
	}()

	<-entered
	ageCacheFiles(t, cacheRoot)
	before := GetDiskCacheStats()
	require.Len(t, cacheFileNames(t, cacheRoot), 1, "the body owns one partial cache file")

	require.NoError(t, CleanupOldDiskCacheFiles(time.Minute))

	assert.Len(t, cacheFileNames(t, cacheRoot), 1, "a cache file a body is still writing must survive the sweep")
	afterSweep := GetDiskCacheStats()
	assert.Equal(t, before.CurrentDiskUsageBytes, afterSweep.CurrentDiskUsageBytes,
		"a skipped file must not hand its bytes back to the ledger")
	assert.Equal(t, before.ActiveDiskFiles, afterSweep.ActiveDiskFiles)

	close(proceed)
	outcome := <-created
	require.NoError(t, outcome.err)
	storage := outcome.storage
	t.Cleanup(func() { storage.Close() })
	require.True(t, storage.IsDisk())

	stored, err := storage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, payload, stored, "the body must still hold every byte the sweep did not take")

	replay, err := storage.NewReader()
	require.NoError(t, err, "a replay must still open the file the sweep left alone")
	replayed, err := func() ([]byte, error) {
		defer replay.Close()
		return io.ReadAll(replay)
	}()
	require.NoError(t, err)
	assert.Equal(t, payload, replayed)

	openStats := GetDiskCacheStats()
	assert.Equal(t, baseline.ActiveDiskFiles+1, openStats.ActiveDiskFiles)
	assert.GreaterOrEqual(t, openStats.CurrentDiskUsageBytes-baseline.CurrentDiskUsageBytes, int64(len(payload)))

	require.NoError(t, storage.Close())
	closed := GetDiskCacheStats()
	assert.Equal(t, baseline.ActiveDiskFiles, closed.ActiveDiskFiles, "Close must charge the count exactly once")
	assert.Equal(t, baseline.CurrentDiskUsageBytes, closed.CurrentDiskUsageBytes,
		"Close must hand back exactly the bytes the body claimed, not a second time")
	assert.Empty(t, cacheFileNames(t, cacheRoot))
}

// holdADiskBodyForTheLedger opens a body on disk and keeps it open, so the
// counters this test asserts on are above zero. A ledger at zero clamps every
// decrement, which would make a missing guard look correct.
func holdADiskBodyForTheLedger(t *testing.T) {
	t.Helper()
	fixture := bytes.Repeat([]byte("f"), (1<<20)+4096)
	body, err := CreateBodyStorage(fixture)
	require.NoError(t, err)
	require.True(t, body.IsDisk(), "the fixture must hold a live cache file")
	t.Cleanup(func() { body.Close() })
}

// A cache file with no ledger entry is what a crash or a kill leaves behind.
// The sweep must delete it — nobody will ever close it — but it must not
// subtract its size from the ledger, because those bytes were never added.
func TestCleanupOldDiskCacheFilesRemovesAnUncountedFileWithoutChargingTheLedger(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	holdADiskBodyForTheLedger(t)

	filePath, file, err := CreateDiskCacheFile(DiskCacheTypeBody)
	require.NoError(t, err)
	_, err = file.Write(bytes.Repeat([]byte("u"), 4096))
	require.NoError(t, err)
	require.NoError(t, file.Close())
	forgetDiskCacheFile(filePath)

	before := GetDiskCacheStats()
	require.Positive(t, before.ActiveDiskFiles, "the fixture must keep the ledger above zero")
	entry, err := os.Stat(filePath)
	require.NoError(t, err)
	require.Positive(t, entry.Size())

	ageCacheFiles(t, cacheRoot)
	require.NoError(t, CleanupOldDiskCacheFiles(time.Hour))

	_, err = os.Stat(filePath)
	assert.True(t, os.IsNotExist(err), "an orphaned cache file must be swept")
	after := GetDiskCacheStats()
	assert.Equal(t, before.ActiveDiskFiles, after.ActiveDiskFiles,
		"a file the ledger never counted must not be uncounted")
	assert.Equal(t, before.CurrentDiskUsageBytes, after.CurrentDiskUsageBytes,
		"a file the ledger never counted must not hand bytes back")
}

// A completed cache file the ledger has counted is exactly what the sweep is
// for: it deletes the file and pairs that with one DecrementDiskFiles, so the
// counters follow the disk.
func TestCleanupOldDiskCacheFilesChargesACountedFileOnce(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	holdADiskBodyForTheLedger(t)

	// The file-cache path of service/file_service.go: write, then record.
	size := int64(3 << 20)
	filePath, err := WriteDiskCacheFileString(DiskCacheTypeFile, string(bytes.Repeat([]byte("c"), int(size))))
	require.NoError(t, err)
	IncrementDiskFiles(size)
	t.Cleanup(func() {
		if _, err := os.Stat(filePath); err == nil {
			os.Remove(filePath)
			forgetDiskCacheFile(filePath)
			DecrementDiskFiles(size)
		}
	})

	before := GetDiskCacheStats()
	ageCacheFiles(t, cacheRoot)
	require.NoError(t, CleanupOldDiskCacheFiles(time.Hour))

	_, err = os.Stat(filePath)
	assert.True(t, os.IsNotExist(err), "a counted file past its age must be swept")
	after := GetDiskCacheStats()
	assert.Equal(t, before.ActiveDiskFiles-1, after.ActiveDiskFiles)
	assert.Equal(t, before.CurrentDiskUsageBytes-size, after.CurrentDiskUsageBytes)

	require.NoError(t, CleanupOldDiskCacheFiles(time.Hour))
	repeated := GetDiskCacheStats()
	assert.Equal(t, after.ActiveDiskFiles, repeated.ActiveDiskFiles,
		"a second sweep must not charge the already removed file again")
	assert.Equal(t, after.CurrentDiskUsageBytes, repeated.CurrentDiskUsageBytes)
}

// A sweep deletes a counted file and then charges the ledger for it. The prune
// that runs at the tail of every other sweep, and every 512th counted mark,
// deletes exactly the entries whose file is gone — so if the sweep left the
// counted entry in the registry while the file was already unlinked, a prune
// landing in that window would drop the mark, the charge would be skipped, and
// the file's bytes would stay in the ledger with no file behind them for the
// life of the process. The hook places the prune in that exact window: the
// sweep must have taken the entry before it unlinked the file, so there is
// nothing left for the prune to take.
func TestCleanupOldDiskCacheFilesKeepsTheChargeWhenAPruneLandsAfterTheRemove(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	holdADiskBodyForTheLedger(t)

	size := int64(2 << 20)
	filePath, err := WriteDiskCacheFileString(DiskCacheTypeFile, string(bytes.Repeat([]byte("r"), int(size))))
	require.NoError(t, err)
	IncrementDiskFiles(size)
	t.Cleanup(func() {
		if _, err := os.Stat(filePath); err == nil {
			os.Remove(filePath)
			forgetDiskCacheFile(filePath)
			DecrementDiskFiles(size)
		}
	})

	before := GetDiskCacheStats()
	ageCacheFiles(t, cacheRoot)

	pruned := false
	afterDiskCacheSweepRemove = func(swept string) {
		pruned = true
		require.Equal(t, filePath, swept)
		_, statErr := os.Stat(swept)
		assert.True(t, os.IsNotExist(statErr), "the hook must run after the file is gone")
		pruneDiskCacheRegistry()
	}
	t.Cleanup(func() { afterDiskCacheSweepRemove = nil })

	require.NoError(t, CleanupOldDiskCacheFiles(time.Hour))
	require.True(t, pruned, "the sweep must have reached the counted file")

	after := GetDiskCacheStats()
	assert.Equal(t, before.ActiveDiskFiles-1, after.ActiveDiskFiles,
		"a prune after the remove must not cost the sweep its file count")
	assert.Equal(t, before.CurrentDiskUsageBytes-size, after.CurrentDiskUsageBytes,
		"a prune after the remove must not cost the sweep its byte charge")
	assert.NotContains(t, diskCacheRegistry.files, filePath)
}

// RemoveDiskCacheFile is the exported removal helper. When the remove fails the
// file is still there, so its counted entry has to survive: forgetting it would
// make a later sweep treat the file as an uncounted leftover and delete it
// without handing the bytes back.
func TestRemoveDiskCacheFileKeepsTheEntryWhenTheRemoveFails(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)

	// A missing path is the portable way to make os.Remove fail.
	missing := filepath.Join(cacheRoot, diskCacheDir, "already-gone.tmp")
	diskCacheRegistry.mu.Lock()
	diskCacheRegistry.files[missing] = &diskCacheRegistryEntry{counted: true}
	diskCacheRegistry.mu.Unlock()
	t.Cleanup(func() { forgetDiskCacheFile(missing) })

	err := RemoveDiskCacheFile(missing)
	require.Error(t, err, "removing a path that does not exist must fail")

	diskCacheRegistry.mu.Lock()
	entry := diskCacheRegistry.files[missing]
	diskCacheRegistry.mu.Unlock()
	require.NotNil(t, entry, "a failed remove must leave the registry entry in place")
	assert.True(t, entry.counted, "a failed remove must keep the counted mark")
}

// A sync that rebuilds the counters runs while requests keep reserving.
// ReserveDiskCacheBytes raises the usage before it raises pending, so at every
// instant the usage covers pending; a sync must not publish a usage below the
// pending it just read, because that hands the same room to two bodies. The
// loop reserves in small steps while a second goroutine syncs, so the two-step
// read-then-store loses a claim as soon as the reserval lands between them.
func TestSyncDiskCacheStatsNeverDropsAConcurrentReservation(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 4096)
	const claimSize = 4096
	const claims = 20000

	var wg sync.WaitGroup
	var stop atomic.Bool
	violations := make(chan string, 1)
	report := func(message string) {
		select {
		case violations <- message:
		default:
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			SyncDiskCacheStats()
			// Pending first: it only grows with a reserve, and the usage rises
			// before it, so a usage read afterwards must cover it.
			pending := atomic.LoadInt64(&pendingDiskCacheBytes)
			usage := atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes)
			if usage < pending {
				report(fmt.Sprintf("a sync published usage %d below pending %d", usage, pending))
				return
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < claims; i++ {
			if err := ReserveDiskCacheBytes(claimSize); err != nil {
				report(fmt.Sprintf("reserve %d failed: %v", i, err))
				break
			}
			pending := atomic.LoadInt64(&pendingDiskCacheBytes)
			usage := atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes)
			if usage < pending {
				report(fmt.Sprintf("the ledger holds usage %d below pending %d", usage, pending))
				break
			}
		}
		stop.Store(true)
	}()
	wg.Wait()
	close(violations)
	for message := range violations {
		t.Fatal(message)
	}

	assert.GreaterOrEqual(t, atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes),
		atomic.LoadInt64(&pendingDiskCacheBytes),
		"the ledger must still hold every pending byte after the last sync")

	// Hand every claim back: first out of pending, then out of the usage it is
	// part of. The two steps keep the usage at or above pending throughout.
	for i := 0; i < claims; i++ {
		SettleDiskCacheBytes(claimSize)
		ReleaseDiskCacheBytes(claimSize)
	}
	assert.GreaterOrEqual(t, atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes),
		atomic.LoadInt64(&pendingDiskCacheBytes))
}

// ResetDiskCacheUsage is the other writer of the same counters. It runs after a
// clear-cache action while bodies may still be reserving, and must keep every
// one of those claims too.
func TestResetDiskCacheUsageKeepsAConcurrentReservation(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 4096)
	const claimSize = 4096
	const claims = 20000

	var wg sync.WaitGroup
	var stop atomic.Bool
	violations := make(chan string, 1)
	report := func(message string) {
		select {
		case violations <- message:
		default:
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			ResetDiskCacheUsage()
			pending := atomic.LoadInt64(&pendingDiskCacheBytes)
			usage := atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes)
			if usage < pending {
				report(fmt.Sprintf("a reset published usage %d below pending %d", usage, pending))
				return
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < claims; i++ {
			if err := ReserveDiskCacheBytes(claimSize); err != nil {
				report(fmt.Sprintf("reserve %d failed: %v", i, err))
				break
			}
		}
		stop.Store(true)
	}()
	wg.Wait()
	close(violations)
	for message := range violations {
		t.Fatal(message)
	}

	for i := 0; i < claims; i++ {
		SettleDiskCacheBytes(claimSize)
		ReleaseDiskCacheBytes(claimSize)
	}
	assert.Zero(t, atomic.LoadInt64(&pendingDiskCacheBytes),
		"the claims this test made must leave nothing in pending")
	assert.GreaterOrEqual(t, atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes),
		atomic.LoadInt64(&pendingDiskCacheBytes))
}
