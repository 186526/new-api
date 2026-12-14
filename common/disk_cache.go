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

// holdDiskCacheFile marks a freshly created cache file as held. The creator
// releases the mark once the file stops being in use, or forgets the entry when
// it removes the file itself.
func holdDiskCacheFile(filePath string) {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	entry := diskCacheRegistry.files[filePath]
	if entry == nil {
		entry = &diskCacheRegistryEntry{}
		diskCacheRegistry.files[filePath] = entry
	}
	entry.held = true
}

// markDiskCacheFileCounted records that CountDiskCacheFile accounted for this
// file, so a later removal has to pair it with DecrementDiskFiles.
func markDiskCacheFileCounted(filePath string) {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	entry := diskCacheRegistry.files[filePath]
	if entry == nil {
		entry = &diskCacheRegistryEntry{}
		diskCacheRegistry.files[filePath] = entry
	}
	entry.counted = true
	diskCacheRegistry.marked++
	if remainder := diskCacheRegistry.marked % diskCacheRegistryPruneEvery; remainder == 0 {
		diskCacheRegistry.marked = 0
		pruneDiskCacheRegistryLocked()
	}
}

// releaseDiskCacheFileHold drops the held mark but keeps the counted one, so
// the file stays accounted for after its creator hands it to a cache entry.
func releaseDiskCacheFileHold(filePath string) {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	entry := diskCacheRegistry.files[filePath]
	if entry == nil {
		return
	}
	entry.held = false
}

// forgetDiskCacheFile removes the entry for a path its owner has deleted. The
// ledger is untouched; the owner has already settled it.
func forgetDiskCacheFile(filePath string) {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	delete(diskCacheRegistry.files, filePath)
}

// diskCacheFileHeld reports whether some caller still owns the file.
func diskCacheFileHeld(filePath string) bool {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	entry := diskCacheRegistry.files[filePath]
	return entry != nil && entry.held
}

// takeCountedDiskCacheFile drops the entry and reports whether the file was
// counted, which is the condition for decrementing the ledger.
func takeCountedDiskCacheFile(filePath string) bool {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	entry := diskCacheRegistry.files[filePath]
	if entry == nil {
		return false
	}
	delete(diskCacheRegistry.files, filePath)
	return entry.counted
}

// pruneDiskCacheRegistry drops entries whose file no longer exists. Cache
// entries in service/file_service.go remove their file directly, so without
// this the counted entry would stay for the rest of the process. Existence is
// re-checked rather than taken from any earlier directory listing, because a
// file written after that listing is not in it.
func pruneDiskCacheRegistry() {
	diskCacheRegistry.mu.Lock()
	defer diskCacheRegistry.mu.Unlock()
	pruneDiskCacheRegistryLocked()
}

// pruneDiskCacheRegistryLocked is pruneDiskCacheRegistry with the registry lock
// already held.
func pruneDiskCacheRegistryLocked() {
	for filePath, entry := range diskCacheRegistry.files {
		if entry.held {
			continue
		}
		if _, err := os.Stat(filePath); os.IsNotExist(err) {
			delete(diskCacheRegistry.files, filePath)
		}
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

// WriteDiskCacheFile 写入数据到磁盘缓存文件
// 返回文件路径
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

	// The file is complete and its size on disk is the size the caller will add
	// to the ledger through IncrementDiskFiles, so a later sweep may pair its
	// removal with DecrementDiskFiles. It is no longer held: the handle is
	// closed, and the cache entry that owns the path is tracked by the caller.
	markDiskCacheFileCounted(filePath)
	releaseDiskCacheFileHold(filePath)
	return filePath, nil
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
func RemoveDiskCacheFile(filePath string) error {
	err := os.Remove(filePath)
	forgetDiskCacheFile(filePath)
	return err
}

// CleanupOldDiskCacheFiles 清理旧的缓存文件
// maxAge: 文件最大存活时间
//
// 只清理真正闲置的文件：仍在写入或仍被持有的路径跳过。删除成功的文件只有在
// 已经记账（CountDiskCacheFile 或 IncrementDiskFiles）时才扣账，崩溃残留的
// 未记账文件只删除、不扣账——否则会把其他文件的用量一起扣掉。
func CleanupOldDiskCacheFiles(maxAge time.Duration) error {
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
		if diskCacheFileHeld(filePath) {
			// 写句柄还开着，删除会让写入失败，也会让持有者的 Close 再扣一次账。
			continue
		}
		if err := os.Remove(filePath); err != nil {
			continue
		}
		// 后台清理任务无法得知原始 base64Size，只能按磁盘文件大小扣减。
		// 在目前 base64 存储模式下文件大小就是记账大小；未被记账的文件不扣。
		if takeCountedDiskCacheFile(filePath) {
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
