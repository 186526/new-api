//go:build hookjs_wasi

package hookjs

import (
	"bytes"
	"errors"
	"sync"
)

// memoryPipeLimit caps the bytes one pipe keeps. The WASM linear memory limit
// does not bound a host bytes.Buffer, so a script that loops on console.log
// would grow the Go heap until the call timeout; output past the cap is
// dropped and the script keeps running.
const memoryPipeLimit = 64 << 10

// memoryPipe provides WASI descriptors backed only by in-memory bytes.
type memoryPipe struct {
	mu      sync.Mutex
	buffer  bytes.Buffer
	dropped bool
}

func newMemoryPipe() *memoryPipe {
	return &memoryPipe{}
}

func (p *memoryPipe) Read([]byte) (int, error) {
	return 0, errors.New("stdin is disabled")
}

func (p *memoryPipe) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if remaining := memoryPipeLimit - p.buffer.Len(); remaining <= 0 {
		p.dropped = true
		return len(data), nil
	} else if len(data) > remaining {
		_, _ = p.buffer.Write(data[:remaining])
		p.dropped = true
		return len(data), nil
	}
	return p.buffer.Write(data)
}

func (p *memoryPipe) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buffer.Reset()
	p.dropped = false
}

func (p *memoryPipe) Bytes() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buffer.Bytes()
}
