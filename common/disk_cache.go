package common

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

// DiskCacheType 磁盘缓存类型
type DiskCacheType string

const (
	DiskCacheTypeBody DiskCacheType = "body" // 请求体缓存
	DiskCacheTypeFile DiskCacheType = "file" // 文件数据缓存
)

// 统一的缓存目录名
const diskCacheDir = "new-api-body-cache"

// GetDiskCacheDir 获取统一的磁盘缓存目录
// 注意：每次调用都会重新计算，以响应配置变化
func GetDiskCacheDir() string {
	cachePath := GetDiskCachePath()
	if cachePath == "" {
		cachePath = os.TempDir()
	}
	return filepath.Join(cachePath, diskCacheDir)
}

// EnsureDiskCacheDir 确保缓存目录存在
func EnsureDiskCacheDir() error {
	dir := GetDiskCacheDir()
	return os.MkdirAll(dir, 0755)
}

// diskCacheRegistry records the cache files a caller still holds and the ones
// the ledger has already counted.
//
// CleanupOldDiskCacheFiles runs from a startup task and from the dashboard's
// clear-cache action, so it can reach a file a body is still writing or a
// response still replays. Removing such a file truncates the writer and leaves
// the owner's Close to charge the ledger a second time, so a held path is never
// swept. The counted flag is the other half: only a file that went through
// CountDiskCacheFile has an entry in the ledger, and only such a file may hand
// its bytes back on removal. A file left behind by a crash is removed without
// touching the counters.
//
// marked counts the files marked counted since the last trim. The cache entries
// in service/file_service.go unlink their file themselves, so their entries
// would otherwise stay until the next sweep; a server that runs for months
// without one would keep one map entry per file it ever wrote. Trimming every
// diskCacheRegistryPruneEvery marks bounds that.
var diskCacheRegistry = struct {
	mu     sync.Mutex
	files  map[string]*diskCacheRegistryEntry
	marked int
}{files: make(map[string]*diskCacheRegistryEntry)}

const diskCacheRegistryPruneEvery = 512

type diskCacheRegistryEntry struct {
	held    bool
	counted bool
}

// diskCacheEntryLocked returns the registry entry for filePath, creating it on
// first use. diskCacheRegistry.mu must be held.
func diskCacheEntryLocked(filePath string) *diskCacheRegistryEntry {
	entry := diskCacheRegistry.files[filePath]
	if entry == nil {
		entry = &diskCacheRegistryEntry{}
		diskCacheRegistry.files[filePath] = entry
	}
	return entry
}

// recordCountedMarkLocked bumps the counted-mark counter and reports whether the
// periodic trim is due. diskCacheRegistry.mu must be held. The caller runs the
// trim after releasing the lock: the trim stats every prunable file on disk, and
// that pass must not happen under the registry lock.
func recordCountedMarkLocked() (trimDue bool) {
	diskCacheRegistry.marked++
	if diskCacheRegistry.marked < diskCacheRegistryPruneEvery {
		return false
	}
	diskCacheRegistry.marked = 0
	return true
}

// holdDiskCacheFile marks a freshly created cache file as held. The creator
// releases the mark once the file stops being in use, or forgets the entry when
// it removes the file itself.
func holdDiskCacheFile(filePath string) {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	diskCacheEntryLocked(filePath).held = true
}

// markDiskCacheFileCounted records that CountDiskCacheFile accounted for this
// file, so a later removal has to pair it with DecrementDiskFiles.
func markDiskCacheFileCounted(filePath string) {
	diskCacheRegistry.mu.Lock()
	diskCacheEntryLocked(filePath).counted = true
	trim := recordCountedMarkLocked()
	diskCacheRegistry.mu.Unlock()
	if trim {
		pruneDiskCacheRegistry()
	}
}

// MarkDiskCacheFileCharged records that the caller has charged the ledger for a
// file WriteDiskCacheFile created, and drops the hold that kept the sweep away
// from it.
//
// WriteDiskCacheFile returns the file still held, because the caller runs
// IncrementDiskFiles only after the write returns. A sweep that ran in that
// window would find the file removable before the ledger took its bytes: it
// would unlink it, charge nothing, and the caller's charge would then describe a
// file that no longer exists. The counted mark and the dropped hold land in one
// critical section, so the file becomes removable exactly when the ledger
// accounts for it.
func MarkDiskCacheFileCharged(filePath string) {
	diskCacheRegistry.mu.Lock()
	entry := diskCacheEntryLocked(filePath)
	entry.counted = true
	entry.held = false
	trim := recordCountedMarkLocked()
	diskCacheRegistry.mu.Unlock()
	if trim {
		pruneDiskCacheRegistry()
	}
}

// WriteDiskCacheFile 写入数据到磁盘缓存文件
// 返回文件路径
//
// The returned file stays held in the registry: the caller charges the ledger
// with IncrementDiskFiles only after this function returns, so a sweep that ran
// in the window would otherwise find the file removable before the ledger
// accounted for it. The caller ends the handoff with MarkDiskCacheFileCharged
// once the charge is done.
func WriteDiskCacheFile(cacheType DiskCacheType, data []byte) (string, error) {
	filePath, file, err := CreateDiskCacheFile(cacheType)
	if err != nil {
		return "", err
	}

	_, err = file.Write(data)
	if err != nil {
		file.Close()
		os.Remove(filePath)
		forgetDiskCacheFile(filePath)
		return "", fmt.Errorf("failed to write cache file: %w", err)
	}

	if err := file.Close(); err != nil {
		os.Remove(filePath)
		forgetDiskCacheFile(filePath)
		return "", fmt.Errorf("failed to close cache file: %w", err)
	}

	return filePath, nil
}

// forgetDiskCacheFile removes the entry for a path its owner has deleted. The
// ledger is untouched; the owner has already settled it.
func forgetDiskCacheFile(filePath string) {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	delete(diskCacheRegistry.files, filePath)
}

// takeDiskCacheFileForRemoval drops the entry of a path the sweep may delete and
// reports whether the ledger owes that file a DecrementDiskFiles.
//
// The entry has to leave the registry before the file leaves the disk. An entry
// left in place between the unlink and the charge describes a counted file that
// no longer exists, which is exactly the shape pruneDiskCacheRegistry drops, and
// a prune landing in that window — the periodic trim from every 512th counted
// mark, or one a caller runs while this sweep deletes — would take the counted
// flag with it, leaving the file's bytes and file count charged for the life of
// the process. The flag is therefore handed to the caller before
// os.Remove runs. A second sweep cannot open a second window: diskCacheSweepMu
// lets only one sweep run at a time.
//
// removable is false when some caller still holds the file: removing it would
// truncate the writer and make its owner charge the ledger a second time.
func takeDiskCacheFileForRemoval(filePath string) (counted, removable bool) {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	entry := diskCacheRegistry.files[filePath]
	if entry == nil {
		return false, true
	}
	if entry.held {
		return false, false
	}
	delete(diskCacheRegistry.files, filePath)
	return entry.counted, true
}

// restoreCountedDiskCacheFile puts the counted mark back after a removal that
// failed and left the file on disk. Without the mark a later sweep would delete
// the file as if it had never been counted, and its bytes would stay charged
// with no file behind them.
func restoreCountedDiskCacheFile(filePath string) {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	entry := diskCacheRegistry.files[filePath]
	if entry == nil {
		entry = &diskCacheRegistryEntry{}
		diskCacheRegistry.files[filePath] = entry
	}
	entry.counted = true
}

// diskCacheSweepMu serialises CleanupOldDiskCacheFiles against itself.
//
// The dashboard's clear-cache action and the startup sweep call the same
// function with no coordination, so two sweeps can read the same directory
// listing. Each delete is a take of the registry entry followed by os.Remove. If
// two sweeps reached one file, the second would find no entry and treat the
// counted file as an unregistered leftover: it would unlink it and charge
// nothing, while the first sweep's failed remove restores a counted mark for a
// file that is gone. The file would disappear with its count and bytes charged
// for the life of the process. Holding this mutex for a whole sweep makes the
// delete sequence single-threaded, so the missing entry really does mean an
// unregistered leftover. It is separate from diskCacheRegistry.mu, which stays
// held only for the short registry updates.
var diskCacheSweepMu sync.Mutex

// pruneDiskCacheRegistry drops entries whose file no longer exists. Cache
// entries in service/file_service.go remove their file directly, so without
// this the counted entry would stay for the rest of the process. Existence is
// re-checked rather than taken from any earlier directory listing, because a
// file written after that listing is not in it.
func pruneDiskCacheRegistry() {
	forgetPrunedDiskCacheFiles(diskCacheFilesGone(snapshotUnheldDiskCacheFiles()))
}

// prunableDiskCacheFile is one registry entry an unlocked stat pass may drop,
// together with the entry pointer seen when it was snapshotted.
type prunableDiskCacheFile struct {
	filePath string
	entry    *diskCacheRegistryEntry
}

// snapshotUnheldDiskCacheFiles lists the entries the trim may consider. It takes
// the registry lock only for the walk itself, so the stat pass below never holds
// it: the trim fires from every 512th counted mark, and holding the lock across
// a full-map os.Stat would stall every body being written for that pass.
func snapshotUnheldDiskCacheFiles() []prunableDiskCacheFile {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	candidates := make([]prunableDiskCacheFile, 0, len(diskCacheRegistry.files))
	for filePath, entry := range diskCacheRegistry.files {
		if entry.held {
			continue
		}
		candidates = append(candidates, prunableDiskCacheFile{filePath: filePath, entry: entry})
	}
	return candidates
}

// diskCacheFilesGone stats each candidate with the registry lock released and
// returns the ones whose file is not on disk. A stat that fails for any reason
// other than absence leaves the entry alone.
func diskCacheFilesGone(candidates []prunableDiskCacheFile) []prunableDiskCacheFile {
	gone := candidates[:0]
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate.filePath); os.IsNotExist(err) {
			gone = append(gone, candidate)
		}
	}
	return gone
}

// forgetPrunedDiskCacheFiles drops the entries whose file is gone. The lock is
// held again only for these deletes, and each delete is applied only to the very
// entry that was snapshotted and stat'ed, and only while it is still un-held.
// The path may have been forgotten, held again, or re-registered as a new entry
// while the stat pass ran; none of those may be dropped, because the entry that
// was found missing on disk no longer describes what the map holds.
func forgetPrunedDiskCacheFiles(gone []prunableDiskCacheFile) {
	if len(gone) == 0 {
		return
	}
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	for _, candidate := range gone {
		entry := diskCacheRegistry.files[candidate.filePath]
		if entry == nil || entry.held || entry != candidate.entry {
			continue
		}
		delete(diskCacheRegistry.files, candidate.filePath)
	}
}

// CreateDiskCacheFile 创建磁盘缓存文件
// cacheType: 缓存类型（body/file）
// 返回文件路径和文件句柄
func CreateDiskCacheFile(cacheType DiskCacheType) (string, *os.File, error) {
	if err := EnsureDiskCacheDir(); err != nil {
		return "", nil, fmt.Errorf("failed to create cache directory: %w", err)
	}

	dir := GetDiskCacheDir()
	filename := fmt.Sprintf("%s-%s-%d.tmp", cacheType, uuid.New().String()[:8], time.Now().UnixNano())
	filePath := filepath.Join(dir, filename)

	file, err := os.OpenFile(filePath, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		return "", nil, fmt.Errorf("failed to create cache file: %w", err)
	}

	holdDiskCacheFile(filePath)
	return filePath, file, nil
}

// WriteDiskCacheFileString 写入字符串到磁盘缓存文件
func WriteDiskCacheFileString(cacheType DiskCacheType, data string) (string, error) {
	return WriteDiskCacheFile(cacheType, []byte(data))
}

// ReadDiskCacheFile 读取磁盘缓存文件
func ReadDiskCacheFile(filePath string) ([]byte, error) {
	return os.ReadFile(filePath)
}

// ReadDiskCacheFileString 读取磁盘缓存文件为字符串
func ReadDiskCacheFileString(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// RemoveDiskCacheFile 删除磁盘缓存文件
//
// 删除成功的文件同时丢弃登记；删除失败时文件还在，登记必须原样保留，否则下一次
// 清理会把它当作从未记账的残留文件，只删文件、不扣账。
func RemoveDiskCacheFile(filePath string) error {
	if err := os.Remove(filePath); err != nil {
		return err
	}
	forgetDiskCacheFile(filePath)
	return nil
}

// CleanupOldDiskCacheFiles 清理旧的缓存文件
// maxAge: 文件最大存活时间
//
// 只清理真正闲置的文件：仍在写入或仍被持有的路径跳过。删除成功的文件只有在
// 已经记账（CountDiskCacheFile 或 IncrementDiskFiles）时才扣账，崩溃残留的
// 未记账文件只删除、不扣账——否则会把其他文件的用量一起扣掉。
func CleanupOldDiskCacheFiles(maxAge time.Duration) error {
	diskCacheSweepMu.Lock()
	defer diskCacheSweepMu.Unlock()

	dir := GetDiskCacheDir()

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // 目录不存在，无需清理
		}
		return err
	}

	now := time.Now()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		filePath := filepath.Join(dir, entry.Name())

		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		// 先取出登记再删除文件：两者之间若被 prune 清掉一条「文件已不存在、counted
		// 仍为 true」的记录，扣账就会被跳过，文件消失而用量永久留在账本里。
		counted, removable := takeDiskCacheFileForRemoval(filePath)
		if !removable {
			// 写句柄还开着，删除会让写入失败，也会让持有者的 Close 再扣一次账。
			continue
		}
		if err := os.Remove(filePath); err != nil {
			if counted {
				restoreCountedDiskCacheFile(filePath)
			}
			continue
		}
		// 后台清理任务无法得知原始 base64Size，只能按磁盘文件大小扣减。
		// 在目前 base64 存储模式下文件大小就是记账大小；未被记账的文件不扣。
		if counted {
			DecrementDiskFiles(info.Size())
		}
	}
	pruneDiskCacheRegistry()
	return nil
}

// GetDiskCacheInfo 获取磁盘缓存目录信息
func GetDiskCacheInfo() (fileCount int, totalSize int64, err error) {
	dir := GetDiskCacheDir()

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		fileCount++
		totalSize += info.Size()
	}
	return fileCount, totalSize, nil
}

// ShouldUseDiskCache 判断是否应该使用磁盘缓存
func ShouldUseDiskCache(dataSize int64) bool {
	if !IsDiskCacheEnabled() {
		return false
	}
	threshold := GetDiskCacheThresholdBytes()
	if dataSize < threshold {
		return false
	}
	return IsDiskCacheAvailable(dataSize)
}
