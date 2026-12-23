package hookjs

import (
	"context"
	"errors"
	"sync"
	"time"
)

var errPoolClosed = errors.New("hookjs instance pool is closed")

// instancePool bounds calls and reuses idle instantiations. The semaphore is
// capacity, so an in-flight call and an idle instance never exceed the limit.
type instancePool[T interface{ close(context.Context) error }] struct {
	mu          sync.Mutex
	idleTimeout time.Duration
	now         func() time.Time
	idle        []pooledInstance[T]
	capacity    chan struct{}
	closed      bool
	reaper      *time.Timer
	created     int
}

type pooledInstance[T interface{ close(context.Context) error }] struct {
	value      T
	lastActive time.Time
}

func newInstancePool[T interface{ close(context.Context) error }](limit int, idleTimeout time.Duration, now func() time.Time) *instancePool[T] {
	return &instancePool[T]{
		idleTimeout: idleTimeout,
		now:         now,
		capacity:    make(chan struct{}, limit),
	}
}

// acquire takes an idle instance or a construction reservation. A nil result
// means the caller owns the reservation and must construct an instance.
func (p *instancePool[T]) acquire(ctx context.Context) (*pooledInstance[T], error) {
	select {
	case p.capacity <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		<-p.capacity
		return nil, errPoolClosed
	}
	if len(p.idle) == 0 {
		return nil, nil
	}
	last := len(p.idle) - 1
	instance := p.idle[last]
	p.idle = p.idle[:last]
	p.scheduleReapLocked()
	if p.now().Before(instance.lastActive.Add(p.idleTimeout)) {
		return &instance, nil
	}
	p.created--
	<-p.capacity
	go instance.value.close(context.Background())
	return nil, nil
}

func (p *instancePool[T]) put(value T) {
	p.mu.Lock()
	defer p.mu.Unlock()
	<-p.capacity
	if p.closed {
		go value.close(context.Background())
		return
	}
	p.idle = append(p.idle, pooledInstance[T]{value: value, lastActive: p.now()})
	p.scheduleReapLocked()
}

func (p *instancePool[T]) constructed() {
	p.mu.Lock()
	p.created++
	p.mu.Unlock()
}

func (p *instancePool[T]) discard(value T) {
	p.mu.Lock()
	<-p.capacity
	p.created--
	p.mu.Unlock()
	go value.close(context.Background())
}

func (p *instancePool[T]) releaseAdmission() {
	<-p.capacity
}

func (p *instancePool[T]) idleCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.idle)
}

func (p *instancePool[T]) createdCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.created
}

func (p *instancePool[T]) close(ctx context.Context) error {
	p.mu.Lock()
	p.closed = true
	idle := p.idle
	p.idle = nil
	p.created -= len(idle)
	if p.reaper != nil {
		p.reaper.Stop()
		p.reaper = nil
	}
	p.mu.Unlock()
	var firstErr error
	for _, instance := range idle {
		if err := instance.value.close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (p *instancePool[T]) scheduleReapLocked() {
	if p.closed || len(p.idle) == 0 || p.reaper != nil {
		return
	}
	p.reaper = time.AfterFunc(p.idleTimeout, p.reap)
}

func (p *instancePool[T]) reap() {
	p.mu.Lock()
	p.reaper = nil
	if p.closed {
		p.mu.Unlock()
		return
	}
	now := p.now()
	kept := p.idle[:0]
	expired := make([]T, 0)
	for _, instance := range p.idle {
		if !now.Before(instance.lastActive.Add(p.idleTimeout)) {
			expired = append(expired, instance.value)
			p.created--
			continue
		}
		kept = append(kept, instance)
	}
	p.idle = kept
	p.scheduleReapLocked()
	p.mu.Unlock()
	for _, instance := range expired {
		go instance.close(context.Background())
	}
}
