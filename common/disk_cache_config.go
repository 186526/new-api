package common

import (
	"errors"
	"sync"
	"sync/atomic"
)

// errDiskCacheBudgetExhausted reports that bytes a body asked to place on disk
// do not fit what the budget has free right now.
var errDiskCacheBudgetExhausted = errors.New("disk cache budget exhausted")

// DiskCacheConfig 磁盘缓存配置（由 performance_setting 包更新）
type DiskCacheConfig struct {
	// Enabled 是否启用磁盘缓存
	Enabled bool
	// ThresholdMB 触发磁盘缓存的请求体大小阈值（MB）
	ThresholdMB int
	// MaxSizeMB 磁盘缓存最大总大小（MB）
	MaxSizeMB int
	// Path 磁盘缓存目录
	Path string
}

// 全局磁盘缓存配置
var diskCacheConfig = DiskCacheConfig{
	Enabled:     false,
	ThresholdMB: 10,
	MaxSizeMB:   1024,
	Path:        "",
}
var diskCacheConfigMu sync.RWMutex

// GetDiskCacheConfig 获取磁盘缓存配置
func GetDiskCacheConfig() DiskCacheConfig {
	diskCacheConfigMu.RLock()
	defer diskCacheConfigMu.RUnlock()
	return diskCacheConfig
}

// SetDiskCacheConfig 设置磁盘缓存配置
func SetDiskCacheConfig(config DiskCacheConfig) {
	diskCacheConfigMu.Lock()
	defer diskCacheConfigMu.Unlock()
	diskCacheConfig = config
}

// IsDiskCacheEnabled 是否启用磁盘缓存
func IsDiskCacheEnabled() bool {
	diskCacheConfigMu.RLock()
	defer diskCacheConfigMu.RUnlock()
	return diskCacheConfig.Enabled
}

// GetDiskCacheThresholdBytes 获取磁盘缓存阈值（字节）
func GetDiskCacheThresholdBytes() int64 {
	diskCacheConfigMu.RLock()
	defer diskCacheConfigMu.RUnlock()
	return int64(diskCacheConfig.ThresholdMB) << 20
}

// GetDiskCacheMaxSizeBytes 获取磁盘缓存最大大小（字节）
func GetDiskCacheMaxSizeBytes() int64 {
	diskCacheConfigMu.RLock()
	defer diskCacheConfigMu.RUnlock()
	return int64(diskCacheConfig.MaxSizeMB) << 20
}

// GetDiskCachePath 获取磁盘缓存目录
func GetDiskCachePath() string {
	diskCacheConfigMu.RLock()
	defer diskCacheConfigMu.RUnlock()
	return diskCacheConfig.Path
}

// DiskCacheStats 磁盘缓存统计信息
type DiskCacheStats struct {
	// 当前活跃的磁盘缓存文件数
	ActiveDiskFiles int64 `json:"active_disk_files"`
	// 当前磁盘缓存总大小（字节）
	CurrentDiskUsageBytes int64 `json:"current_disk_usage_bytes"`
	// 当前内存缓存数量
	ActiveMemoryBuffers int64 `json:"active_memory_buffers"`
	// 当前内存缓存总大小（字节）
	CurrentMemoryUsageBytes int64 `json:"current_memory_usage_bytes"`
	// 磁盘缓存命中次数
	DiskCacheHits int64 `json:"disk_cache_hits"`
	// 内存缓存命中次数
	MemoryCacheHits int64 `json:"memory_cache_hits"`
	// 磁盘缓存最大限制（字节）
	DiskCacheMaxBytes int64 `json:"disk_cache_max_bytes"`
	// 磁盘缓存阈值（字节）
	DiskCacheThresholdBytes int64 `json:"disk_cache_threshold_bytes"`
}

var diskCacheStats DiskCacheStats

// pendingDiskCacheBytes 是 CurrentDiskUsageBytes 中已经预占、但尚未写入任何缓存
// 文件的部分。SyncDiskCacheStats 与 ResetDiskCacheUsage 会按磁盘上的实际文件重建
// 这两项统计，重建时必须把 pending 加回去，否则正在写入的请求会失去它预占的空间。
var pendingDiskCacheBytes int64

// GetDiskCacheStats 获取缓存统计信息
func GetDiskCacheStats() DiskCacheStats {
	stats := DiskCacheStats{
		ActiveDiskFiles:         atomic.LoadInt64(&diskCacheStats.ActiveDiskFiles),
		CurrentDiskUsageBytes:   atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes),
		ActiveMemoryBuffers:     atomic.LoadInt64(&diskCacheStats.ActiveMemoryBuffers),
		CurrentMemoryUsageBytes: atomic.LoadInt64(&diskCacheStats.CurrentMemoryUsageBytes),
		DiskCacheHits:           atomic.LoadInt64(&diskCacheStats.DiskCacheHits),
		MemoryCacheHits:         atomic.LoadInt64(&diskCacheStats.MemoryCacheHits),
		DiskCacheMaxBytes:       GetDiskCacheMaxSizeBytes(),
		DiskCacheThresholdBytes: GetDiskCacheThresholdBytes(),
	}
	return stats
}

// IncrementDiskFiles 增加磁盘文件计数
//
// 这是文件缓存使用的「先写后记」形式：字节已经写入文件，才记账。请求体的存储
// 走的是先预占、再写入的 ReserveDiskCacheBytes，因此正在写入的字节对并发请求
// 同样可见。
func IncrementDiskFiles(size int64) {
	CountDiskCacheFile()
	atomic.AddInt64(&diskCacheStats.CurrentDiskUsageBytes, size)
}

// DecrementDiskFiles 减少磁盘文件计数
func DecrementDiskFiles(size int64) {
	UncountDiskCacheFile()
	ReleaseDiskCacheBytes(size)
}

// CountDiskCacheFile 记录一个已经写好的磁盘缓存文件
func CountDiskCacheFile() {
	atomic.AddInt64(&diskCacheStats.ActiveDiskFiles, 1)
}

// UncountDiskCacheFile 减少磁盘文件计数，不会降到负数
func UncountDiskCacheFile() {
	for {
		current := atomic.LoadInt64(&diskCacheStats.ActiveDiskFiles)
		if current == 0 {
			return
		}
		if atomic.CompareAndSwapInt64(&diskCacheStats.ActiveDiskFiles, current, current-1) {
			return
		}
	}
}

// diskCacheLedgerMu makes the two-step updates of the ledger atomic with
// respect to each other: ReserveDiskCacheBytes raises the usage and then adds
// to pending, while the rebuilds read pending and then write the usage.
//
// The CAS loop in Reserve stops two reservers from overwriting each other, but
// it cannot stop a rebuild from reading pending in the gap between a reserver's
// two writes: the rebuild would install a total built from the old pending,
// leaving the new claim recorded only in pending. Between the two steps a
// reader can also see a usage below pending, which is the one state the ledger
// must never expose. Holding this lock across both pairs closes that gap.
// Reserve still retries its CAS, because Settle and Release move the same
// counters without taking the lock.
var diskCacheLedgerMu sync.Mutex

// ReserveDiskCacheBytes 原子预占磁盘缓存预算
//
// 预占的字节在写入文件之前就计入 CurrentDiskUsageBytes，因此并发请求能互相看到
// 对方正在写的字节，磁盘占用不会超过 MaxSizeMB。CAS 循环保证「读当前用量」与
// 「写入新用量」之间不被其他请求插入。预算不足时返回 errDiskCacheBudgetExhausted，
// 调用方据此拒绝或退回内存。预占的字节先记入 pending，落盘后由 SettleDiskCacheBytes
// 移出。
func ReserveDiskCacheBytes(size int64) error {
	if size <= 0 {
		return nil
	}
	if !IsDiskCacheEnabled() {
		return errDiskCacheBudgetExhausted
	}
	maxBytes := GetDiskCacheMaxSizeBytes()

	diskCacheLedgerMu.Lock()
	defer diskCacheLedgerMu.Unlock()

	for {
		current := atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes)
		if current+size > maxBytes {
			return errDiskCacheBudgetExhausted
		}
		if atomic.CompareAndSwapInt64(&diskCacheStats.CurrentDiskUsageBytes, current, current+size) {
			atomic.AddInt64(&pendingDiskCacheBytes, size)
			return nil
		}
	}
}

// SettleDiskCacheBytes 把已经写入缓存文件的预占字节移出 pending
//
// 用量不变：这些字节已经在文件里，由文件本身代表。SyncDiskCacheStats 按文件真实
// 大小重建用量时，落盘部分由文件计入，未落盘部分由 pending 补回。
func SettleDiskCacheBytes(size int64) {
	addClamped(&pendingDiskCacheBytes, -size)
}

// ReleaseDiskCacheBytes 释放已经落盘的字节
//
// Close 结束时调用一次，把整个存储占用的用量扣回。
func ReleaseDiskCacheBytes(size int64) {
	addClamped(&diskCacheStats.CurrentDiskUsageBytes, -size)
}

// DiscardDiskCacheBytes 放弃尚未落盘的预占字节
//
// 写入失败、预算不足或文件被删除时，这些字节从未进入文件，因此同时从用量和 pending
// 中扣除。
func DiscardDiskCacheBytes(size int64) {
	addClamped(&diskCacheStats.CurrentDiskUsageBytes, -size)
	addClamped(&pendingDiskCacheBytes, -size)
}

// addClamped 原子地把 delta 加到 counter 上，结果不会低于 0
func addClamped(counter *int64, delta int64) {
	for {
		current := atomic.LoadInt64(counter)
		next := current + delta
		if next < 0 {
			next = 0
		}
		if atomic.CompareAndSwapInt64(counter, current, next) {
			return
		}
	}
}

// IncrementMemoryBuffers 增加内存缓存计数
func IncrementMemoryBuffers(size int64) {
	atomic.AddInt64(&diskCacheStats.ActiveMemoryBuffers, 1)
	atomic.AddInt64(&diskCacheStats.CurrentMemoryUsageBytes, size)
}

// DecrementMemoryBuffers 减少内存缓存计数
func DecrementMemoryBuffers(size int64) {
	atomic.AddInt64(&diskCacheStats.ActiveMemoryBuffers, -1)
	atomic.AddInt64(&diskCacheStats.CurrentMemoryUsageBytes, -size)
}

// IncrementDiskCacheHits 增加磁盘缓存命中次数
func IncrementDiskCacheHits() {
	atomic.AddInt64(&diskCacheStats.DiskCacheHits, 1)
}

// IncrementMemoryCacheHits 增加内存缓存命中次数
func IncrementMemoryCacheHits() {
	atomic.AddInt64(&diskCacheStats.MemoryCacheHits, 1)
}

// ResetDiskCacheStats 重置命中统计信息（不重置当前使用量）
func ResetDiskCacheStats() {
	atomic.StoreInt64(&diskCacheStats.DiskCacheHits, 0)
	atomic.StoreInt64(&diskCacheStats.MemoryCacheHits, 0)
}

// ResetDiskCacheUsage 重置磁盘缓存使用量统计（用于清理缓存后）
//
// 用量按磁盘上的实际文件重建：清理之后目录里还剩多少文件，账本就是多少。仍在
// 写入的预占由 SyncDiskCacheStats 单独加回，否则它们会在 Close 时把账本扣成
// 负数，并发请求也会拿到已经被别人预占的空间。
func ResetDiskCacheUsage() {
	SyncDiskCacheStats()
}

// SyncDiskCacheStats 从实际磁盘状态同步统计信息
// 用于修正统计与实际不符的情况
//
// 文件大小统计的是已经落盘的字节；仍在写入的预占不在文件大小里，要单独加回。
func SyncDiskCacheStats() {
	fileCount, totalSize, err := GetDiskCacheInfo()
	if err != nil {
		return
	}
	syncDiskCacheLedger(int64(fileCount), totalSize)
}

// syncDiskCacheLedger rebuilds the usage counters from what the caller found on
// disk, keeping the bytes a concurrent body has claimed but not yet written.
//
// A plain load-then-store would drop a reserve that landed between the two
// steps: the store would write a total that predates it. The lock closes that
// gap against ReserveDiskCacheBytes, which takes the same lock across its own
// two writes, so the pending read here and the usage written below cannot be
// separated by a reserve. The CAS and the re-check keep the write honest
// against Settle and Release, which move the counters without the lock.
func syncDiskCacheLedger(fileCount int64, totalSize int64) {
	for {
		diskCacheLedgerMu.Lock()
		pending := atomic.LoadInt64(&pendingDiskCacheBytes)
		target := totalSize + pending
		current := atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes)
		if current != target && !atomic.CompareAndSwapInt64(&diskCacheStats.CurrentDiskUsageBytes, current, target) {
			diskCacheLedgerMu.Unlock()
			continue
		}
		unchanged := atomic.LoadInt64(&pendingDiskCacheBytes) == pending
		if unchanged {
			atomic.StoreInt64(&diskCacheStats.ActiveDiskFiles, fileCount)
		}
		diskCacheLedgerMu.Unlock()
		if unchanged {
			return
		}
	}
}

// IsDiskCacheAvailable 检查是否可以创建新的磁盘缓存
func IsDiskCacheAvailable(requestSize int64) bool {
	if !IsDiskCacheEnabled() {
		return false
	}
	maxBytes := GetDiskCacheMaxSizeBytes()
	currentUsage := atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes)
	return currentUsage+requestSize <= maxBytes
}
