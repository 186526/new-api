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
	MarkDiskCacheFileCharged(filePath)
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

// A sweep takes a counted file's registry entry before it unlinks the file. The
// registry trim drops exactly the entries whose file is gone, and it can run
// concurrently with a sweep — every 512th counted mark reaches it, and a caller
// may run it at any time — so an entry left in the map while its file left the
// disk would let a trim landing in that window drop the counted flag, and the
// charge that pairs with the removal would be skipped. This pins the ordering:
// after the take the map already lacks the path, so a trim has nothing to drop,
// and the counted decision the take returned still settles the ledger.
func TestTakeDiskCacheFileForRemovalForgetsTheEntryBeforeTheUnlink(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 64)
	holdADiskBodyForTheLedger(t)

	size := int64(2 << 20)
	filePath, err := WriteDiskCacheFileString(DiskCacheTypeFile, string(bytes.Repeat([]byte("r"), int(size))))
	require.NoError(t, err)
	IncrementDiskFiles(size)
	MarkDiskCacheFileCharged(filePath)
	t.Cleanup(func() {
		if _, err := os.Stat(filePath); err == nil {
			os.Remove(filePath)
			forgetDiskCacheFile(filePath)
			DecrementDiskFiles(size)
		}
	})

	before := GetDiskCacheStats()

	counted, removable := takeDiskCacheFileForRemoval(filePath)
	require.True(t, counted, "the take must report the charge the ledger owes for the file")
	require.True(t, removable, "a cache file no one holds is removable")

	pruneDiskCacheRegistry()
	diskCacheRegistry.mu.Lock()
	_, stillRegistered := diskCacheRegistry.files[filePath]
	diskCacheRegistry.mu.Unlock()
	assert.False(t, stillRegistered, "a prune after the take must find nothing left to drop")

	require.NoError(t, os.Remove(filePath), "the take must not have removed the file itself")
	if counted {
		DecrementDiskFiles(size)
	}

	after := GetDiskCacheStats()
	assert.Equal(t, before.ActiveDiskFiles-1, after.ActiveDiskFiles,
		"a prune after the take must not cost the sweep its file count")
	assert.Equal(t, before.CurrentDiskUsageBytes-size, after.CurrentDiskUsageBytes,
		"a prune after the take must not cost the sweep its byte charge")
}

// The registry trim is the second reader of the map a sweep mutates. Every
// 512th counted mark runs it, and any caller may run it at any time, so a trim
// can land in the middle of a sweep. A trim drops every entry whose file is
// gone. If the sweep unlinked a counted file before taking its entry, a trim in
// that window would drop the counted flag, and the sweep would then find no
// entry and take the file for an unregistered leftover: it would charge nothing,
// and the file's count and bytes would stay in the ledger for the life of the
// process. This drives the real sweep with a trim looping the whole time, so the
// take-before-unlink ordering of CleanupOldDiskCacheFiles is pinned end to end.
func TestCleanupOldDiskCacheFilesKeepsTheChargeWhenAPruneRunsDuringTheSweep(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	holdADiskBodyForTheLedger(t)

	const files = 40
	const fileSize = int64(64 << 10)
	payload := string(bytes.Repeat([]byte("s"), int(fileSize)))
	baseline := GetDiskCacheStats()
	baselineFiles := cacheFileNames(t, cacheRoot)

	seeded := make([]string, 0, files)
	for i := 0; i < files; i++ {
		filePath, err := WriteDiskCacheFileString(DiskCacheTypeFile, payload)
		require.NoError(t, err)
		IncrementDiskFiles(fileSize)
		MarkDiskCacheFileCharged(filePath)
		seeded = append(seeded, filePath)
	}
	ageCacheFiles(t, cacheRoot)

	trimmed := make(chan struct{})
	stopTrimmer := make(chan struct{})
	trimmerDone := make(chan struct{})
	go func() {
		defer close(trimmerDone)
		pruneDiskCacheRegistry()
		close(trimmed)
		for {
			select {
			case <-stopTrimmer:
				return
			default:
				pruneDiskCacheRegistry()
			}
		}
	}()
	<-trimmed

	require.NoError(t, CleanupOldDiskCacheFiles(time.Hour))
	close(stopTrimmer)
	<-trimmerDone

	leftover := make([]string, 0, files)
	for _, filePath := range seeded {
		if _, err := os.Stat(filePath); !os.IsNotExist(err) {
			leftover = append(leftover, filepath.Base(filePath))
		}
	}
	assert.Empty(t, leftover, "a counted file past its age must be swept, but a trim during the sweep kept these")
	assert.ElementsMatch(t, baselineFiles, cacheFileNames(t, cacheRoot),
		"only the held fixture body's file may survive the sweep")

	after := GetDiskCacheStats()
	assert.Equal(t, baseline.ActiveDiskFiles, after.ActiveDiskFiles,
		"a trim during the sweep must not cost it a file count")
	assert.Equal(t, baseline.CurrentDiskUsageBytes, after.CurrentDiskUsageBytes,
		"a trim during the sweep must not cost it a byte charge")
}

// Two sweeps can run at once: the dashboard's clear-cache action is a button an
// admin can double-click or two sessions can press, and the startup sweep runs
// on its own. Each delete is a take of the registry entry followed by an unlink,
// so without serialisation the second sweep reaches a file the first has already
// taken: it finds no entry, treats the counted file as an unregistered leftover,
// unlinks it and charges nothing, and the first sweep's failed remove restores a
// counted mark for a file that is gone. The file disappears while its count and
// bytes stay in the ledger for the life of the process. Repeated rounds give the
// two sweeps every chance to overlap on a large batch of aged files; each round
// must leave the ledger exactly where it started.
func TestConcurrentCleanupOldDiskCacheFilesChargesEveryFileOnce(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	holdADiskBodyForTheLedger(t)

	const filesPerRound = 40
	const rounds = 25
	const fileSize = int64(64 << 10)
	payload := string(bytes.Repeat([]byte("z"), int(fileSize)))
	baseline := GetDiskCacheStats()
	baselineFiles := cacheFileNames(t, cacheRoot)

	for round := 0; round < rounds; round++ {
		for i := 0; i < filesPerRound; i++ {
			filePath, err := WriteDiskCacheFileString(DiskCacheTypeFile, payload)
			require.NoError(t, err)
			IncrementDiskFiles(fileSize)
			MarkDiskCacheFileCharged(filePath)
		}
		ageCacheFiles(t, cacheRoot)

		sweepErrs := make(chan error, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				sweepErrs <- CleanupOldDiskCacheFiles(time.Hour)
			}()
		}
		close(start)
		wg.Wait()
		close(sweepErrs)
		for err := range sweepErrs {
			require.NoError(t, err)
		}

		after := GetDiskCacheStats()
		if after.ActiveDiskFiles != baseline.ActiveDiskFiles ||
			after.CurrentDiskUsageBytes != baseline.CurrentDiskUsageBytes {
			t.Fatalf("round %d: two sweeps left the ledger at files %d usage %d, want files %d usage %d",
				round, after.ActiveDiskFiles, after.CurrentDiskUsageBytes,
				baseline.ActiveDiskFiles, baseline.CurrentDiskUsageBytes)
		}
		assert.ElementsMatch(t, baselineFiles, cacheFileNames(t, cacheRoot),
			"round %d: every aged file must be swept and the held fixture file left alone", round)
	}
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

// registerDiskCacheRegistryEntry puts an entry into the registry directly, so a
// test can describe a state — a counted file that is already gone, a held path —
// without driving the whole write path to produce it.
func registerDiskCacheRegistryEntry(t *testing.T, filePath string, entry *diskCacheRegistryEntry) {
	t.Helper()
	diskCacheRegistry.mu.Lock()
	diskCacheRegistry.files[filePath] = entry
	diskCacheRegistry.mu.Unlock()
	t.Cleanup(func() { forgetDiskCacheFile(filePath) })
}

// registryEntriesSeen reports which of paths the registry still holds.
func registryEntriesSeen(t *testing.T, paths ...string) map[string]bool {
	t.Helper()
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	seen := make(map[string]bool, len(paths))
	for _, filePath := range paths {
		_, seen[filePath] = diskCacheRegistry.files[filePath]
	}
	return seen
}

// The registry trim decides a delete from a stat that runs without the registry
// lock, so the map can change under it. Three outcomes pin the decision: an
// entry whose file exists survives, an entry whose file is gone is dropped, and
// an entry a writer registered while the stat pass was unlocked survives even
// when the path was a delete candidate. The rewrite this test guards is what
// keeps the lock out of the stat pass; the last case is the one the unlocked
// window adds.
func TestPruneDiskCacheRegistryDropsOnlyGoneUnheldEntries(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	dir := filepath.Join(cacheRoot, diskCacheDir)
	require.NoError(t, os.MkdirAll(dir, 0755))

	present := filepath.Join(dir, "present.tmp")
	require.NoError(t, os.WriteFile(present, []byte("present"), 0600))
	registerDiskCacheRegistryEntry(t, present, &diskCacheRegistryEntry{counted: true})

	absent := filepath.Join(dir, "absent.tmp")
	registerDiskCacheRegistryEntry(t, absent, &diskCacheRegistryEntry{counted: true})

	heldGone := filepath.Join(dir, "held-gone.tmp")
	registerDiskCacheRegistryEntry(t, heldGone, &diskCacheRegistryEntry{held: true, counted: true})

	pruneDiskCacheRegistry()

	seen := registryEntriesSeen(t, present, absent, heldGone)
	assert.True(t, seen[present], "an entry whose file exists must survive the trim")
	assert.False(t, seen[absent], "an entry whose file is gone must be dropped")
	assert.True(t, seen[heldGone], "a held entry is not the trim's to drop, even with no file on disk")

	// The unlocked window: the entry is a delete candidate when the snapshot and
	// the stat run, and a writer registers a new held entry for the same path
	// before the deletes are applied. The stale candidate must not take the new
	// entry with it.
	raced := filepath.Join(dir, "raced.tmp")
	original := &diskCacheRegistryEntry{counted: true}
	registerDiskCacheRegistryEntry(t, raced, original)

	candidates := snapshotUnheldDiskCacheFiles()
	gone := diskCacheFilesGone(candidates)
	require.Contains(t, gone, prunableDiskCacheFile{filePath: raced, entry: original},
		"the missing file must reach the delete phase as a candidate")

	require.NoError(t, os.WriteFile(raced, []byte("written while the stat pass ran"), 0600))
	replacement := &diskCacheRegistryEntry{held: true}
	registerDiskCacheRegistryEntry(t, raced, replacement)

	forgetPrunedDiskCacheFiles(gone)

	assert.True(t, registryEntriesSeen(t, raced)[raced],
		"an entry registered during the stat pass must survive the stale delete")
	diskCacheRegistry.mu.Lock()
	current := diskCacheRegistry.files[raced]
	diskCacheRegistry.mu.Unlock()
	assert.Same(t, replacement, current,
		"the delete must only apply to the very entry that was stat'ed")
}

// WriteDiskCacheFile hands its file to a caller that charges the ledger only
// after the write returns. Until that charge the file must be untouchable: a
// sweep with maxAge == 0 — which makes every file old enough — must skip it, so
// the caller cannot charge bytes for a file the sweep already unlinked. After
// the caller charges through IncrementDiskFiles and drops the hold with
// MarkDiskCacheFileCharged, a sweep past every file's age deletes it and hands
// the ledger back exactly once.
func TestWriteDiskCacheFileKeepsTheFileUntilTheCallerChargesIt(t *testing.T) {
	const thresholdMB = 1
	useBodyStorageCacheConfig(t, thresholdMB, 64)
	holdADiskBodyForTheLedger(t)

	size := int64(1 << 20)
	filePath, err := WriteDiskCacheFileString(DiskCacheTypeFile, string(bytes.Repeat([]byte("h"), int(size))))
	require.NoError(t, err)

	before := GetDiskCacheStats()
	require.NoError(t, CleanupOldDiskCacheFiles(0))
	_, err = os.Stat(filePath)
	require.NoError(t, err, "a file written but not yet charged must survive a sweep with maxAge 0")
	uncharged := GetDiskCacheStats()
	assert.Equal(t, before.ActiveDiskFiles, uncharged.ActiveDiskFiles,
		"a skipped uncharged file must not be uncounted")
	assert.Equal(t, before.CurrentDiskUsageBytes, uncharged.CurrentDiskUsageBytes,
		"a skipped uncharged file must not hand bytes back")

	// The file-service handoff: charge the ledger, then hand the hold back.
	IncrementDiskFiles(size)
	MarkDiskCacheFileCharged(filePath)
	charged := GetDiskCacheStats()
	assert.Equal(t, before.ActiveDiskFiles+1, charged.ActiveDiskFiles)
	assert.Equal(t, before.CurrentDiskUsageBytes+size, charged.CurrentDiskUsageBytes)

	// An age in the past makes every file old enough, so the charged file is the
	// sweep's to take — while the held fixture body is skipped.
	require.NoError(t, CleanupOldDiskCacheFiles(-time.Second))
	_, err = os.Stat(filePath)
	assert.True(t, os.IsNotExist(err), "a charged file past its age must be swept")

	after := GetDiskCacheStats()
	assert.Equal(t, before.ActiveDiskFiles, after.ActiveDiskFiles,
		"a swept charged file must be uncounted exactly once")
	assert.Equal(t, before.CurrentDiskUsageBytes, after.CurrentDiskUsageBytes,
		"a swept charged file must hand its bytes back exactly once")
}

// markDiskCacheFileCounted used to run the registry trim inside its own critical
// section, holding the registry lock across a full-map os.Stat. The trim now
// runs after the unlock, but every diskCacheRegistryPruneEvery-th mark must
// still reach it. The counter is reset under the lock so the boundary is
// observed exactly once, at the mark the constant names.
func TestMarkDiskCacheFileCountedTrimsEveryPrunePeriodMarks(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	dir := filepath.Join(cacheRoot, diskCacheDir)

	gone := filepath.Join(dir, "gone.tmp")
	registerDiskCacheRegistryEntry(t, gone, &diskCacheRegistryEntry{counted: true})

	diskCacheRegistry.mu.Lock()
	diskCacheRegistry.marked = 0
	diskCacheRegistry.mu.Unlock()

	marked := func(i int) string {
		return filepath.Join(dir, fmt.Sprintf("marked-%d.tmp", i))
	}
	for i := 0; i < diskCacheRegistryPruneEvery-1; i++ {
		markDiskCacheFileCounted(marked(i))
	}
	assert.True(t, registryEntriesSeen(t, gone)[gone],
		"no trim may run before the prune period is reached")

	markDiskCacheFileCounted(marked(diskCacheRegistryPruneEvery - 1))

	assert.False(t, registryEntriesSeen(t, gone)[gone],
		"the mark that completes the prune period must run the trim")
	for i := 0; i < diskCacheRegistryPruneEvery; i++ {
		forgetDiskCacheFile(marked(i))
	}
}

// ResetDiskCacheUsage runs after the dashboard's clear-cache action and must
// rebuild the ledger from what is still on disk, not mask the usage to zero: the
// held body's file and bytes are still there, so the ledger has to keep them.
func TestResetDiskCacheUsageRebuildsFromTheFilesOnDisk(t *testing.T) {
	const thresholdMB = 1
	cacheRoot := useBodyStorageCacheConfig(t, thresholdMB, 64)
	holdADiskBodyForTheLedger(t)

	fileCount, totalSize, err := GetDiskCacheInfo()
	require.NoError(t, err)
	require.Equal(t, 1, fileCount, "the fixture holds exactly one cache file")
	require.Positive(t, totalSize)

	ResetDiskCacheUsage()

	after := GetDiskCacheStats()
	assert.EqualValues(t, fileCount, after.ActiveDiskFiles,
		"a reset must keep the file the held body still owns")
	assert.Equal(t, totalSize, after.CurrentDiskUsageBytes,
		"a reset must rebuild the usage from the files on disk")
	assert.Len(t, cacheFileNames(t, cacheRoot), 1)
}
