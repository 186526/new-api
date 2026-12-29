package dubias

import (
	"context"
	"sync"
)

const processLimit = 12

// One acquisition admits a complete group. A waiting probe never holds a
// partial reservation and cannot occupy the last three slots.
type Pool struct {
	mu      sync.Mutex
	used    int
	probes  int
	changed chan struct{}
}

func (pool *Pool) Acquire(slots int) bool {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if slots < 1 || pool.used+slots > processLimit {
		return false
	}
	pool.used += slots
	return true
}

func (pool *Pool) Release(slots int, probe bool) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	pool.used -= slots
	if probe {
		pool.probes -= slots
	}
	if pool.changed != nil {
		close(pool.changed)
		pool.changed = nil
	}
}

func (pool *Pool) AcquireProbe(ctx context.Context) bool {
	for ctx.Err() == nil {
		pool.mu.Lock()
		if pool.used < processLimit && pool.probes < processLimit-3 {
			pool.used++
			pool.probes++
			pool.mu.Unlock()
			return true
		}
		if pool.changed == nil {
			pool.changed = make(chan struct{})
		}
		wait := pool.changed
		pool.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-wait:
		}
	}
	return false
}
