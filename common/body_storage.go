package common

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// BodyStorage 请求体存储接口
type BodyStorage interface {
	io.ReadSeeker
	io.Closer
	// Bytes 获取全部内容
	Bytes() ([]byte, error)
	// Size 获取数据大小
	Size() int64
	// IsDisk 是否是磁盘存储
	IsDisk() bool
	// NewReader returns an independent reader positioned at the start of the
	// stored payload. Each call returns a reader with its own cursor, so
	// callers (e.g. http.Request.GetBody) can replay the body concurrently
	// with, or after, other readers without sharing seek state. Closing the
	// returned reader releases only that reader, never the storage itself;
	// after the storage has been closed, NewReader returns ErrStorageClosed.
	NewReader() (io.ReadCloser, error)
}

// ReplayableBody is an outbound request body that can report its byte size and
// create independent readers for transport-level retries.
type ReplayableBody interface {
	io.Reader
	Size() int64
	NewReader() (io.ReadCloser, error)
}

// ErrStorageClosed 存储已关闭错误
var ErrStorageClosed = fmt.Errorf("body storage is closed")

// memoryStorage 内存存储实现
type memoryStorage struct {
	data   []byte
	reader *bytes.Reader
	size   int64
	closed int32
	mu     sync.Mutex
}

func newMemoryStorage(data []byte) *memoryStorage {
	size := int64(len(data))
	IncrementMemoryBuffers(size)
	return &memoryStorage{
		data:   data,
		reader: bytes.NewReader(data),
		size:   size,
	}
}

func (m *memoryStorage) Read(p []byte) (n int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.LoadInt32(&m.closed) == 1 {
		return 0, ErrStorageClosed
	}
	return m.reader.Read(p)
}

func (m *memoryStorage) Seek(offset int64, whence int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.LoadInt32(&m.closed) == 1 {
		return 0, ErrStorageClosed
	}
	return m.reader.Seek(offset, whence)
}

func (m *memoryStorage) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.CompareAndSwapInt32(&m.closed, 0, 1) {
		DecrementMemoryBuffers(m.size)
		// Closing is what releases the body for a stream that no longer needs
		// it, so the backing array goes with the accounting. size survives: it
		// is the request's byte count, which logging and metrics still read.
		m.data = nil
		m.reader = nil
	}
	return nil
}

func (m *memoryStorage) Bytes() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.LoadInt32(&m.closed) == 1 {
		return nil, ErrStorageClosed
	}
	return m.data, nil
}

func (m *memoryStorage) NewReader() (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.LoadInt32(&m.closed) == 1 {
		return nil, ErrStorageClosed
	}
	// A fresh bytes.Reader over the shared immutable backing array: an
	// independent cursor at zero copy cost. NopCloser keeps Close a no-op, so
	// the storage lifecycle stays owned by whoever holds the storage itself.
	return io.NopCloser(bytes.NewReader(m.data)), nil
}

func (m *memoryStorage) Size() int64 {
	return m.size
}

func (m *memoryStorage) IsDisk() bool {
	return false
}

// diskClaim tracks the disk-cache bytes one in-progress body holds. Every byte
// is reserved before it is written, so it counts against the budget while the
// file is still partial. wrote moves a byte from pending to settled once it is
// in the file, and abandon hands both parts back when the attempt fails. A
// storage that is built successfully releases its settled bytes in Close.
type diskClaim struct {
	pending int64
	settled int64
}

// reserve claims n bytes, or fails when the budget has no room for them.
func (c *diskClaim) reserve(n int64) error {
	if err := ReserveDiskCacheBytes(n); err != nil {
		return err
	}
	c.pending += n
	return nil
}

// wrote records that n of the claimed bytes have reached the file.
func (c *diskClaim) wrote(n int64) {
	SettleDiskCacheBytes(n)
	c.pending -= n
	c.settled += n
}

// discard drops n claimed bytes that never reached the file.
func (c *diskClaim) discard(n int64) {
	DiscardDiskCacheBytes(n)
	c.pending -= n
}

// abandon hands the whole claim back: settled bytes leave the usage, pending
// bytes leave usage and the pending counter together.
func (c *diskClaim) abandon() {
	DiscardDiskCacheBytes(c.pending)
	ReleaseDiskCacheBytes(c.settled)
	c.pending = 0
	c.settled = 0
}

// diskStorage 磁盘存储实现
type diskStorage struct {
	file     *os.File
	filePath string
	size     int64
	closed   int32
	mu       sync.Mutex
}

// discardDiskCacheFile hands back a cache file that never became a storage:
// the descriptor closes, the file is unlinked, and the registry forgets the
// path so a later sweep neither skips it nor charges the ledger twice.
func discardDiskCacheFile(file *os.File, filePath string) {
	file.Close()
	os.Remove(filePath)
	forgetDiskCacheFile(filePath)
}

func newDiskStorage(data []byte, cachePath string) (*diskStorage, error) {
	size := int64(len(data))
	// Claim the budget before the bytes exist on disk: a concurrent spill must
	// see this body's room as taken from the moment it is admitted.
	var claim diskClaim
	if err := claim.reserve(size); err != nil {
		return nil, err
	}

	// 使用统一的缓存目录管理
	filePath, file, err := CreateDiskCacheFile(DiskCacheTypeBody)
	if err != nil {
		claim.abandon()
		return nil, err
	}

	// 写入数据
	n, err := file.Write(data)
	if err != nil {
		discardDiskCacheFile(file, filePath)
		claim.abandon()
		return nil, fmt.Errorf("failed to write to temp file: %w", err)
	}
	written := int64(n)
	claim.wrote(written)
	claim.discard(size - written)

	// 重置文件指针
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		discardDiskCacheFile(file, filePath)
		claim.abandon()
		return nil, fmt.Errorf("failed to seek temp file: %w", err)
	}

	CountDiskCacheFile()
	markDiskCacheFileCounted(filePath)

	return &diskStorage{
		file:     file,
		filePath: filePath,
		size:     written,
	}, nil
}

// diskCacheReservingWriter writes into a cache file while claiming the budget
// for each chunk before it lands. io.Copy hands it one buffer at a time, so a
// body whose declared length understates the stream cannot outgrow the budget
// between checks. A chunk the budget cannot take is kept in pending: io.Copy has
// already consumed it from the source, so the caller needs it to finish the body
// in the heap.
type diskCacheReservingWriter struct {
	file    *os.File
	claim   diskClaim
	pending []byte
}

func (w *diskCacheReservingWriter) Write(p []byte) (int, error) {
	requested := int64(len(p))
	if err := w.claim.reserve(requested); err != nil {
		w.pending = append(w.pending[:0], p...)
		return 0, err
	}
	n, err := w.file.Write(p)
	written := int64(n)
	w.claim.wrote(written)
	w.claim.discard(requested - written)
	return n, err
}

func newDiskStorageFromReader(reader io.Reader, maxBytes int64, cachePath string) (BodyStorage, error) {
	// 使用统一的缓存目录管理
	filePath, file, err := CreateDiskCacheFile(DiskCacheTypeBody)
	if err != nil {
		return nil, err
	}

	// 从 reader 读取并写入文件，每写入一段先预占预算
	writer := &diskCacheReservingWriter{file: file}
	written, copyErr := io.Copy(writer, io.LimitReader(reader, maxBytes+1))
	if copyErr != nil {
		// The bytes already written and the chunk the budget refused are both
		// read; the body can still be delivered from the heap. The file is
		// removed either way, and its claim goes with it.
		storage, fallbackErr := diskStorageFromWrittenFile(file, written, writer.pending, reader, maxBytes, copyErr)
		discardDiskCacheFile(file, filePath)
		writer.claim.abandon()
		return storage, fallbackErr
	}

	if written > maxBytes {
		discardDiskCacheFile(file, filePath)
		writer.claim.abandon()
		return nil, ErrRequestBodyTooLarge
	}

	// 重置文件指针
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		discardDiskCacheFile(file, filePath)
		writer.claim.abandon()
		return nil, fmt.Errorf("failed to seek temp file: %w", err)
	}

	CountDiskCacheFile()
	markDiskCacheFileCounted(filePath)

	return &diskStorage{
		file:     file,
		filePath: filePath,
		size:     written,
	}, nil
}

// diskStorageFromWrittenFile turns a copy stopped by copyErr into the storage
// the caller should return: the heap fallback when the budget refused a chunk,
// the wrapped copy error otherwise. The copy error can be a file write failure
// or a source read failure; both mean the cache file cannot represent the body.
func diskStorageFromWrittenFile(file *os.File, written int64, pending []byte, reader io.Reader, maxBytes int64, copyErr error) (BodyStorage, error) {
	if errors.Is(copyErr, errDiskCacheBudgetExhausted) {
		return bufferSpilledBodyInMemory(file, written, pending, reader, maxBytes)
	}
	return nil, fmt.Errorf("failed to copy the request body to the temp file: %w", copyErr)
}

// bodySpillChunkSize is how much a spill reads from the source at a time. The
// heap cost of a spilled body is this chunk, not the body.
const bodySpillChunkSize = 32 << 10

// spillBodyToCache seeds a cache file with the bytes already held in the heap,
// then copies the rest of the reader straight into the file, staying within
// maxBytes and within the disk-cache budget. The budget is claimed a chunk at a
// time, before the chunk lands, so concurrent bodies cannot overcommit it between
// checks. A budget that runs out while the body is arriving ends the spill and
// finishes the body in the heap; the bytes already written are read back out of
// the file for that. It returns an error only when no storage can be built from
// what was read: the body is too large, or the source failed.
func spillBodyToCache(held []byte, reader io.Reader, maxBytes int64) (BodyStorage, error) {
	written := int64(len(held))
	var claim diskClaim
	// Claim the heap bytes before the file exists: a concurrent body must see
	// this body's room as taken from the moment it is admitted. A refusal here
	// means the budget is already full, so the body stays in memory.
	if err := claim.reserve(written); err != nil {
		return bufferBodyInMemory(held, reader, maxBytes)
	}

	filePath, file, err := CreateDiskCacheFile(DiskCacheTypeBody)
	if err != nil {
		claim.abandon()
		SysError(LogText("failed to create the body cache file, keeping the request body in memory: %v", err))
		return bufferBodyInMemory(held, reader, maxBytes)
	}
	abandon := func() {
		discardDiskCacheFile(file, filePath)
		claim.abandon()
	}

	if _, err := file.Write(held); err != nil {
		abandon()
		SysError(LogText("failed to write the request body to the cache file, keeping it in memory: %v", err))
		return bufferBodyInMemory(held, reader, maxBytes)
	}
	// held is in the file now, so a SyncDiskCacheStats run counts it through
	// the file rather than through the pending counter.
	claim.wrote(written)

	chunk := make([]byte, bodySpillChunkSize)
	for {
		n, readErr := reader.Read(chunk)
		if readErr != nil && readErr != io.EOF {
			// A read can hand back bytes and a failure at once. Writing those
			// bytes and stopping at the failure would return a silently truncated
			// body, so the failure is reported whatever n is. io.EOF is the one
			// end marker that is not a failure; it is handled below.
			abandon()
			return nil, fmt.Errorf("failed to copy the request body to the temp file: %w", readErr)
		}
		if n > 0 {
			next := written + int64(n)
			if next > maxBytes {
				abandon()
				return nil, ErrRequestBodyTooLarge
			}
			// The chunk is claimed before it is written: another request may have
			// taken the room this body was admitted against, and a body of
			// unknown length has no declaration to bound its total. chunk[:n] is
			// handed to the memory fallback because it has been read.
			if err := claim.reserve(int64(n)); err != nil {
				storage, fallbackErr := bufferSpilledBodyInMemory(file, written, chunk[:n], remainingBodyReader(reader, readErr), maxBytes)
				abandon()
				return storage, fallbackErr
			}
			if _, err := file.Write(chunk[:n]); err != nil {
				abandon()
				return nil, fmt.Errorf("failed to write to temp file: %w", err)
			}
			claim.wrote(int64(n))
			written = next
		}
		if readErr == io.EOF {
			break
		}
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		abandon()
		return nil, fmt.Errorf("failed to seek temp file: %w", err)
	}

	CountDiskCacheFile()
	markDiskCacheFileCounted(filePath)

	return &diskStorage{
		file:     file,
		filePath: filePath,
		size:     written,
	}, nil
}

// remainingBodyReader is the reader a heap fallback should read after a chunk.
// The spill stops reading at io.EOF, and reading a drained reader again is only
// noise, so the fallback gets an exhausted reader in that case.
func remainingBodyReader(reader io.Reader, readErr error) io.Reader {
	if readErr == io.EOF {
		return bytes.NewReader(nil)
	}
	return reader
}

// bufferBodyInMemory finishes a body in the heap. held is what has already been
// read; reader is positioned after it.
func bufferBodyInMemory(held []byte, reader io.Reader, maxBytes int64) (BodyStorage, error) {
	return finishBodyInMemory([][]byte{held}, reader, maxBytes)
}

// bufferSpilledBodyInMemory finishes a body in the heap after its spill was cut
// short. The file holds the bytes the spill already wrote; both they and the
// remainder are copied once, into the body's final array.
func bufferSpilledBodyInMemory(file *os.File, spilled int64, pending []byte, reader io.Reader, maxBytes int64) (BodyStorage, error) {
	seeded := spilled + int64(len(pending))
	remaining := maxBytes - seeded
	if remaining < 0 {
		return nil, ErrRequestBodyTooLarge
	}
	rest, err := io.ReadAll(io.LimitReader(reader, remaining+1))
	if err != nil {
		return nil, err
	}
	if int64(len(rest)) > remaining {
		return nil, ErrRequestBodyTooLarge
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("failed to seek temp file: %w", err)
	}
	data := make([]byte, seeded+int64(len(rest)))
	if _, err := io.ReadFull(file, data[:spilled]); err != nil {
		return nil, fmt.Errorf("failed to read back temp file: %w", err)
	}
	copy(data[spilled:], pending)
	copy(data[spilled+int64(len(pending)):], rest)
	return newMemoryStorage(data), nil
}

// finishBodyInMemory reads whatever the reader still holds and lays the whole
// body out in one exactly-sized array. The remainder is read with a single
// io.ReadAll, which grows by doubling exactly as the pre-change path did, and
// the already-read seeds are copied once into the final array.
func finishBodyInMemory(seeds [][]byte, reader io.Reader, maxBytes int64) (BodyStorage, error) {
	seeded := 0
	for _, seed := range seeds {
		seeded += len(seed)
	}
	remaining := maxBytes - int64(seeded)
	if remaining < 0 {
		return nil, ErrRequestBodyTooLarge
	}
	rest, err := io.ReadAll(io.LimitReader(reader, remaining+1))
	if err != nil {
		return nil, err
	}
	if int64(len(rest)) > remaining {
		return nil, ErrRequestBodyTooLarge
	}
	data := make([]byte, 0, seeded+len(rest))
	for _, seed := range seeds {
		data = append(data, seed...)
	}
	data = append(data, rest...)
	return newMemoryStorage(data), nil
}

func (d *diskStorage) Read(p []byte) (n int, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if atomic.LoadInt32(&d.closed) == 1 {
		return 0, ErrStorageClosed
	}
	return d.file.Read(p)
}

func (d *diskStorage) Seek(offset int64, whence int) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if atomic.LoadInt32(&d.closed) == 1 {
		return 0, ErrStorageClosed
	}
	return d.file.Seek(offset, whence)
}

func (d *diskStorage) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if atomic.CompareAndSwapInt32(&d.closed, 0, 1) {
		d.file.Close()
		os.Remove(d.filePath)
		forgetDiskCacheFile(d.filePath)
		UncountDiskCacheFile()
		// size is every byte the file holds, and all of it was settled when the
		// storage was built, so this is the whole claim handed back once.
		ReleaseDiskCacheBytes(d.size)
	}
	return nil
}

func (d *diskStorage) Bytes() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if atomic.LoadInt32(&d.closed) == 1 {
		return nil, ErrStorageClosed
	}

	// 保存当前位置
	currentPos, err := d.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}

	// 移动到开头
	if _, err := d.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	// 读取全部内容
	data := make([]byte, d.size)
	_, err = io.ReadFull(d.file, data)
	if err != nil {
		return nil, err
	}

	// 恢复位置
	if _, err := d.file.Seek(currentPos, io.SeekStart); err != nil {
		return nil, err
	}

	return data, nil
}

func (d *diskStorage) NewReader() (io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if atomic.LoadInt32(&d.closed) == 1 {
		return nil, ErrStorageClosed
	}
	// A separate file descriptor over the same cache file: an independent
	// cursor at zero copy cost. Closing the returned reader closes only that
	// descriptor; the storage keeps owning the primary descriptor and the
	// file's lifetime. Readers opened before Close stay usable even after the
	// file is unlinked, as the descriptor keeps the inode alive.
	file, err := os.Open(d.filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open body cache file for replay: %w", err)
	}
	return file, nil
}

func (d *diskStorage) Size() int64 {
	return d.size
}

func (d *diskStorage) IsDisk() bool {
	return true
}

// CreateBodyStorage 根据数据大小创建合适的存储
func CreateBodyStorage(data []byte) (BodyStorage, error) {
	size := int64(len(data))
	threshold := GetDiskCacheThresholdBytes()

	// 检查是否应该使用磁盘缓存
	if IsDiskCacheEnabled() &&
		size >= threshold {
		storage, err := newDiskStorage(data, GetDiskCachePath())
		if err != nil {
			// A full budget is routine, not a fault: the body simply stays in
			// memory. Only a real write failure is worth a system log.
			if !errors.Is(err, errDiskCacheBudgetExhausted) {
				SysError(LogText("failed to create disk storage, falling back to memory: %v", err))
			}
			return newMemoryStorage(data), nil
		}
		return storage, nil
	}

	return newMemoryStorage(data), nil
}

// CreateBodyStorageFromReader builds a storage from a body that has not been
// read yet, with maxBytes bounding the total. It has three paths:
//
//   - A declared length at or above the disk-cache threshold streams straight
//     into a cache file, so the body never enters the heap.
//   - A body of unknown length, or of a declared length below the threshold,
//     buffers in memory up to the threshold and then spills what it holds into
//     a cache file, copying the remainder there directly. The heap therefore
//     holds the threshold plus one copy chunk rather than the whole body. This
//     is the path every decoded gzip, brotli or zstd request takes: decoding
//     resets ContentLength to -1, because the declaration described the
//     compressed bytes.
//   - When the disk cache is disabled, or its budget is exhausted at the moment
//     the buffer reaches the threshold, the body stays in memory.
//
// A body past maxBytes fails with ErrRequestBodyTooLarge and leaves no cache
// file behind. A disk write failure after the reader has been consumed is
// returned rather than retried in memory; a budget that runs out mid-body is not
// a write failure, so the body finishes in the heap instead.
func CreateBodyStorageFromReader(reader io.Reader, contentLength int64, maxBytes int64) (BodyStorage, error) {
	threshold := GetDiskCacheThresholdBytes()

	// 如果启用了磁盘缓存且内容长度超过阈值，直接使用磁盘存储。
	// IsDiskCacheAvailable 只做快速拒绝：它读到的用量随时会被并发请求改变，真正
	// 保证不超上限的是 newDiskStorageFromReader 内部的逐块预占。
	if IsDiskCacheEnabled() &&
		contentLength > 0 &&
		contentLength >= threshold &&
		IsDiskCacheAvailable(contentLength) {
		storage, err := newDiskStorageFromReader(reader, maxBytes, GetDiskCachePath())
		if err != nil {
			if IsRequestBodyTooLargeError(err) {
				return nil, err
			}
			// 磁盘存储失败，reader 已被消费，无法安全回退
			// 直接返回错误而非尝试回退（因为 reader 数据已丢失）
			return nil, fmt.Errorf("disk storage creation failed: %w", err)
		}
		if storage.IsDisk() {
			IncrementDiskCacheHits()
		} else {
			IncrementMemoryCacheHits()
		}
		return storage, nil
	}

	return createBodyStorageFromUnknownLengthReader(reader, threshold, maxBytes)
}

// createBodyStorageFromUnknownLengthReader reads a body whose length is not
// declared. With the disk cache disabled — the default configuration — it takes
// exactly the path this function took before the spill work: one growing buffer,
// no probe, so the heap cost is unchanged. With the cache enabled it keeps at
// most the threshold in the heap and then spills. The boundary is the one the
// declared-length path uses: a body of exactly the threshold is a disk body.
func createBodyStorageFromUnknownLengthReader(reader io.Reader, threshold, maxBytes int64) (BodyStorage, error) {
	if !IsDiskCacheEnabled() {
		return readBodyIntoMemory(reader, maxBytes)
	}

	// Read up to the threshold: if the reader drains here, the body never needs
	// the disk. One byte more proves it does.
	probeLimit := threshold + 1
	if maxBytes+1 < probeLimit {
		probeLimit = maxBytes + 1
	}

	held, err := io.ReadAll(io.LimitReader(reader, probeLimit))
	if err != nil {
		return nil, err
	}
	if int64(len(held)) > maxBytes {
		return nil, ErrRequestBodyTooLarge
	}
	if int64(len(held)) < threshold {
		IncrementMemoryCacheHits()
		return newMemoryStorage(held), nil
	}

	storage, err := spillBodyToCache(held, reader, maxBytes)
	if err != nil {
		return nil, err
	}
	if storage.IsDisk() {
		IncrementDiskCacheHits()
	} else {
		IncrementMemoryCacheHits()
	}
	return storage, nil
}

// readBodyIntoMemory buffers a body in one growing slice. This is the path the
// unknown-length branch took before the spill work, kept allocation-for-
// allocation so a deployment without the disk cache pays nothing for it. The
// memory hit is counted only once the body has been accepted.
func readBodyIntoMemory(reader io.Reader, maxBytes int64) (BodyStorage, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrRequestBodyTooLarge
	}
	IncrementMemoryCacheHits()
	return newMemoryStorage(data), nil
}

type replayableBodyReader struct {
	storage BodyStorage
}

func (r replayableBodyReader) Read(p []byte) (int, error) {
	return r.storage.Read(p)
}

func (r replayableBodyReader) Size() int64 {
	return r.storage.Size()
}

func (r replayableBodyReader) NewReader() (io.ReadCloser, error) {
	return r.storage.NewReader()
}

// NewReplayableBodyReader exposes the replay capabilities of storage without
// exposing io.Closer. This keeps ownership of the storage lifecycle with the
// caller instead of allowing net/http to close it as the request body.
func NewReplayableBodyReader(storage BodyStorage) ReplayableBody {
	return replayableBodyReader{storage: storage}
}

// CleanupOldCacheFiles 清理旧的缓存文件（用于启动时清理残留）
func CleanupOldCacheFiles() {
	// 使用统一的缓存管理
	CleanupOldDiskCacheFiles(5 * time.Minute)
}
