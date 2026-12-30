package jsplugin

import (
	"context"
	"fmt"
	"slices"
	"time"
)

func (e *Engine) concurrencyLimit() int {
	if e.concurrency > 0 {
		return e.concurrency
	}
	return pluginConcurrency()
}

func (e *Engine) maxParkedLimit() int {
	if e.maxParked > 0 {
		return e.maxParked
	}
	return pluginParked(e.concurrencyLimit())
}

func (e *Engine) idlePoolLimit() int {
	if e.idlePool > 0 {
		return e.idlePool
	}
	return pluginIdle(e.concurrencyLimit())
}

func (e *Engine) acquireCallSlot(ctx context.Context, admissionTimeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	limit := e.concurrencyLimit()
	e.slotMu.Lock()
	e.wakeWaitersLocked(limit)
	if e.active < limit && len(e.waiters) == 0 {
		e.active++
		e.slotMu.Unlock()
		return nil
	}
	if e.sandbox != nil && len(e.waiters) >= 64 {
		e.slotMu.Unlock()
		return ErrCallAdmissionTimeout
	}
	waiter := make(chan struct{})
	e.waiters = append(e.waiters, waiter)
	e.slotMu.Unlock()

	var timeoutC <-chan time.Time
	if admissionTimeout > 0 {
		timer := time.NewTimer(admissionTimeout)
		defer timer.Stop()
		timeoutC = timer.C
	}

	select {
	case <-waiter:
		return nil
	case <-ctx.Done():
		e.cancelWaiter(waiter)
		return ctx.Err()
	case <-timeoutC:
		e.cancelWaiter(waiter)
		if err := ctx.Err(); err != nil {
			return err
		}
		e.rejected.Add(1)
		return fmt.Errorf("%w: plugin %s@%s", ErrCallAdmissionTimeout, e.key, e.version)
	}
}

func (e *Engine) cancelWaiter(waiter chan struct{}) {
	e.slotMu.Lock()
	if index := slices.Index(e.waiters, waiter); index >= 0 {
		e.waiters = slices.Delete(e.waiters, index, index+1)
		if len(e.waiters) == 0 && cap(e.waiters) > 64 {
			e.waiters = nil
		}
	} else {
		// A concurrent release already popped waiter and transferred its slot.
		e.releaseSlotLocked()
	}
	e.slotMu.Unlock()
}

func (e *Engine) releaseCallSlot() {
	e.slotMu.Lock()
	e.releaseSlotLocked()
	e.slotMu.Unlock()
}

func (e *Engine) releaseSlotLocked() {
	e.active--
	e.wakeWaitersLocked(e.concurrencyLimit())
}

func (e *Engine) wakeWaitersLocked(limit int) {
	woken := 0
	for e.active < limit && woken < len(e.waiters) {
		waiter := e.waiters[woken]
		e.waiters[woken] = nil
		e.active++
		close(waiter)
		woken++
	}
	if woken > 0 {
		remaining := copy(e.waiters, e.waiters[woken:])
		clear(e.waiters[remaining:])
		e.waiters = e.waiters[:remaining]
		if len(e.waiters) == 0 && cap(e.waiters) > 64 {
			e.waiters = nil
		}
	}
}

func (e *Engine) tryYieldSlot() bool {
	e.slotMu.Lock()
	if e.parked >= e.maxParkedLimit() {
		e.slotMu.Unlock()
		return false
	}
	e.parked++
	e.releaseSlotLocked()
	e.slotMu.Unlock()
	return true
}

func (e *Engine) unpark() {
	e.slotMu.Lock()
	e.parked--
	e.slotMu.Unlock()
}

// Idle runtimes are bounded by the idle pool limit and survive GC. Start with
// one instance and grow only when concurrent work actually needs more.
func (e *Engine) putRuntime(instance *runtimeInstance) {
	limit := e.idlePoolLimit()
	e.poolMu.Lock()
	if len(e.idle) < limit {
		e.idle = append(e.idle, instance)
	}
	e.poolMu.Unlock()
}

func (e *Engine) getRuntime(ctx context.Context) (*runtimeInstance, error) {
	e.poolMu.Lock()
	if n := len(e.idle); n > 0 {
		instance := e.idle[n-1]
		e.idle[n-1] = nil
		e.idle = e.idle[:n-1]
		e.poolMu.Unlock()
		if instance.memoryLimit != pluginMemoryLimit() {
			return e.newRuntime(ctx)
		}
		instance.logContext.context = ctx
		// What an earlier call allocated never counts against this one.
		instance.runtime.ResetAllocation()
		return instance, nil
	}
	e.poolMu.Unlock()
	return e.newRuntime(ctx)
}
